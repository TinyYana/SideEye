package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

const (
	stage1Low    = `{"watchlist":[],"high_risk":false}`
	stage1High   = `{"watchlist":[{"id":"w1","concern":"schema 變更可能沒有 migration","risk":"high"}],"high_risk":true}`
	criticAllYes = `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`
)

func signalJSON(ref, quote, mood string) string {
	return fmt.Sprintf(`{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":%q,`+
		`"topic_key":"topic-1","hook_line":"跳過了測試","title":"跳過測試",`+
		`"explain_md":"後續步驟略過測試。","verify_action":"跑 go test ./...",`+
		`"evidence":[{"kind":"transcript","ref":%q,"quote":%q}]}`, mood, ref, quote)
}

type capturedRequest struct {
	System string
	User   string
	Effort string
	JSON   bool
}

type fakeLLM struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []capturedRequest
	stage2   []string
	stage2At int
	critic   string
}

func newFakeLLM(t *testing.T) *fakeLLM {
	t.Helper()
	f := &fakeLLM{stage2: []string{`{"status":"silent"}`}, critic: criticAllYes}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeLLM) handle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
		ReasoningEffort string `json:"reasoning_effort"`
		ResponseFormat  any    `json:"response_format"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 2 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	system, user := body.Messages[0].Content, body.Messages[1].Content
	f.mu.Lock()
	f.requests = append(f.requests, capturedRequest{
		System: system, User: user, Effort: body.ReasoningEffort, JSON: body.ResponseFormat != nil,
	})
	var content string
	switch {
	case strings.HasPrefix(system, "SIDEEYE/STAGE1"):
		content = stage1Low
		if strings.Contains(user, "risky") {
			content = stage1High
		}
	case strings.HasPrefix(system, "SIDEEYE/STAGE2"):
		content = `{"status":"silent"}`
		if len(f.stage2) > 0 {
			content = f.stage2[f.stage2At]
			if f.stage2At < len(f.stage2)-1 {
				f.stage2At++
			}
		}
	case strings.HasPrefix(system, "SIDEEYE/CRITIC"):
		content = f.critic
	default:
		f.mu.Unlock()
		http.Error(w, "unknown stage", http.StatusBadRequest)
		return
	}
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": "fake",
		"choices": []any{map[string]any{
			"message":       map[string]any{"content": content},
			"finish_reason": "stop",
		}},
	})
}

func (f *fakeLLM) stage2Responses(responses ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stage2 = responses
	f.stage2At = 0
}

func (f *fakeLLM) criticResponse(body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.critic = body
}

func (f *fakeLLM) captured(stage string) []capturedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []capturedRequest
	for _, req := range f.requests {
		if strings.HasPrefix(req.System, stage) {
			out = append(out, req)
		}
	}
	return out
}

func newTestPipeline(t *testing.T, fake *fakeLLM, every int64) (*Pipeline, *audit.Store) {
	t.Helper()
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	client, err := provider.NewOpenAI(provider.OpenAIConfig{
		BaseURL: fake.server.URL, Model: "fake", APIKey: "test-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Config{
		Store: store, LLM: client, ReviewEvery: every,
		Gate: observer.NewGate(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p, store
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString(strings.Join(lines, "\n") + "\n")
	closeErr := f.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}

func event(source, session, typ, path, cwd string) protocol.Event {
	return protocol.Event{Source: source, SessionID: session, Type: typ, TranscriptPath: path, CWD: cwd, TS: time.Now()}
}

func handle(t *testing.T, p *Pipeline, ev protocol.Event) Result {
	t.Helper()
	res, err := p.Handle(testCtx(t), ev)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func codexMessage(role, text string) string {
	body, _ := json.Marshal(map[string]any{
		"type": "response_item",
		"payload": map[string]any{
			"type": "message", "role": role,
			"content": []map[string]string{{"type": "text", "text": text}},
		},
	})
	return string(body)
}

func TestPipelineStage1HighRiskSetsSideEye(t *testing.T) {
	fake := newFakeLLM(t)
	p, store := newTestPipeline(t, fake, 6)
	path := writeTranscript(t, codexMessage("user", "add retry"))
	ev := event("codex", "s1", protocol.EventSessionStart, path, t.TempDir())
	handle(t, p, ev)
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))

	promptEv := event("codex", "s1", protocol.EventPromptSubmit, path, "")
	promptEv.Prompt = "risky schema change"
	res := handle(t, p, promptEv)
	if res.Mood != pet.SideEye {
		t.Fatalf("mood = %v, want side_eye", res.Mood)
	}
	if got := p.Watchlist("s1"); len(got) != 1 || got[0].ID != "w1" {
		t.Fatalf("watchlist = %+v", got)
	}
	if len(fake.captured("SIDEEYE/STAGE2")) != 0 {
		t.Fatal("Stage 1 high risk must not bubble or review")
	}
	stages := fake.captured("SIDEEYE/STAGE1")
	if len(stages) != 2 {
		t.Fatalf("stage1 calls = %d", len(stages))
	}
	if !strings.Contains(stages[1].User, "[STEP 1] Developer requested: add retry") {
		t.Fatalf("audit block missing: %q", stages[1].User)
	}
	if strings.Index(stages[1].User, "USER_PROMPT: risky schema change") < strings.Index(stages[1].User, "[STEP 1]") {
		t.Fatal("user prompt must sit after the audit prefix")
	}
	steps, err := store.Steps(testCtx(t), "s1")
	if err != nil || len(steps) != 1 {
		t.Fatalf("steps = %+v, err = %v", steps, err)
	}
}

func TestPipelineOMPCustomNoiseDoesNotAdvance(t *testing.T) {
	fake := newFakeLLM(t)
	p, store := newTestPipeline(t, fake, 6)
	path := writeTranscript(t,
		`{"type":"session","id":"s1","cwd":"/repo"}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}`,
		`{"type":"custom","customType":"tool_execution_start","data":{}}`,
		`{"type":"custom","customType":"tool_approval_requested","data":{}}`,
		`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
	)
	handle(t, p, event("omp", "s1", protocol.EventSessionStart, path, "/repo"))
	res := handle(t, p, event("omp", "s1", protocol.EventPromptSubmit, path, "/repo"))
	if res.Steps != 3 {
		t.Fatalf("steps = %d, want 3", res.Steps)
	}
	steps, err := store.Steps(testCtx(t), "s1")
	if err != nil {
		t.Fatal(err)
	}
	for i, step := range steps {
		want := fmt.Sprintf("[STEP %d] ", i+1)
		if !strings.HasPrefix(step.Rendered, want) {
			t.Fatalf("step %d rendered = %q", i+1, step.Rendered)
		}
		if strings.Contains(step.Rendered, "tool_execution_start") || strings.Contains(step.Rendered, "tool_approval_requested") {
			t.Fatalf("noise advanced the audit log: %q", step.Rendered)
		}
	}
}

