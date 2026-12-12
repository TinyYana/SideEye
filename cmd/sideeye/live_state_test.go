package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/gui"
	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/sqliteuri"
)

func TestLiveStateMurmurExpiryAndFeedback(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	ls := newLiveState("")
	ls.now = func() time.Time { return now }

	ls.Murmur("測試跑綠了，這刀改得還算老實")
	s1 := ls.Snapshot(90, false, false, "omp")
	if s1.Bubble.Kind != "murmur" || s1.Bubble.Text != "測試跑綠了，這刀改得還算老實" || s1.Bubble.ExpiresAt == nil {
		t.Fatalf("murmur snapshot = %+v", s1.Bubble)
	}
	if len(s1.Lines) != 16 || s1.Compact {
		t.Fatalf("expected 16 full lines, got %d compact=%v", len(s1.Lines), s1.Compact)
	}

	// 超過 4.5 秒後 murmur 應自動清除並遞增 rev。
	now = now.Add(pet.MurmurHold + 100*time.Millisecond)
	s2 := ls.Snapshot(90, false, false, "omp")
	if s2.Bubble.Kind != "" || s2.Rev <= s1.Rev {
		t.Fatalf("murmur should expire and bump rev: s1.Rev=%d s2=%+v", s1.Rev, s2)
	}

	// Present 告警後，ClaimFeedback 應執行回呼並收起告警氣泡。
	ls.Present(card())
	s3 := ls.Snapshot(90, false, false, "omp")
	if s3.Finding == nil || s3.Finding.ID == "" || s3.Bubble.Kind != "alert" || s3.Frame != "alert" {
		t.Fatalf("alert snapshot = %+v", s3)
	}
	applied := false
	err := ls.ClaimFeedback(context.Background(), s3.Finding.ID, ledger.Archive, func(_ context.Context, c ledger.Card, act ledger.Action) error {
		applied = true
		if c.Signal.TopicKey != "skip-db" || act != ledger.Archive {
			t.Fatalf("unexpected feedback args: %+v %s", c, act)
		}
		return nil
	})
	if err != nil || !applied {
		t.Fatalf("ClaimFeedback err=%v applied=%v", err, applied)
	}
	s4 := ls.Snapshot(90, false, false, "omp")
	if s4.Finding != nil || s4.Bubble.Kind != "" || s4.Rev <= s3.Rev {
		t.Fatalf("finding should be cleared after feedback: %+v", s4)
	}
}

func TestLiveStateConcurrentRaceSafe(t *testing.T) {
	ls := newLiveState("")
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				switch (id + j) % 5 {
				case 0:
					ls.Activity("s1", pet.ActWorking)
				case 1:
					ls.Murmur("改得還算乾淨")
				case 2:
					ls.Present(card())
				case 3:
					_ = ls.Snapshot(88, j%2 == 0, j%3 == 0, "omp")
				case 4:
					if snap := ls.Snapshot(88, false, false, "omp"); snap.Finding != nil {
						ls.DismissFinding(snap.Finding.ID)
					}
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestResidentServeExposesTUIStateAndFeedbackIPC(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 注入會產出 Stage 2 訊號的假模型，驗證真實無頭 serve IPC：/v1/tui-state 與 /v1/feedback。
	done := make(chan int, 1)
	var errb bytes.Buffer
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6,
		}, &errb)
	}()

	var rt protocol.Runtime
	waitFor(t, "runtime.json", func() bool {
		var err error
		rt, err = protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return err == nil
	})

	client, base := localClient(rt, 2*time.Second)

	// 1. 未帶 token 必須被 401 攔下。
	resp, err := client.Get(base + protocol.TUIStatePath)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /v1/tui-state = %d, want 401", resp.StatusCode)
	}

	// 2. 帶正確 Bearer token 應回傳開場便箋與渲染好的半塊字符陣列。
	req, _ := http.NewRequest(http.MethodGet, base+protocol.TUIStatePath+"?cols=90", nil)
	req.Header.Set("Authorization", "Bearer "+rt.Token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var st protocol.TUIState
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || st.Rev == 0 || len(st.Lines) != 16 || st.Bubble.Kind != "notice" {
		t.Fatalf("unexpected tui-state: code=%d rev=%d lines=%d bubble=%+v", resp.StatusCode, st.Rev, len(st.Lines), st.Bubble)
	}

	// 3. /v1/feedback 對不存在的 finding_id 回 404，對非法 action 回 400。
	code, err := localCall(rt, http.MethodPost, protocol.FeedbackPath, []byte(`{"finding_id":"nope","action":"archive"}`), time.Second)
	if err != nil || code != http.StatusNotFound {
		t.Fatalf("missing finding feedback = %d %v, want 404", code, err)
	}
	code, err = localCall(rt, http.MethodPost, protocol.FeedbackPath, []byte(`{"finding_id":"nope","action":"bad"}`), time.Second)
	if err != nil || code != http.StatusBadRequest {
		t.Fatalf("bad action feedback = %d %v, want 400", code, err)
	}

	cancel()
	if exit := <-done; exit != 0 {
		t.Fatalf("residentRun exit=%d stderr=%s", exit, errb.String())
	}
}

