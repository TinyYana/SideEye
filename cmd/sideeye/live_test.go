package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

type liveEvent struct {
	kind    string // act 或 note
	session string
	act     pet.Activity
	text    string
	glance  bool
}

// liveRecorder 記下常駐迴圈對桌寵的每一個呼叫，事件迴圈在背景 goroutine 執行，所以加鎖。
type liveRecorder struct {
	mu  sync.Mutex
	log []liveEvent
}

func (r *liveRecorder) Present(ledger.Card)      {}
func (r *liveRecorder) Observe(string, pet.Mood) {}
func (r *liveRecorder) Activity(s string, a pet.Activity) {
	r.mu.Lock()
	r.log = append(r.log, liveEvent{kind: "act", session: s, act: a})
	r.mu.Unlock()
}
func (r *liveRecorder) Notice(text string, glance bool) {
	r.mu.Lock()
	r.log = append(r.log, liveEvent{kind: "note", text: text, glance: glance})
	r.mu.Unlock()
}
func (r *liveRecorder) Murmur(text string) {
	r.mu.Lock()
	r.log = append(r.log, liveEvent{kind: "murmur", text: text})
	r.mu.Unlock()
}
func (r *liveRecorder) snapshot() []liveEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]liveEvent(nil), r.log...)
}

func (r *liveRecorder) notes() (out []liveEvent) {
	for _, e := range r.snapshot() {
		if e.kind == "note" {
			out = append(out, e)
		}
	}
	return out
}

func (r *liveRecorder) acts(session string) (out []pet.Activity) {
	for _, e := range r.snapshot() {
		if e.kind == "act" && e.session == session {
			out = append(out, e.act)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("等不到：%s", what)
}

func startLoop(t *testing.T, c *core, stderr io.Writer) (chan protocol.Event, chan struct{}, *liveRecorder) {
	t.Helper()
	events, pings := make(chan protocol.Event), make(chan struct{}, 1)
	rec := &liveRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.eventLoop(ctx, events, rec, stderr); close(done) }()
	go pingLoop(ctx, pings, rec)
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return events, pings, rec
}

func TestEventLoopLiveReactions(t *testing.T) {
	c, _, _ := testCore(t)
	var errb bytes.Buffer
	events, pings, rec := startLoop(t, c, &errb)
	send := func(source, session, typ string) {
		ev := protocol.Event{Source: source, SessionID: session, Type: typ, CWD: "/w", TS: time.Now().UTC()}
		switch typ {
		case protocol.EventPromptSubmit:
			ev.Prompt = "hi"
		case protocol.EventToolStep:
			ev.Tool = "exec"
		}
		events <- ev
	}

	send("codex", "s1", protocol.EventSessionStart)
	send("codex", "s1", protocol.EventPromptSubmit)
	send("codex", "s1", protocol.EventToolStep)
	send("codex", "s1", protocol.EventTurnStop)
	send("claude", "s2", protocol.EventSessionStart) // 同一次常駐不再重複開場
	pings <- struct{}{}
	send("codex", "s1", protocol.EventSessionEnd)
	waitFor(t, "session_end 處理完", func() bool { return len(rec.acts("s1")) >= 7 })

	if got := rec.acts("s1"); !equalActs(got, []pet.Activity{
		pet.ActWorking,                 // session_start（處理後）
		pet.ActWorking, pet.ActWorking, // prompt_submit 前後
		pet.ActWorking, pet.ActWorking, // tool_step 前後
		pet.ActFinished, // turn_stop
		pet.ActLeft,     // session_end
	}) {
		t.Errorf("s1 的專注序列：%v", got)
	}
	notes := rec.notes()
	if len(notes) != 2 {
		t.Fatalf("應只有一次開場與一次 ping 便箋：%+v", notes)
	}
	// ping 走獨立的 goroutine，與開場便箋的先後不固定。
	for _, n := range notes {
		switch n.text {
		case noticeSession("codex"):
			if n.glance {
				t.Errorf("第一次 session_start 的開場便箋不側目：%+v", n)
			}
		case noticePing:
			if !n.glance {
				t.Errorf("ping 便箋應側目並說連線正常：%+v", n)
			}
		default:
			t.Errorf("多出來的便箋：%+v", n)
		}
	}
}

func equalActs(a, b []pet.Activity) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 模型呼叫失敗要寫進 stderr，不再讓桌寵靜默、使用者無從查起。
func TestEventLoopLogsProviderFailure(t *testing.T) {
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	c, _, _ := testCore(t)
	p, err := pipeline.New(pipeline.Config{Store: store, LLM: failingLLM{provider.ErrCLITimeout}})
	if err != nil {
		t.Fatal(err)
	}
	c.p = p
	var errb lockedBuffer
	events, _, rec := startLoop(t, c, &errb)
	_ = rec
	events <- protocol.Event{Source: "codex", SessionID: "s9", Type: protocol.EventPromptSubmit, Prompt: "做事", CWD: "/w", TS: time.Now().UTC()}
	waitFor(t, "stderr 出現失敗原因", func() bool { return bytes.Contains(errb.Bytes(), []byte("審查沒有結果")) })
	if got := errb.String(); !bytes.Contains([]byte(got), []byte("s9")) || !bytes.Contains([]byte(got), []byte("cli_timeout")) {
		t.Errorf("日誌應帶 session 與原因：%q", got)
	}
}

type failingLLM struct{ err error }

func (f failingLLM) Complete(context.Context, provider.Request) (provider.Response, error) {
	return provider.Response{}, f.err
}

// lockedBuffer 讓測試能在事件迴圈寫入時讀取。
type lockedBuffer struct {
	bytes.Buffer
	mu sync.Mutex
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}
func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.Buffer.Bytes()...)
}
func (b *lockedBuffer) String() string { return string(b.Bytes()) }