func TestPipelineStage2SignalPassesLayers(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 1)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))

	appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "curious"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal == nil {
		t.Fatalf("signal dropped: %+v", res)
	}
	if res.Mood != pet.Curious || res.Signal.TopicKey != "topic-1" {
		t.Fatalf("res = %+v", res)
	}
	if len(fake.captured("SIDEEYE/CRITIC")) != 1 {
		t.Fatal("critic was not called")
	}
}

func TestPipelineDropsEvidenceMismatch(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 1)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
	fake.stage2Responses(signalJSON("STEP 2", "never said this", "curious"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal != nil || res.Dropped != "evidence" {
		t.Fatalf("res = %+v", res)
	}
	if res.Mood != pet.Calm {
		t.Fatalf("mood = %v", res.Mood)
	}
	if len(fake.captured("SIDEEYE/CRITIC")) != 0 {
		t.Fatal("critic ran after evidence failure")
	}
}

func TestPipelineDropsStaleSignal(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 1)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path,
		codexMessage("assistant", "skip db tests"),
		`{"type":"response_item","payload":{"type":"function_call_output","output":"ok  \texample.com/db\t0.2s"}}`,
	)
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "curious"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal != nil || res.Dropped != "stale" {
		t.Fatalf("res = %+v", res)
	}
}