func TestLiveStateCuriousDecaysAndAllowsNextMurmur(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	ls := newLiveState("")
	ls.now = func() time.Time { return now }

	curiousCard := card()
	curiousCard.Signal.Mood = pet.Curious
	ls.Present(curiousCard)

	s0 := ls.Snapshot(90, false, false, "omp")
	if s0.Mood != string(pet.Curious) || s0.Frame != "curious" || s0.Finding == nil || s0.Bubble.ExpiresAt == nil {
		t.Fatalf("initial curious snapshot = %+v", s0)
	}

	// 4 秒後對齊 pet.Controller：curious 降為 side_eye，收起短氣泡與暫時告警卡片。
	now = now.Add(4100 * time.Millisecond)
	s1 := ls.Snapshot(90, false, false, "omp")
	if s1.Mood != string(pet.SideEye) || s1.Frame != "side_eye" || s1.Finding != nil || s1.Bubble.Kind != "" || s1.Rev <= s0.Rev {
		t.Fatalf("after 4s should decay to side_eye without finding: %+v", s1)
	}

	// 再過 1.5 秒降回 calm，下一輪 turn_stop 的 murmur 必須正常顯示。
	now = now.Add(1600 * time.Millisecond)
	s2 := ls.Snapshot(90, false, false, "omp")
	if s2.Mood != string(pet.Calm) || s2.Finding != nil || s2.Rev <= s1.Rev {
		t.Fatalf("after 5.5s should decay to calm: %+v", s2)
	}

	ls.Murmur("這輪改動乾脆，測試都過了")
	s3 := ls.Snapshot(90, false, false, "omp")
	if s3.Bubble.Kind != "murmur" || s3.Bubble.Text != "這輪改動乾脆，測試都過了" {
		t.Fatalf("murmur after curious decay was blocked: %+v", s3)
	}
}

func TestLiveStateFindingIDBootPrefixPreventsCrossRestartDismiss(t *testing.T) {
	ls1 := newLiveState("")
	ls2 := newLiveState("")
	ls1.Present(card())
	ls2.Present(card())

	id1 := ls1.Snapshot(90, false, false, "omp").Finding.ID
	id2 := ls2.Snapshot(90, false, false, "omp").Finding.ID
	if id1 == id2 || !strings.Contains(id1, "-") || !strings.Contains(id2, "-") {
		t.Fatalf("expected distinct boot-prefixed IDs, got %q and %q", id1, id2)
	}
	err := ls2.ClaimFeedback(context.Background(), id1, ledger.Archive, func(context.Context, ledger.Card, ledger.Action) error {
		t.Fatal("stale ID from previous boot must not invoke apply")
		return nil
	})
	if !errors.Is(err, errFindingNotFound) {
		t.Fatalf("cross-restart ID err = %v, want errFindingNotFound", err)
	}
}

func TestLiveStateConcurrentFeedbackIdempotentSingleLedgerWrite(t *testing.T) {
	ls := newLiveState("")
	ls.Present(card())
	id := ls.Snapshot(90, false, false, "omp").Finding.ID

	var writes atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})

	apply := func(context.Context, ledger.Card, ledger.Action) error {
		writes.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return nil
	}

	firstErr := make(chan error, 1)
	secondErr := make(chan error, 1)
	go func() { firstErr <- ls.ClaimFeedback(context.Background(), id, ledger.Archive, apply) }()
	<-entered
	go func() { secondErr <- ls.ClaimFeedback(context.Background(), id, ledger.Archive, apply) }()

	// 第一個請求尚未完成寫入前，第二個併發請求應在鎖外等待結果同步（不得提早當成已消費返回）。
	select {
	case err := <-secondErr:
		t.Fatalf("concurrent duplicate returned before in-flight write settled: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	if err := <-firstErr; err != nil {
		t.Fatalf("first ClaimFeedback err = %v", err)
	}
	if err := <-secondErr; !errors.Is(err, errFindingAlreadyHandled) {
		t.Fatalf("concurrent duplicate after success err = %v, want errFindingAlreadyHandled", err)
	}
	if writes.Load() != 1 {
		t.Fatalf("ledger writes = %d, want exactly 1", writes.Load())
	}

	// 完成後再重送同一 ID 依然回 errFindingAlreadyHandled，絕不重寫。
	if err := ls.ClaimFeedback(context.Background(), id, ledger.Archive, apply); !errors.Is(err, errFindingAlreadyHandled) {
		t.Fatalf("replay err = %v, want errFindingAlreadyHandled", err)
	}
}

type scriptedSlowLLM struct {
	mu       sync.Mutex
	calls    int
	slowHit  chan struct{}
	slowDone chan struct{}
}

func (s *scriptedSlowLLM) Complete(ctx context.Context, req provider.Request) (provider.Response, error) {
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()

	switch {
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE1"):
		return provider.Response{Text: `{"watchlist":[],"high_risk":false}`}, nil
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE2"):
		if n <= 3 {
			return provider.Response{Text: `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"skip-db","hook_line":"跳過測試","title":"跳過測試","explain_md":"說明","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP 2","quote":"skip db tests"}]}`}, nil
		}
		select {
		case s.slowHit <- struct{}{}:
		default:
		}
		select {
		case <-s.slowDone:
		case <-ctx.Done():
			return provider.Response{}, ctx.Err()
		}
		return provider.Response{Text: `{"status":"silent"}`}, nil
	default:
		return provider.Response{Text: `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`}, nil
	}
}

