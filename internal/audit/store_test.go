package audit

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/jsonl"
	"github.com/TinyYana/SideEye/internal/protocol"
)

func TestRenderThirdPerson(t *testing.T) {
	cases := []struct {
		name string
		step adapter.Step
		want string
	}{
		{
			"user",
			adapter.Step{Kind: adapter.KindMessage, Role: "user", Text: "add a retry"},
			"[STEP 7] Developer requested: add a retry\n",
		},
		{
			"assistant",
			adapter.Step{Kind: adapter.KindMessage, Role: "assistant", Text: "done"},
			"[STEP 7] MainAgent said: done\n",
		},
		{
			"tool call",
			adapter.Step{Kind: adapter.KindToolCall, Tool: "shell", Text: "go test ./..."},
			"[STEP 7] MainAgent ran shell: go test ./...\n",
		},
		{
			"tool result",
			adapter.Step{Kind: adapter.KindToolResult, Text: "ok\texample.com/db\t0.2s"},
			"[STEP 7] Tool result: ok\texample.com/db\t0.2s\n",
		},
		{
			"session meta",
			adapter.Step{Kind: adapter.KindSessionMeta, Text: "/repo", Source: protocol.SourceForeground},
			"[STEP 7] Session metadata: /repo source=foreground\n",
		},
		{
			"session exit",
			adapter.Step{Kind: adapter.KindSessionExit},
			"[STEP 7] Session ended\n",
		},
		{
			"task complete",
			adapter.Step{Kind: adapter.KindTaskComplete, Text: "all done"},
			"[STEP 7] MainAgent finished the task: all done\n",
		},
	}
	for _, c := range cases {
		if got := Render(7, c.step); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRenderClipsLongText(t *testing.T) {
	got := Render(1, adapter.Step{Kind: adapter.KindToolResult, Text: strings.Repeat("a", MaxTextBytes+100)})
	if !strings.Contains(got, "[truncated]") {
		t.Fatal("missing truncation marker")
	}
	if len(got) > MaxTextBytes+64 {
		t.Fatalf("rendered length %d exceeds clip bound", len(got))
	}
}

func newStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return s, ctx
}

func pending(kind adapter.Kind, role, text, line string) PendingStep {
	return PendingStep{
		Step:        adapter.Step{Kind: kind, Role: role, Text: text},
		Fingerprint: Fingerprint([]byte(line)),
	}
}

func TestStoreLocksAppendOnlySteps(t *testing.T) {
	s, ctx := newStore(t)
	batch := []PendingStep{
		pending(adapter.KindMessage, "user", "hello", "line-1"),
		pending(adapter.KindMessage, "assistant", "hi", "line-2"),
	}
	added, err := s.Commit(ctx, "s1", "", nil, batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 2 || added[0].Seq != 1 || added[1].Seq != 2 {
		t.Fatalf("added = %+v", added)
	}
	if added[0].Rendered != "[STEP 1] Developer requested: hello\n" {
		t.Fatalf("rendered = %q", added[0].Rendered)
	}

	// 重播同一批內容不再新增，既有渲染位元組不變。
	replay, err := s.Commit(ctx, "s1", "", nil, []PendingStep{
		{Step: adapter.Step{Kind: adapter.KindToolResult, Text: "different"}, Fingerprint: batch[0].Fingerprint},
		batch[1],
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(replay) != 0 {
		t.Fatalf("replay added %d steps", len(replay))
	}
	steps, err := s.Steps(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || steps[0].Rendered != added[0].Rendered {
		t.Fatalf("locked steps changed: %+v", steps)
	}

	if _, err := s.db.Exec(`UPDATE steps SET rendered = 'tampered' WHERE session_id = 's1'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("update guard: %v", err)
	}
	if _, err := s.db.Exec(`DELETE FROM steps WHERE session_id = 's1'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("delete guard: %v", err)
	}
}

func TestStoreCheckpointRoundTrip(t *testing.T) {
	s, ctx := newStore(t)
	cp := jsonl.Checkpoint{
		Initialized: true,
		Offset:      42,
		Lines:       3,
		FileSize:    42,
		ID:          jsonl.FileID{Dev: 1, Ino: 2},
		Head:        [32]byte{1},
		Tail:        [32]byte{2},
		Replaying:   true,
	}
	if _, err := s.Commit(ctx, "s1", "/tmp/t.jsonl", &cp, nil); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Checkpoint(ctx, "s1", "/tmp/t.jsonl")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(got, cp) {
		t.Fatalf("checkpoint = %+v, want %+v", got, cp)
	}
	if _, ok, err := s.Checkpoint(ctx, "s1", "/tmp/other.jsonl"); err != nil || ok {
		t.Fatalf("missing checkpoint: ok=%v err=%v", ok, err)
	}
}

func TestStoreRejectsEmptySession(t *testing.T) {
	s, ctx := newStore(t)
	if _, err := s.Commit(ctx, "", "", nil, nil); err == nil {
		t.Fatal("empty session accepted")
	}
}