func TestPipelineSilentKeepsAlert(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 1)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))

	appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "alert"))
	first := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if first.Mood != pet.Alert || first.Signal == nil {
		t.Fatalf("first = %+v", first)
	}

	appendTranscript(t, path, codexMessage("assistant", "still working"))
	fake.stage2Responses(`{"status":"silent"}`)
	res := handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	if res.Signal != nil || res.Dropped != "silent" {
		t.Fatalf("res = %+v", res)
	}
	if res.Mood != pet.Alert || p.Mood("s1") != pet.Alert {
		t.Fatalf("silent overwrote alert: %v", res.Mood)
	}
}

func TestPipelineCriticDowngrade(t *testing.T) {
	fake := newFakeLLM(t)
	fake.criticResponse(`{"evidence_supports":true,"user_unaware":true,"insight_valuable":false}`)
	p, _ := newTestPipeline(t, fake, 1)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "curious"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal != nil || !res.Downgraded || res.Mood != pet.SideEye {
		t.Fatalf("res = %+v", res)
	}
}

func TestPipelineCooldownSuppressesRepeat(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 1)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "curious"))
	first := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if first.Signal == nil {
		t.Fatalf("first signal dropped: %+v", first)
	}
	appendTranscript(t, path, codexMessage("assistant", "still working"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal != nil || res.Dropped != "cooldown" {
		t.Fatalf("repeat = %+v", res)
	}
}

func TestPipelineCooldownIsolatedBySession(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 1)
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "curious"))

	setup := func(id string) string {
		path := writeTranscript(t, codexMessage("user", "fix db"))
		handle(t, p, event("codex", id, protocol.EventSessionStart, path, t.TempDir()))
		handle(t, p, event("codex", id, protocol.EventPromptSubmit, path, ""))
		appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
		return path
	}
	pathA := setup("session-a")
	pathB := setup("session-b")

	first := handle(t, p, event("codex", "session-a", protocol.EventToolStep, pathA, ""))
	if first.Signal == nil {
		t.Fatalf("session A signal dropped: %+v", first)
	}
	second := handle(t, p, event("codex", "session-b", protocol.EventToolStep, pathB, ""))
	if second.Signal == nil || second.Dropped != "" {
		t.Fatalf("session B blocked by session A cooldown: %+v", second)
	}
}

func TestPipelineKVCPrefixBytesStable(t *testing.T) {
	fake := newFakeLLM(t)
	p, store := newTestPipeline(t, fake, 1)
	path := writeTranscript(t, codexMessage("user", "start"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))

	appendTranscript(t, path, codexMessage("assistant", "one"))
	handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "two"))
	handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))

	steps, err := store.Steps(testCtx(t), "s1")
	if err != nil || len(steps) != 3 {
		t.Fatalf("steps = %+v, err = %v", steps, err)
	}
	calls := fake.captured("SIDEEYE/STAGE2")
	if len(calls) != 2 {
		t.Fatalf("stage2 calls = %d", len(calls))
	}
	if calls[0].System != calls[1].System {
		t.Fatal("system prompt changed between calls")
	}
	if calls[0].Effort != "high" || !calls[0].JSON {
		t.Fatalf("stage2 request = %+v", calls[0])
	}
	block2 := steps[0].Rendered + steps[1].Rendered
	block3 := block2 + steps[2].Rendered
	if !strings.HasPrefix(calls[0].User, block2) || !strings.HasPrefix(calls[1].User, block3) {
		t.Fatal("locked audit log is not the user prefix")
	}
	if calls[0].User[:len(block2)] != calls[1].User[:len(block2)] {
		t.Fatal("previously locked prefix bytes changed")
	}
	if strings.Index(calls[0].User, "WATCHLIST:") < len(block2) {
		t.Fatal("watchlist leaked into the immutable prefix")
	}
}