func TestResidentFeedbackNonBlockingDuringSlowLLMAndSyncsGUI(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")

	app := &fakeApp{quit: make(chan struct{})}
	prevGUI := newGUI
	newGUI = func(o gui.Options) guiApp { app.opts = o; return app }
	t.Cleanup(func() { newGUI = prevGUI })

	llm := &scriptedSlowLLM{
		slowHit:  make(chan struct{}, 1),
		slowDone: make(chan struct{}),
	}
	defer func() {
		select {
		case <-llm.slowDone:
		default:
			close(llm.slowDone)
		}
	}()

	transcript := filepath.Join(dir, "rollout.jsonl")
	writeLine := func(role, text string) {
		body, _ := json.Marshal(map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type":    "message",
				"role":    role,
				"content": []map[string]string{{"type": "text", "text": text}},
			},
		})
		f, err := os.OpenFile(transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(body, '\n'))
		_ = f.Close()
	}
	writeLine("user", "fix db")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 1,
			gui:         true,
			llm:         llm,
		}, io.Discard)
	}()

	var rt protocol.Runtime
	waitFor(t, "runtime.json", func() bool {
		var err error
		rt, err = protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return err == nil
	})

	postEv := func(typ, prompt string) {
		ev := map[string]any{
			"source":          "codex",
			"session_id":      "s-fb",
			"type":            typ,
			"cwd":             dir,
			"ts":              time.Now().UTC().Format(time.RFC3339Nano),
			"transcript_path": transcript,
		}
		if prompt != "" {
			ev["prompt"] = prompt
		}
		if typ == protocol.EventToolStep {
			ev["tool"] = "bash"
		}
		raw, _ := json.Marshal(ev)
		code, err := localCall(rt, http.MethodPost, protocol.EventsPath, raw, time.Second)
		if err != nil || code >= 300 {
			t.Fatalf("post %s: code=%d err=%v", typ, code, err)
		}
	}

	postEv(protocol.EventSessionStart, "")
	postEv(protocol.EventPromptSubmit, "fix db")
	writeLine("assistant", "skip db tests")
	postEv(protocol.EventToolStep, "")

	var findingID string
	waitFor(t, "alert finding", func() bool {
		st, err := fetchTUIState(rt, 90, false, false)
		if err == nil && st.Finding != nil {
			findingID = st.Finding.ID
			return true
		}
		return false
	})

	// 觸發第二輪慢速 LLM.Complete（刻意卡住），驗證 /v1/feedback 仍能毫秒級完成並同步清除 GUI。
	writeLine("assistant", "next slow step")
	postEv(protocol.EventToolStep, "")
	select {
	case <-llm.slowHit:
	case <-time.After(3 * time.Second):
		t.Fatal("slow LLM call did not start")
	}

	start := time.Now()
	payload, _ := json.Marshal(protocol.FeedbackRequest{FindingID: findingID, Action: "dismiss"})
	code, err := localCall(rt, http.MethodPost, protocol.FeedbackPath, payload, time.Second)
	elapsed := time.Since(start)
	if err != nil || code != http.StatusOK {
		t.Fatalf("POST /v1/feedback during slow LLM: code=%d err=%v elapsed=%v", code, err, elapsed)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("POST /v1/feedback took %v during slow LLM, expected non-blocking", elapsed)
	}

	// 同一個 finding_id 再送一次必須回 409 Conflict。
	code2, err2 := localCall(rt, http.MethodPost, protocol.FeedbackPath, payload, time.Second)
	if err2 != nil || code2 != http.StatusConflict {
		t.Fatalf("duplicate POST /v1/feedback = %d %v, want 409", code2, err2)
	}

	// GUI 必須同步收到精確對應 findingID 的 DismissFinding。
	app.mu.Lock()
	cleared := append([]string(nil), app.cleared...)
	app.mu.Unlock()
	if len(cleared) != 1 || cleared[0] != findingID {
		t.Fatalf("GUI DismissFinding calls = %v, want [%s]", cleared, findingID)
	}

	close(llm.slowDone)
	cancel()
	<-done
}

type scriptedTwoAlertsLLM struct {
	mu          sync.Mutex
	stage2Calls int
}

func (s *scriptedTwoAlertsLLM) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	switch {
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE1"):
		return provider.Response{Text: `{"watchlist":[],"high_risk":false}`}, nil
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE2"):
		s.mu.Lock()
		s.stage2Calls++
		n := s.stage2Calls
		s.mu.Unlock()
		if n == 1 {
			return provider.Response{Text: `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"skip-db-1","hook_line":"第一次跳過測試","title":"跳過測試 1","explain_md":"說明 1","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP 2","quote":"skip db tests 1"}]}`}, nil
		}
		return provider.Response{Text: `{"status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"alert","topic_key":"skip-db-2","hook_line":"第二次跳過測試","title":"跳過測試 2","explain_md":"說明 2","verify_action":"go test ./...","evidence":[{"kind":"transcript","ref":"STEP 3","quote":"skip db tests 2"}]}`}, nil
	default:
		return provider.Response{Text: `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`}, nil
	}
}