// 第一個事件就是提問的背景 worker：先前擺出的專注要被撤回，桌寵不會為它卡 90 秒。
func TestEventLoopRetractsFocusForBackgroundSession(t *testing.T) {
	c, _, _ := testCore(t)
	events, _, rec := startLoop(t, c, io.Discard)
	meta := `{"type":"session_meta","payload":{"id":"bg","cwd":"/w","source":{"subagent":{"thread_spawn":{}}}}}`
	path := filepath.Join(t.TempDir(), "bg.jsonl")
	if err := os.WriteFile(path, []byte(meta+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	events <- protocol.Event{Source: "codex", SessionID: "bg", Type: protocol.EventPromptSubmit, Prompt: "x", CWD: "/w", TranscriptPath: path, TS: time.Now().UTC()}
	waitFor(t, "撤回專注", func() bool { return len(rec.acts("bg")) >= 2 })
	got := rec.acts("bg")
	if got[0] != pet.ActWorking || got[len(got)-1] != pet.ActLeft {
		t.Fatalf("先專注、判定背景後撤回：%v", got)
	}
	if len(rec.notes()) != 0 {
		t.Errorf("背景 session 不該觸發開場便箋：%+v", rec.notes())
	}
}

// blockingLLM 的 Complete 一直卡到 release 才回，模擬模型審查中。
type blockingLLM struct {
	entered chan struct{}
	release chan struct{}
}

func (b blockingLLM) Complete(ctx context.Context, _ provider.Request) (provider.Response, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return provider.Response{Text: `{"status":"silent"}`}, nil
	case <-ctx.Done():
		return provider.Response{}, ctx.Err()
	}
}

// 事件迴圈卡在 Stage 1 模型呼叫時，ping 必須立刻到桌寵，不能排在審查後面。
func TestPingReachesPresenterWhileStage1IsBlocked(t *testing.T) {
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	c, _, _ := testCore(t)
	llm := blockingLLM{entered: make(chan struct{}, 1), release: make(chan struct{})}
	p, err := pipeline.New(pipeline.Config{Store: store, LLM: llm})
	if err != nil {
		t.Fatal(err)
	}
	c.p = p
	events, pings, rec := startLoop(t, c, io.Discard)
	t.Cleanup(func() { close(llm.release) }) // 先於 startLoop 的 cleanup 執行（後進先出），讓迴圈能退出

	events <- protocol.Event{Source: "codex", SessionID: "s1", Type: protocol.EventSessionStart, CWD: "/w", TS: time.Now().UTC()}
	events <- protocol.Event{Source: "codex", SessionID: "s1", Type: protocol.EventPromptSubmit, Prompt: "hi", CWD: "/w", TS: time.Now().UTC()}
	select {
	case <-llm.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Stage 1 沒有開始")
	}

	pings <- struct{}{}
	waitFor(t, "模型仍卡住時 ping 便箋已送到桌寵", func() bool {
		for _, n := range rec.notes() {
			if n.text == noticePing {
				return true
			}
		}
		return false
	})
}