func TestPipelineSkipsBackgroundSource(t *testing.T) {
	fake := newFakeLLM(t)
	p, store := newTestPipeline(t, fake, 1)
	path := writeTranscript(t,
		`{"type":"session_meta","payload":{"source":{"subagent":{"other":"guardian"}},"cwd":"/repo"}}`,
		codexMessage("user", "background work"),
	)
	res := handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, "/repo"))
	if res.Steps != 0 {
		t.Fatalf("background steps = %d", res.Steps)
	}
	steps, err := store.Steps(testCtx(t), "s1")
	if err != nil || len(steps) != 0 {
		t.Fatalf("steps = %+v, err = %v", steps, err)
	}
}

// 前置：session s1 已寫入兩步，下一次 tool_step 會觸發 Stage 2。
func armedSession(t *testing.T, fake *fakeLLM, every int64) (*Pipeline, string) {
	t.Helper()
	p, _ := newTestPipeline(t, fake, every)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
	return p, path
}

func TestPipelineAckReturnsToCalmAndKeepsCWD(t *testing.T) {
	fake := newFakeLLM(t)
	p, path := armedSession(t, fake, 1)
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "alert"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal == nil || res.Mood != pet.Alert || res.CWD == "" {
		t.Fatalf("res = %+v", res)
	}
	p.Ack("s1")
	if got := p.Mood("s1"); got != pet.Calm {
		t.Fatalf("Ack 後 mood = %v，應回到 calm", got)
	}
	p.Ack("missing") // 不存在的 session 不 panic
}

func TestPipelineSuppressedTopicIsDropped(t *testing.T) {
	fake := newFakeLLM(t)
	p, path := armedSession(t, fake, 1)
	p.Suppress("  Topic-1 ")
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "curious"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal != nil || res.Dropped != "suppressed" {
		t.Fatalf("knew_this 的主題應被吞掉：%+v", res)
	}
	if len(fake.captured("SIDEEYE/CRITIC")) != 0 {
		t.Error("抑噪發生在 Critic 之前，不該浪費模型呼叫")
	}
}

func TestPipelineReviewEveryBackoffPerSession(t *testing.T) {
	fake := newFakeLLM(t)
	p, path := armedSession(t, fake, 1)
	p.SetReviewEvery("s1", 5)
	stage2Calls := func() int { return len(fake.captured("SIDEEYE/STAGE2")) }
	for i := 0; i < 2; i++ {
		appendTranscript(t, path, codexMessage("assistant", fmt.Sprintf("step %d", i)))
		handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	}
	if n := stage2Calls(); n != 0 {
		t.Fatalf("間隔 5 步時累積未滿不該審查，呼叫了 %d 次", n)
	}
	appendTranscript(t, path, codexMessage("assistant", "step 3"))
	handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if n := stage2Calls(); n != 1 {
		t.Fatalf("累積滿 5 步應審查一次，實際 %d", n)
	}
	p.SetReviewEvery("s1", 0) // 恢復預設
	appendTranscript(t, path, codexMessage("assistant", "step 4"))
	handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if n := stage2Calls(); n != 2 {
		t.Fatalf("恢復預設後每步審查，實際 %d", n)
	}
}

func TestPipelineTurnStopHonorsBackoff(t *testing.T) {
	fake := newFakeLLM(t)
	p, path := armedSession(t, fake, DefaultReviewEvery)
	p.SetReviewEvery("s1", 10)
	stage2Calls := func() int { return len(fake.captured("SIDEEYE/STAGE2")) }

	// 累積 4 步（含 armedSession 的 2 步共 4 步 < 10）時，turn_stop 應延後審查。
	for i := 0; i < 2; i++ {
		appendTranscript(t, path, codexMessage("assistant", fmt.Sprintf("short turn %d", i)))
		res := handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
		if res.Dropped != "backoff" {
			t.Fatalf("turn %d dropped = %q, want backoff", i, res.Dropped)
		}
	}
	if n := stage2Calls(); n != 0 {
		t.Fatalf("退避未滿 10 步時 turn_stop 不應呼叫 Stage 2，實際 %d 次", n)
	}

	// 再補 6 步使總累積達 10 步，turn_stop 應正常觸發一次 Stage 2。
	for i := 0; i < 6; i++ {
		appendTranscript(t, path, codexMessage("assistant", fmt.Sprintf("fill %d", i)))
	}
	res := handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	if res.Dropped == "backoff" || stage2Calls() != 1 {
		t.Fatalf("累積滿 10 步應觸發 Stage 2：dropped=%q calls=%d", res.Dropped, stage2Calls())
	}
}