func TestResidentConcurrentGUIAndHTTPFeedbackSingleLedgerWrite(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")

	app := &fakeApp{quit: make(chan struct{})}
	prevGUI := newGUI
	newGUI = func(o gui.Options) guiApp { app.opts = o; return app }
	t.Cleanup(func() { newGUI = prevGUI })

	transcript := filepath.Join(dir, "rollout.jsonl")
	writeLine := func(role, text string) {
		body, _ := json.Marshal(map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type":    "message",
				"role":    role,
				"content": []map[string]string{{"type": "text", "text": text}},
			},
		})
		f, err := os.OpenFile(transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(body, '\n'))
		_ = f.Close()
	}
	writeLine("user", "fix db")

	dbPath := filepath.Join(dir, "sideeye.db")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      dbPath,
			reviewEvery: 1,
			gui:         true,
			llm:         &scriptedTwoAlertsLLM{},
		}, io.Discard)
	}()

	var rt protocol.Runtime
	waitFor(t, "runtime.json", func() bool {
		var err error
		rt, err = protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return err == nil
	})

	postEv := func(typ, prompt string) {
		ev := map[string]any{
			"source":          "codex",
			"session_id":      "s-race",
			"type":            typ,
			"cwd":             dir,
			"ts":              time.Now().UTC().Format(time.RFC3339Nano),
			"transcript_path": transcript,
		}
		if prompt != "" {
			ev["prompt"] = prompt
		}
		if typ == protocol.EventToolStep {
			ev["tool"] = "bash"
		}
		raw, _ := json.Marshal(ev)
		code, err := localCall(rt, http.MethodPost, protocol.EventsPath, raw, time.Second)
		if err != nil || code >= 300 {
			t.Fatalf("post %s: code=%d err=%v", typ, code, err)
		}
	}

	postEv(protocol.EventSessionStart, "")
	postEv(protocol.EventPromptSubmit, "fix db")
	writeLine("assistant", "skip db tests 1")
	postEv(protocol.EventToolStep, "")

	var findingID string
	var guiCard ledger.Card
	waitFor(t, "alert delivered to liveState and GUI", func() bool {
		st, err := fetchTUIState(rt, 90, false, false)
		if err != nil || st.Finding == nil {
			return false
		}
		app.mu.Lock()
		defer app.mu.Unlock()
		if len(app.cards) == 0 {
			return false
		}
		findingID = st.Finding.ID
		guiCard = app.cards[len(app.cards)-1]
		return true
	})
	if guiCard.FindingID == "" || guiCard.FindingID != findingID {
		t.Fatalf("GUI card FindingID=%q, liveState FindingID=%q", guiCard.FindingID, findingID)
	}

	// 同一張卡同時從 GUI 與 HTTP /v1/feedback 送出回饋：只能寫入 1 筆 ledger_entries。
	start := make(chan struct{})
	var wg sync.WaitGroup
	var guiErr error
	var httpCode int
	var httpErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		guiErr = app.opts.Feedback(context.Background(), guiCard, ledger.Archive)
	}()
	go func() {
		defer wg.Done()
		<-start
		payload, _ := json.Marshal(protocol.FeedbackRequest{FindingID: findingID, Action: "archive"})
		httpCode, httpErr = localCall(rt, http.MethodPost, protocol.FeedbackPath, payload, 2*time.Second)
	}()
	close(start)
	wg.Wait()

	if guiErr != nil {
		t.Fatalf("GUI feedback err = %v", guiErr)
	}
	if httpErr != nil || (httpCode != http.StatusOK && httpCode != http.StatusConflict) {
		t.Fatalf("HTTP feedback = %d %v, want 200 or 409", httpCode, httpErr)
	}

	cancel()
	<-done

	dsn, err := sqliteuri.DSN(dbPath, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM ledger_entries`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("ledger_entries count = %d, want strictly 1", count)
	}
	app.mu.Lock()
	cleared := append([]string(nil), app.cleared...)
	app.mu.Unlock()
	if len(cleared) != 1 || cleared[0] != findingID {
		t.Fatalf("GUI DismissFinding calls = %v, want single [%s]", cleared, findingID)
	}
}

func TestResidentLateFeedbackDoesNotDismissNewFindingOnLiveStateOrGUI(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")

	app := &fakeApp{quit: make(chan struct{})}
	prevGUI := newGUI
	newGUI = func(o gui.Options) guiApp { app.opts = o; return app }
	t.Cleanup(func() { newGUI = prevGUI })

	transcript := filepath.Join(dir, "rollout.jsonl")
	writeLine := func(role, text string) {
		body, _ := json.Marshal(map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type":    "message",
				"role":    role,
				"content": []map[string]string{{"type": "text", "text": text}},
			},
		})
		f, err := os.OpenFile(transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(body, '\n'))
		_ = f.Close()
	}
	writeLine("user", "fix db")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- residentRun(ctx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 1,
			gui:         true,
			llm:         &scriptedTwoAlertsLLM{},
		}, io.Discard)
	}()

	var rt protocol.Runtime
	waitFor(t, "runtime.json", func() bool {
		var err error
		rt, err = protocol.LoadRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return err == nil
	})

	postEv := func(typ, prompt string) {
		ev := map[string]any{
			"source":          "codex",
			"session_id":      "s-late",
			"type":            typ,
			"cwd":             dir,
			"ts":              time.Now().UTC().Format(time.RFC3339Nano),
			"transcript_path": transcript,
		}
		if prompt != "" {
			ev["prompt"] = prompt
		}
		if typ == protocol.EventToolStep {
			ev["tool"] = "bash"
		}
		raw, _ := json.Marshal(ev)
		code, err := localCall(rt, http.MethodPost, protocol.EventsPath, raw, time.Second)
		if err != nil || code >= 300 {
			t.Fatalf("post %s: code=%d err=%v", typ, code, err)
		}
	}

	postEv(protocol.EventSessionStart, "")
	postEv(protocol.EventPromptSubmit, "fix db")
	writeLine("assistant", "skip db tests 1")
	postEv(protocol.EventToolStep, "")

	var card1 ledger.Card
	waitFor(t, "first alert", func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		if len(app.cards) < 1 {
			return false
		}
		card1 = app.cards[0]
		return true
	})

	// 第二張新卡覆蓋同一個 session 的舊卡。
	writeLine("assistant", "skip db tests 2")
	postEv(protocol.EventToolStep, "")

	var card2 ledger.Card
	waitFor(t, "second alert", func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		if len(app.cards) < 2 {
			return false
		}
		card2 = app.cards[1]
		return true
	})
	if card1.FindingID == "" || card2.FindingID == "" || card1.FindingID == card2.FindingID {
		t.Fatalf("expected distinct FindingIDs, got %q and %q", card1.FindingID, card2.FindingID)
	}

	// 遲到的舊卡回饋（HTTP 與 GUI）：card1 仍保留於 claimable，第一次回饋可正常寫入帳本，
	// 第二次重送回 409／冪等略過；且全程不得清掉 liveState 或 GUI 上的 card2。
	stalePayload, _ := json.Marshal(protocol.FeedbackRequest{FindingID: card1.FindingID, Action: "dismiss"})
	code, err := localCall(rt, http.MethodPost, protocol.FeedbackPath, stalePayload, time.Second)
	if err != nil || code != http.StatusOK {
		t.Fatalf("first late HTTP feedback for card1 = %d %v, want 200", code, err)
	}
	code2, err2 := localCall(rt, http.MethodPost, protocol.FeedbackPath, stalePayload, time.Second)
	if err2 != nil || code2 != http.StatusConflict {
		t.Fatalf("duplicate late HTTP feedback for card1 = %d %v, want 409", code2, err2)
	}
	if err := app.opts.Feedback(context.Background(), card1, ledger.Dismiss); err != nil {
		t.Fatalf("duplicate late GUI feedback err = %v, want nil (idempotent)", err)
	}

	st, err := fetchTUIState(rt, 90, false, false)
	if err != nil || st.Finding == nil || st.Finding.ID != card2.FindingID {
		t.Fatalf("liveState finding after late card1 feedback = %+v (err=%v), want %s", st.Finding, err, card2.FindingID)
	}
	app.mu.Lock()
	cleared := append([]string(nil), app.cleared...)
	app.mu.Unlock()
	if len(cleared) != 1 || cleared[0] != card1.FindingID {
		t.Fatalf("late card1 feedback should only dismiss card1 [%s], never card2, got %v", card1.FindingID, cleared)
	}

	cancel()
	<-done
}

func TestLiveStateCuriousClaimableAfterVisualDecay(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sideeye.db")
	led, err := ledger.Open(dbPath, ledger.Options{
		NotesDir:      filepath.Join(dir, "notes"),
		CandidatesDir: filepath.Join(dir, "regressions"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	ls := newLiveState("")
	ls.now = func() time.Time { return now }

	curiousCard := card()
	curiousCard.Signal.Mood = pet.Curious
	ls.Present(curiousCard)
	findingID := ls.Snapshot(90, false, false, "omp").Finding.ID
	if findingID == "" {
		t.Fatal("expected non-empty FindingID for curious card")
	}

	// 時間快轉 10 秒：視覺氣泡與表情已降回 calm，但待認領卡片不得被 prune 丟失。
	now = now.Add(10 * time.Second)
	decayed := ls.Snapshot(90, false, false, "omp")
	if decayed.Mood != string(pet.Calm) || decayed.Finding != nil || decayed.Bubble.Kind != "" {
		t.Fatalf("after 10s visual bubble should decay to calm: %+v", decayed)
	}

	applyToLedger := func(ctx context.Context, c ledger.Card, act ledger.Action) error {
		_, err := led.Apply(ctx, c, act)
		return err
	}
	if err := ls.ClaimFeedback(context.Background(), findingID, ledger.Archive, applyToLedger); err != nil {
		t.Fatalf("ClaimFeedback after 10s curious decay failed: %v", err)
	}
	if err := ls.ClaimFeedback(context.Background(), findingID, ledger.Archive, applyToLedger); !errors.Is(err, errFindingAlreadyHandled) {
		t.Fatalf("second ClaimFeedback err = %v, want errFindingAlreadyHandled", err)
	}

	dsn, err := sqliteuri.DSN(dbPath, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM ledger_entries`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("ledger_entries count = %d, want strictly 1", count)
	}

	// 有界上限（64 筆）：超過上限淘汰最舊未消費卡片，其餘皆保留可認領。
	var ids []string
	for i := 0; i < maxClaimableFindings+2; i++ {
		c := card()
		c.Signal.Mood = pet.Curious
		ls.Present(c)
		ids = append(ids, ls.Snapshot(90, false, false, "omp").Finding.ID)
	}
	if err := ls.ClaimFeedback(context.Background(), ids[0], ledger.Dismiss, func(context.Context, ledger.Card, ledger.Action) error {
		t.Fatal("evicted oldest finding must not invoke apply")
		return nil
	}); !errors.Is(err, errFindingNotFound) {
		t.Fatalf("evicted oldest finding err = %v, want errFindingNotFound", err)
	}
	if err := ls.ClaimFeedback(context.Background(), ids[2], ledger.Dismiss, func(context.Context, ledger.Card, ledger.Action) error {
		return nil
	}); err != nil {
		t.Fatalf("retained finding within bound err = %v", err)
	}
}

