package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

// scriptedLLM 依序回傳預先排好的結果，並記下收到的階段。
type scriptedLLM struct {
	mu      sync.Mutex
	results []scriptedResult
	stages  []string
}

type scriptedResult struct {
	text string
	err  error
}

func (s *scriptedLLM) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case len(req.System) >= 14 && req.System[:14] == "SIDEEYE/STAGE1":
		s.stages = append(s.stages, "stage1")
	case len(req.System) >= 14 && req.System[:14] == "SIDEEYE/STAGE2":
		s.stages = append(s.stages, "stage2")
	default:
		s.stages = append(s.stages, "critic")
	}
	r := s.results[0]
	if len(s.results) > 1 {
		s.results = s.results[1:]
	}
	return provider.Response{Text: r.text}, r.err
}

func (s *scriptedLLM) count(stage string) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.stages {
		if st == stage {
			n++
		}
	}
	return n
}

func clockedPipeline(t *testing.T, llm provider.Provider, now *time.Time) *Pipeline {
	t.Helper()
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	p, err := New(Config{Store: store, LLM: llm, ReviewEvery: 2, Gate: observer.NewGate(time.Minute), Now: func() time.Time { return *now }})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// 實測根因：模型呼叫逾時後舊版把這一段步數當成審過，之後回合結束也沒有再審，整輪提醒落空而且完全沒有跡象。
// 現在失敗要回報原因、把步數還回去、暫停步數審查一小段時間，回合結束再審一次。
func TestStage2FailureReportsCauseAndRetriesAtTurnStop(t *testing.T) {
	boom := errors.New("本機 omp CLI 超過 1m30s 未完成，已終止")
	llm := &scriptedLLM{results: []scriptedResult{{text: stage1Low}, {err: boom}, {text: `{"status":"silent"}`}}}
	now := time.Unix(1000, 0)
	p := clockedPipeline(t, llm, &now)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, "/w"))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "one"), codexMessage("assistant", "two"))

	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Dropped != "provider" || !errors.Is(res.Cause, boom) {
		t.Fatalf("逾時要回報 provider 與原因：%+v", res)
	}
	// 退避期間的下一步不再卡一次逾時。
	appendTranscript(t, path, codexMessage("assistant", "three"))
	now = now.Add(ProviderRetryBackoff / 2)
	if res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, "")); res.Dropped != "" || llm.count("stage2") != 1 {
		t.Fatalf("退避中不該再呼叫 Stage 2：%+v calls=%d", res, llm.count("stage2"))
	}
	// 回合結束的最後一次審查不受退避限制，而且還得到那段沒審成的步數。
	res = handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	if llm.count("stage2") != 2 || res.Dropped != "silent" {
		t.Fatalf("turn_stop 應補審一次：%+v calls=%d", res, llm.count("stage2"))
	}
}

func TestStage2RetriesByStepsAfterBackoff(t *testing.T) {
	llm := &scriptedLLM{results: []scriptedResult{{text: stage1Low}, {err: errors.New("down")}, {text: `{"status":"silent"}`}}}
	now := time.Unix(1000, 0)
	p := clockedPipeline(t, llm, &now)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, "/w"))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "one"), codexMessage("assistant", "two"))
	handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	now = now.Add(ProviderRetryBackoff + time.Second)
	if res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, "")); res.Dropped != "silent" || llm.count("stage2") != 2 {
		t.Fatalf("退避結束後步數審查應恢復：%+v", res)
	}
}

func TestStage2ParseFailureAlsoReportsCause(t *testing.T) {
	llm := &scriptedLLM{results: []scriptedResult{{text: stage1Low}, {text: "不是 JSON"}}}
	now := time.Unix(1000, 0)
	p := clockedPipeline(t, llm, &now)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, "/w"))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "one"), codexMessage("assistant", "two"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Dropped != "parse" || res.Cause == nil {
		t.Fatalf("解析失敗要帶原因：%+v", res)
	}
}

func TestStage1FailureReportsCause(t *testing.T) {
	boom := errors.New("登入已過期")
	llm := &scriptedLLM{results: []scriptedResult{{err: boom}}}
	now := time.Unix(1000, 0)
	p := clockedPipeline(t, llm, &now)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	res := handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, "/w"))
	if res.Dropped != "provider" || !errors.Is(res.Cause, boom) {
		t.Fatalf("Stage 1 失敗要帶原因：%+v", res)
	}
}

func TestIgnoredReportsBackgroundSession(t *testing.T) {
	llm := &scriptedLLM{results: []scriptedResult{{text: stage1Low}}}
	now := time.Unix(1000, 0)
	p := clockedPipeline(t, llm, &now)
	if p.Ignored("never-seen") {
		t.Fatal("沒見過的 session 不算背景")
	}
	meta := `{"type":"session_meta","payload":{"id":"bg","cwd":"/w","source":{"subagent":{"thread_spawn":{}}}}}`
	path := writeTranscript(t, meta)
	res := handle(t, p, event("codex", "bg", protocol.EventSessionStart, path, "/w"))
	if !res.Ignored || !p.Ignored("bg") {
		t.Fatalf("subagent session 應標為背景：%+v", res)
	}
}

// 同一個 Stop 被宿主重送多次，失敗的那段範圍最多只補審一次，不能每次都再卡一輪逾時。
func TestRepeatedStopRetriesFailedRangeAtMostOnce(t *testing.T) {
	boom := errors.New("本機 omp CLI 等了 1m30s 沒有完成，已終止")
	llm := &scriptedLLM{results: []scriptedResult{{text: stage1Low}, {err: boom}, {err: boom}, {err: boom}, {err: boom}, {text: `{"status":"silent"}`}}}
	now := time.Unix(1000, 0)
	p := clockedPipeline(t, llm, &now)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, "/w"))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "one"), codexMessage("assistant", "two"))
	handle(t, p, event("codex", "s1", protocol.EventToolStep, path, "")) // 步數審查失敗：第 1 次 Stage 2

	for i := 0; i < 3; i++ {
		handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	}
	if got := llm.count("stage2"); got != 2 {
		t.Fatalf("重送 3 次 Stop 後 Stage 2 應只有 2 次（1 次步數 + 最多 1 次 turn_stop 重試），實際 %d", got)
	}

	// 有新步數進來就是另一段範圍，再給一次補審。
	appendTranscript(t, path, codexMessage("assistant", "three"))
	handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	if got := llm.count("stage2"); got != 3 {
		t.Fatalf("新步數應再補審一次：%d", got)
	}
}

// Stage 1 回覆無法解析：類別固定為 stage1_parse_failed，不標成 provider，也不帶模型輸出。
func TestStage1ParseFailureIsSafeCategory(t *testing.T) {
	llm := &scriptedLLM{results: []scriptedResult{{text: `{"watchlist":"sk-LEAKCHECK-PAYLOAD","high_risk":"maybe"}`}}}
	now := time.Unix(1000, 0)
	p := clockedPipeline(t, llm, &now)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	res := handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, "/w"))
	if res.Dropped != "parse" || !errors.Is(res.Cause, ErrStage1Parse) {
		t.Fatalf("Stage 1 解析失敗應標 parse：%+v", res)
	}
	if got := res.Cause.Error(); got != "stage1_parse_failed" || strings.Contains(got, "LEAKCHECK") {
		t.Fatalf("原因只能是固定類別：%q", got)
	}
}