func TestPipelineMurmurOnlyOnTurnStopAndRespectsGuards(t *testing.T) {
	murmurJSON := `{"status":"silent","murmur":"只順了結構沒偷改行為，過關","mood":"calm"}`

	// 1. tool_step（回合進行中）絕不冒出 murmur 洗版。
	fake := newFakeLLM(t)
	p, path := armedSession(t, fake, 1)
	fake.stage2Responses(murmurJSON)
	mid := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if mid.Murmur != "" || mid.Signal != nil || mid.Dropped != "silent" {
		t.Fatalf("tool_step 不可冒 murmur：%+v", mid)
	}

	// 2. turn_stop（回合結束）在預設 balanced 檔吐出 murmur，仍屬 silent、不設 Signal、不改 mood。
	appendTranscript(t, path, codexMessage("assistant", "done"))
	stop := handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	if stop.Murmur != "只順了結構沒偷改行為，過關" || stop.MurmurMood != pet.Calm || stop.Signal != nil || stop.Dropped != "silent" || stop.Mood != pet.Calm {
		t.Fatalf("turn_stop 應吐出輕量 murmur：%+v", stop)
	}

	// 3. conservative（克制）關閉日常 murmur。
	p.SetPreferences("s1", observer.Preferences{Sensitivity: observer.SensitivityLow})
	appendTranscript(t, path, codexMessage("assistant", "clean again"))
	quiet := handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	if quiet.Murmur != "" || quiet.Dropped != "silent" {
		t.Fatalf("conservative 應關閉 murmur：%+v", quiet)
	}

	// 4. 若目前已有未讀 alert，turn_stop 的 silent murmur 必須讓路。
	p.SetPreferences("s1", observer.Preferences{Sensitivity: observer.SensitivityMid})
	appendTranscript(t, path, codexMessage("assistant", "skip migration tests"))
	fake.stage2Responses(signalJSON("STEP 5", "skip migration tests", "alert"))
	alertRes := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if alertRes.Signal == nil || alertRes.Mood != pet.Alert {
		t.Fatalf("預期先觸發未讀 alert：%+v", alertRes)
	}
	appendTranscript(t, path, codexMessage("assistant", "finished"))
	fake.stage2Responses(murmurJSON)
	afterAlert := handle(t, p, event("codex", "s1", protocol.EventTurnStop, path, ""))
	if afterAlert.Murmur != "" || afterAlert.Mood != pet.Alert {
		t.Fatalf("未讀 alert 期間不可吐 murmur：%+v", afterAlert)
	}
}

type blockingLLM struct {
	started chan struct{}
	release chan struct{}
	reply   string
}

func (b *blockingLLM) Complete(ctx context.Context, _ provider.Request) (provider.Response, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return provider.Response{Text: b.reply}, nil
	case <-ctx.Done():
		return provider.Response{}, ctx.Err()
	}
}