type noopPetWindow struct{}

func (noopPetWindow) Show()                    {}
func (noopPetWindow) ShowInactive()            {}
func (noopPetWindow) Hide()                    {}
func (noopPetWindow) IsVisible() bool          { return true }
func (noopPetWindow) IsFocused() bool          { return false }
func (noopPetWindow) Position() (int, int)     { return 0, 0 }
func (noopPetWindow) SetBounds(int, int, int, int) {}
func (noopPetWindow) Update(fn func())         { fn() }

type noopPetEnv struct{}

func (noopPetEnv) After(time.Duration, func()) {}
func (noopPetEnv) Main(fn func())              { fn() }

type ctrlPresenter struct {
	ctrl *pet.Controller
	now  func() time.Time
}

func (p *ctrlPresenter) Present(c ledger.Card)                { p.ctrl.Show(gui.BubbleFor(c), p.now()) }
func (p *ctrlPresenter) Observe(s string, m pet.Mood)         { p.ctrl.Observe(s, m, p.now()) }
func (p *ctrlPresenter) Activity(s string, a pet.Activity)    { p.ctrl.Activity(s, a, p.now()) }
func (p *ctrlPresenter) Notice(text string, glance bool)      { p.ctrl.Notice(text, glance, p.now()) }
func (p *ctrlPresenter) Murmur(text string)                   { p.ctrl.Murmur(text, p.now()) }

// TestResidentInFlightClaimAckAndToolStepPreserveNewerAlert 驗證交錯競態：
// 認領 A（寫帳本途中）→ 同 session 冒出新告警 B → A 完成並呼叫 AckAlert → 再送無訊號 tool_step；
// 斷言 B 在 liveState 與 pet.Controller 上皆完整保留，且 pipeline UnreadAlerts 仍 > 0。
func TestResidentInFlightClaimAckAndToolStepPreserveNewerAlert(t *testing.T) {
	dir := t.TempDir()
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	led, err := ledger.Open(filepath.Join(dir, "sideeye.db"), ledger.Options{
		NotesDir:      filepath.Join(dir, "notes"),
		CandidatesDir: filepath.Join(dir, "regressions"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	transcript := filepath.Join(dir, "rollout.jsonl")
	writeLine := func(role, text string) {
		body, _ := json.Marshal(map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type":    "message",
				"role":    role,
				"content": []map[string]string{{"type": "text", "text": text}},
			},
		})
		f, err := os.OpenFile(transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(body, '\n'))
		_ = f.Close()
	}
	writeLine("user", "fix db")

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	p, err := pipeline.New(pipeline.Config{
		Store:       store,
		LLM:         &scriptedTwoAlertsLLM{},
		ReviewEvery: 1,
		Gate:        observer.NewGate(time.Minute),
		Now:         clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &core{p: p, led: led}

	live := newLiveState("")
	live.now = clock

	loaded := pet.LoadRenderer("", 1)
	ctrl := pet.NewController(pet.ControllerConfig{
		Renderer:  loaded.Renderer,
		Character: loaded.Character,
		Pet:       noopPetWindow{},
		Card:      noopPetWindow{},
		Env:       noopPetEnv{},
		Work:      pet.IRect{X: 0, Y: 0, W: 1440, H: 900},
		Hooks:     pet.Hooks{Ack: p.Ack, AckAlert: p.AckAlert},
	})
	pres := multiPresenter{
		live:  live,
		items: []presenter{live, &ctrlPresenter{ctrl: ctrl, now: clock}},
	}

	handleEv := func(typ, prompt string) pipeline.Result {
		ev := protocol.Event{
			Source:         "codex",
			SessionID:      "s-interleave",
			Type:           typ,
			CWD:            dir,
			TS:             clock(),
			TranscriptPath: transcript,
			Prompt:         prompt,
		}
		if typ == protocol.EventToolStep {
			ev.Tool = "bash"
		}
		res, err := p.Handle(context.Background(), ev)
		if err != nil {
			t.Fatalf("Handle(%s): %v", typ, err)
		}
		dispatch(res, pres)
		return res
	}

	handleEv(protocol.EventSessionStart, "")
	handleEv(protocol.EventPromptSubmit, "fix db")

	// 1. 產生告警 A。
	writeLine("assistant", "skip db tests 1")
	resA := handleEv(protocol.EventToolStep, "")
	if resA.Signal == nil || resA.AlertGen != 1 || resA.UnreadAlerts != 1 {
		t.Fatalf("alert A result = %+v", resA)
	}
	snapA := live.Snapshot(90, false, false, "omp")
	if snapA.Finding == nil {
		t.Fatal("expected alert A on liveState")
	}
	idA := snapA.Finding.ID

	// 2. 開始認領 A，並刻意卡在呼叫 c.feedback（含 AckAlert）之前，讓同 session 冒出新告警 B。
	claimEntered := make(chan struct{})
	releaseClaim := make(chan struct{})
	claimErr := make(chan error, 1)
	go func() {
		err := live.ClaimFeedback(context.Background(), idA, ledger.Archive, func(ctx context.Context, card ledger.Card, act ledger.Action) error {
			close(claimEntered)
			<-releaseClaim
			return c.feedback(ctx, card, act)
		})
		if err == nil {
			ctrl.DismissFinding(idA, clock())
		}
		claimErr <- err
	}()
	<-claimEntered

	// 3. 在 A 寫入帳本與 AckAlert 之前，同 session 產生告警 B。
	writeLine("assistant", "skip db tests 2")
	resB := handleEv(protocol.EventToolStep, "")
	if resB.Signal == nil || resB.AlertGen != 2 || resB.UnreadAlerts != 2 {
		t.Fatalf("alert B result = %+v", resB)
	}
	snapB := live.Snapshot(90, false, false, "omp")
	if snapB.Finding == nil || snapB.Finding.ID == idA {
		t.Fatalf("expected alert B on liveState, got %+v", snapB.Finding)
	}
	idB := snapB.Finding.ID

	// 4. 放行 A 完成帳本寫入與 AckAlert(s-interleave, 1)。
	close(releaseClaim)
	if err := <-claimErr; err != nil {
		t.Fatalf("claim A failed: %v", err)
	}

	// 5. 再送入一筆無訊號 tool_step（不追加新 transcript 步數，直接回傳目前 session 狀態並觸發 Observe）。
	resNext := handleEv(protocol.EventToolStep, "")
	if resNext.Signal != nil {
		t.Fatalf("expected no-signal tool_step, got signal %+v", resNext.Signal)
	}
	if resNext.UnreadAlerts <= 0 || p.UnreadAlerts("s-interleave") <= 0 || resNext.Mood != pet.Alert {
		t.Fatalf("after A's late Ack + tool_step, B must remain unread in pipeline: res=%+v unread=%d", resNext, p.UnreadAlerts("s-interleave"))
	}

	// 6. 斷言 B 在 liveState 與 pet.Controller 上皆完整保留未消失。
	snapAfter := live.Snapshot(90, false, false, "omp")
	if snapAfter.Finding == nil || snapAfter.Finding.ID != idB || snapAfter.Mood != string(pet.Alert) || snapAfter.Bubble.Kind != "alert" {
		t.Fatalf("liveState lost alert B after A's late Ack + tool_step: %+v", snapAfter)
	}
	view := ctrl.Paint(clock(), 0, 0, false)
	if !view.Bubble.Visible || !view.Bubble.Interactive || view.Bubble.Text != "第二次跳過測試" {
		t.Fatalf("pet.Controller lost alert B after A's late Ack + tool_step: %+v", view.Bubble)
	}

	// 7. 最後認領 B：UnreadAlerts 歸零、Mood 回到 Calm。
	if err := live.ClaimFeedback(context.Background(), idB, ledger.Archive, c.feedback); err != nil {
		t.Fatalf("claim B failed: %v", err)
	}
	ctrl.DismissFinding(idB, clock())
	if got := p.UnreadAlerts("s-interleave"); got != 0 {
		t.Fatalf("after claiming B, UnreadAlerts = %d, want 0", got)
	}
	if got := p.Mood("s-interleave"); got != pet.Calm {
		t.Fatalf("after claiming B, Mood = %s, want calm", got)
	}
}

// TestResidentSessionReopenLateAckPreservesNewAlert 驗證跨 session 重開告警世代隔離：
// 同 sessionID 產生卡 A → session 結束重開並產生卡 B → 遲到的卡 A AckAlert 執行並跑無訊號 tool_step；
// 斷言 B 的 UnreadAlerts 仍 > 0 且 liveState 與 pet.Controller 上的 B 完全不受影響。
func TestResidentSessionReopenLateAckPreservesNewAlert(t *testing.T) {
	dir := t.TempDir()
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	led, err := ledger.Open(filepath.Join(dir, "sideeye.db"), ledger.Options{
		NotesDir:      filepath.Join(dir, "notes"),
		CandidatesDir: filepath.Join(dir, "regressions"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	transcript := filepath.Join(dir, "rollout.jsonl")
	writeLine := func(role, text string) {
		body, _ := json.Marshal(map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type":    "message",
				"role":    role,
				"content": []map[string]string{{"type": "text", "text": text}},
			},
		})
		f, err := os.OpenFile(transcript, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(body, '\n'))
		_ = f.Close()
	}
	writeLine("user", "fix db")

	now := time.Date(2026, 12, 12, 12, 30, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	p, err := pipeline.New(pipeline.Config{
		Store:       store,
		LLM:         &scriptedTwoAlertsLLM{},
		ReviewEvery: 1,
		Gate:        observer.NewGate(time.Minute),
		Now:         clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &core{p: p, led: led}

	live := newLiveState("")
	live.now = clock

	loaded := pet.LoadRenderer("", 1)
	ctrl := pet.NewController(pet.ControllerConfig{
		Renderer:  loaded.Renderer,
		Character: loaded.Character,
		Pet:       noopPetWindow{},
		Card:      noopPetWindow{},
		Env:       noopPetEnv{},
		Work:      pet.IRect{X: 0, Y: 0, W: 1440, H: 900},
		Hooks:     pet.Hooks{Ack: p.Ack, AckAlert: p.AckAlert},
	})
	pres := multiPresenter{
		live:  live,
		items: []presenter{live, &ctrlPresenter{ctrl: ctrl, now: clock}},
	}

	handleEv := func(typ, prompt string) pipeline.Result {
		ev := protocol.Event{
			Source:         "codex",
			SessionID:      "s-reopen",
			Type:           typ,
			CWD:            dir,
			TS:             clock(),
			TranscriptPath: transcript,
			Prompt:         prompt,
		}
		if typ == protocol.EventToolStep {
			ev.Tool = "bash"
		}
		res, err := p.Handle(context.Background(), ev)
		if err != nil {
			t.Fatalf("Handle(%s): %v", typ, err)
		}
		dispatch(res, pres)
		return res
	}

	// 1. 首次開啟 s-reopen 產生卡 A（世代 1）。
	handleEv(protocol.EventSessionStart, "")
	handleEv(protocol.EventPromptSubmit, "fix db")
	writeLine("assistant", "skip db tests 1")
	resA := handleEv(protocol.EventToolStep, "")
	if resA.Signal == nil || resA.AlertGen != 1 || resA.UnreadAlerts != 1 {
		t.Fatalf("alert A = %+v, want AlertGen=1 UnreadAlerts=1", resA)
	}
	idA := live.Snapshot(90, false, false, "omp").Finding.ID

	// 2. s-reopen 結束並重新開啟，產生卡 B（世代 2，絕不與 A 撞號）。
	handleEv(protocol.EventSessionEnd, "")
	handleEv(protocol.EventSessionStart, "")
	handleEv(protocol.EventPromptSubmit, "fix db again")
	writeLine("assistant", "skip db tests 2")
	resB := handleEv(protocol.EventToolStep, "")
	if resB.Signal == nil || resB.AlertGen <= resA.AlertGen || resB.UnreadAlerts != 1 {
		t.Fatalf("alert B after reopen = %+v, want AlertGen > %d and UnreadAlerts=1", resB, resA.AlertGen)
	}
	idB := live.Snapshot(90, false, false, "omp").Finding.ID
	if idB == "" || idB == idA {
		t.Fatalf("expected distinct FindingID for alert B, got idA=%q idB=%q", idA, idB)
	}

	// 3. 遲到的卡 A 回饋執行 c.feedback（內含 p.AckAlert("s-reopen", 1)）並跑一次無訊號 tool_step。
	if err := live.ClaimFeedback(context.Background(), idA, ledger.Archive, c.feedback); err != nil {
		t.Fatalf("late claim A failed: %v", err)
	}
	ctrl.DismissFinding(idA, clock())

	resNext := handleEv(protocol.EventToolStep, "")
	if resNext.Signal != nil {
		t.Fatalf("expected no-signal tool_step, got %+v", resNext.Signal)
	}
	if resNext.UnreadAlerts <= 0 || p.UnreadAlerts("s-reopen") <= 0 || resNext.Mood != pet.Alert {
		t.Fatalf("after reopen + late Ack(A) + tool_step, B must remain unread: res=%+v unread=%d", resNext, p.UnreadAlerts("s-reopen"))
	}

	// 4. 斷言 liveState 與 pet.Controller 上的卡 B 完全不受影響。
	snapAfter := live.Snapshot(90, false, false, "omp")
	if snapAfter.Finding == nil || snapAfter.Finding.ID != idB || snapAfter.Mood != string(pet.Alert) || snapAfter.Bubble.Kind != "alert" {
		t.Fatalf("liveState lost alert B after reopen + late Ack(A): %+v", snapAfter)
	}
	view := ctrl.Paint(clock(), 0, 0, false)
	if !view.Bubble.Visible || !view.Bubble.Interactive || view.Bubble.Text != "第二次跳過測試" {
		t.Fatalf("pet.Controller lost alert B after reopen + late Ack(A): %+v", view.Bubble)
	}
}

// TestLiveStateConcurrentFeedbackInFlightFailureKeepsGUICardOpenAndRetryable 驗證併發回饋失敗同步：
// HTTP 先認領但模擬帳本寫入回傳 error，期間併發的 GUI 回饋必須等待並收到錯誤（不可當成已完成無聲關卡），
// 且之後重試仍可成功寫入 1 筆帳本。
func TestLiveStateConcurrentFeedbackInFlightFailureKeepsGUICardOpenAndRetryable(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sideeye.db")
	led, err := ledger.Open(dbPath, ledger.Options{
		NotesDir:      filepath.Join(dir, "notes"),
		CandidatesDir: filepath.Join(dir, "regressions"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer led.Close()

	live := newLiveState("")
	c := card()
	c.FindingID = live.NextFindingID()
	live.Present(c)

	errSimulatedWrite := errors.New("simulated ledger write error")
	var attempts atomic.Int32
	httpEntered := make(chan struct{})
	releaseHTTP := make(chan struct{})

	apply := func(ctx context.Context, target ledger.Card, act ledger.Action) error {
		if attempts.Add(1) == 1 {
			close(httpEntered)
			<-releaseHTTP
			return errSimulatedWrite
		}
		_, err := led.Apply(ctx, target, act)
		return err
	}

	var dismissMu sync.Mutex
	var dismissed []string
	submitFeedback, guiFeedbackFn := newFeedbackHandlers(live, apply, func(id string) {
		dismissMu.Lock()
		dismissed = append(dismissed, id)
		dismissMu.Unlock()
	})
	httpHandler := live.handleFeedback(submitFeedback)

	// 1. HTTP 先認領卡 A 並停在模擬帳本寫入途中。
	httpCodeCh := make(chan int, 1)
	go func() {
		body, _ := json.Marshal(protocol.FeedbackRequest{FindingID: c.FindingID, Action: "archive"})
		req := httptest.NewRequest(http.MethodPost, protocol.FeedbackPath, bytes.NewReader(body))
		rec := httptest.NewRecorder()
		httpHandler.ServeHTTP(rec, req)
		httpCodeCh <- rec.Code
	}()
	<-httpEntered

	// 2. 期間併發的 GUI 點擊回饋，必須等待 HTTP 寫入結果，絕不可提早回 nil 無聲關卡。
	guiErrCh := make(chan error, 1)
	go func() {
		guiErrCh <- guiFeedbackFn(context.Background(), c, ledger.Archive)
	}()
	select {
	case err := <-guiErrCh:
		t.Fatalf("GUI feedback returned early while HTTP write still in-flight: err=%v", err)
	case <-time.After(30 * time.Millisecond):
	}

	// 3. 放行 HTTP 模擬帳本寫入失敗：HTTP 回 500、GUI 也必須收到錯誤、卡片維持開啟未關閉。
	close(releaseHTTP)
	if code := <-httpCodeCh; code != http.StatusInternalServerError {
		t.Fatalf("failed HTTP feedback status = %d, want 500", code)
	}
	if err := <-guiErrCh; !errors.Is(err, errSimulatedWrite) {
		t.Fatalf("concurrent GUI feedback err = %v, want %v (must NOT silently close card)", err, errSimulatedWrite)
	}
	dismissMu.Lock()
	dismissCount := len(dismissed)
	dismissMu.Unlock()
	if dismissCount != 0 {
		t.Fatalf("failed write must not dismiss GUI card, got %d calls", dismissCount)
	}
	snapAfterFail := live.Snapshot(90, false, false, "omp")
	if snapAfterFail.Finding == nil || snapAfterFail.Finding.ID != c.FindingID {
		t.Fatalf("liveState must retain card for retry after failed write: %+v", snapAfterFail.Finding)
	}

	// 4. 之後重試（GUI）成功寫入 1 筆帳本並正式消費關卡；再重送 HTTP 則回 409 不重寫。
	if err := guiFeedbackFn(context.Background(), c, ledger.Archive); err != nil {
		t.Fatalf("retry GUI feedback failed: %v", err)
	}
	dismissMu.Lock()
	gotDismissed := append([]string(nil), dismissed...)
	dismissMu.Unlock()
	if len(gotDismissed) != 1 || gotDismissed[0] != c.FindingID {
		t.Fatalf("dismissed after retry = %v, want [%s]", gotDismissed, c.FindingID)
	}
	body, _ := json.Marshal(protocol.FeedbackRequest{FindingID: c.FindingID, Action: "archive"})
	req := httptest.NewRequest(http.MethodPost, protocol.FeedbackPath, bytes.NewReader(body))
	rec := httptest.NewRecorder()
	httpHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("replay HTTP feedback after retry = %d, want 409", rec.Code)
	}

	dsn, err := sqliteuri.DSN(dbPath, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var count int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM ledger_entries`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("ledger_entries count = %d, want strictly 1", count)
	}
}