// 慢速 LLM.Complete 執行期間，Ack 與 SetReviewEvery 必須不阻塞（< 50ms）且 -race 零競態。
func TestPipelineAckDoesNotBlockDuringSlowLLM(t *testing.T) {
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	llm := &blockingLLM{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
		reply:   `{"status":"silent"}`,
	}
	p, err := New(Config{
		Store:       store,
		LLM:         llm,
		ReviewEvery: 1,
		Gate:        observer.NewGate(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	// 先讓 session 進入 alert，再觸發慢速 Stage 2 呼叫。
	s := p.session("s1")
	s.setMood(pet.Alert, time.Now())
	appendTranscript(t, path, codexMessage("assistant", "running slow review"))

	handleDone := make(chan error, 1)
	go func() {
		_, err := p.Handle(testCtx(t), event("codex", "s1", protocol.EventToolStep, path, ""))
		handleDone <- err
	}()

	select {
	case <-llm.started:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking LLM was not invoked")
	}

	// LLM 故意卡住期間，Ack、SetReviewEvery 與 Mood 都必須在 50ms 內完成。
	start := time.Now()
	p.Ack("s1")
	p.SetReviewEvery("s1", 10)
	gotMood := p.Mood("s1")
	elapsed := time.Since(start)
	if elapsed >= 50*time.Millisecond {
		t.Fatalf("Ack/SetReviewEvery blocked during slow LLM: elapsed=%v", elapsed)
	}
	if gotMood != pet.Calm {
		t.Fatalf("Mood after Ack = %v, want calm", gotMood)
	}
	if got := p.ReviewEvery("s1"); got != 10 {
		t.Fatalf("ReviewEvery = %d, want 10", got)
	}

	close(llm.release)
	if err := <-handleDone; err != nil {
		t.Fatalf("Handle err=%v", err)
	}
}

// 同一 sessionID 結束移除後重開，告警世代仍須在 Pipeline 層級嚴格單調遞增，
// 遲到的舊卡 AckAlert 不得誤清重開後的新告警。
func TestPipelineAlertGenMonotonicAcrossSessionReopen(t *testing.T) {
	fake := newFakeLLM(t)
	p, path := armedSession(t, fake, 1)

	// 1. 首次開啟 s1 產生告警 A（世代 1）。
	fake.stage2Responses(signalJSON("STEP 2", "skip db tests", "alert"))
	resA := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if resA.Signal == nil || resA.AlertGen != 1 || resA.UnreadAlerts != 1 {
		t.Fatalf("alert A = %+v, want signal with AlertGen=1 UnreadAlerts=1", resA)
	}

	// 2. s1 結束並移除。
	handle(t, p, event("codex", "s1", protocol.EventSessionEnd, path, ""))

	// 3. 同一 sessionID s1 重新開啟並產生新告警 B（不同 topic_key 避開冷卻），世代必須嚴格遞增為 2。
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	appendTranscript(t, path, codexMessage("assistant", "drop audit table"))
	signalB := `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"drop-audit","hook_line":"刪掉稽核表","title":"刪掉稽核表","explain_md":"說明","verify_action":"git diff","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"drop audit table"}]}`
	fake.stage2Responses(signalB)
	resB := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if resB.Signal == nil || resB.AlertGen <= resA.AlertGen || resB.UnreadAlerts != 1 {
		t.Fatalf("alert B after reopen = %+v, want AlertGen > %d and UnreadAlerts=1", resB, resA.AlertGen)
	}

	// 4. 舊卡 A 遲到的 AckAlert + 無訊號 tool_step，不得清掉 B。
	p.AckAlert("s1", resA.AlertGen)
	resNext := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if resNext.Signal != nil {
		t.Fatalf("expected no-signal tool_step, got %+v", resNext.Signal)
	}
	if resNext.UnreadAlerts <= 0 || p.UnreadAlerts("s1") <= 0 || resNext.Mood != pet.Alert {
		t.Fatalf("stale AckAlert after reopen cleared alert B: res=%+v unread=%d", resNext, p.UnreadAlerts("s1"))
	}

	// 5. 確認 B 後才歸零。
	p.AckAlert("s1", resB.AlertGen)
	if got := p.UnreadAlerts("s1"); got != 0 || p.Mood("s1") != pet.Calm {
		t.Fatalf("after AckAlert(B): unread=%d mood=%s, want 0 calm", got, p.Mood("s1"))
	}
}
