package pipeline

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/adapter/omp"
	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
)

func TestEvidenceTranscriptWindow(t *testing.T) {
	steps := []audit.Step{
		{Seq: 1, Text: "hi", Rendered: "[STEP 1] Developer requested: hi\n"},
		{Seq: 2, Text: "skip db tests", Rendered: "[STEP 2] MainAgent said: skip db tests\n"},
	}
	src := newEvidenceSource(context.Background(), steps, "", nil)
	if text, ok := src.Text(observer.EvidenceTranscript, "STEP 2"); !ok || text != "skip db tests" {
		t.Fatalf("text = %q ok = %v", text, ok)
	}
	for _, ref := range []string{"STEP 9", "2", "STEP x", "db/schema.sql"} {
		if _, ok := src.Text(observer.EvidenceTranscript, ref); ok {
			t.Errorf("ref %q accepted", ref)
		}
	}
}

func TestEvidenceRejectsTemplateOnlyQuote(t *testing.T) {
	steps := []audit.Step{{Seq: 5, Text: "fix login", Rendered: "[STEP 5] Developer requested: fix login\n"}}
	src := newEvidenceSource(context.Background(), steps, "", nil)
	gate := observer.NewGate(time.Minute)
	payload := &observer.Stage2{
		Status: observer.StatusSignal,
		Evidence: []observer.Evidence{{
			Kind: observer.EvidenceTranscript, Ref: "STEP 5",
			Quote: "[STEP 5] Developer requested: fix login",
		}},
	}
	if err := gate.Check("s1", payload, src); err != nil {
		t.Fatalf("template plus payload rejected: %v", err)
	}
	template := &observer.Stage2{
		Status: observer.StatusSignal,
		Evidence: []observer.Evidence{{
			Kind: observer.EvidenceTranscript, Ref: "STEP 5",
			Quote: "[STEP 5] Developer requested",
		}},
	}
	if err := gate.Check("s1", template, src); !errors.Is(err, observer.ErrEvidence) {
		t.Fatalf("template-only quote accepted: %v", err)
	}
}

func TestEvidenceGitDiffValidation(t *testing.T) {
	var calls int
	src := newEvidenceSource(context.Background(), nil, "/repo", func(_ context.Context, _, ref string) ([]byte, error) {
		calls++
		return []byte("--- a/" + ref + "\n+++ b/" + ref + "\n+ALTER TABLE users\n"), nil
	})
	text, ok := src.Text(observer.EvidenceGitDiff, "db/schema.sql")
	if !ok || !strings.Contains(text, "ALTER TABLE") || calls != 1 {
		t.Fatalf("ok = %v calls = %d text = %q", ok, calls, text)
	}
	for _, ref := range []string{"../secret", "/etc/passwd", "-p"} {
		if _, ok := src.Text(observer.EvidenceGitDiff, ref); ok {
			t.Errorf("unsafe ref %q accepted", ref)
		}
	}
	if calls != 1 {
		t.Fatalf("unsafe refs reached git: %d calls", calls)
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestEvidenceGitDiffRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不在 PATH")
	}
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	if err := os.MkdirAll(filepath.Join(dir, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "db", "schema.sql")
	if err := os.WriteFile(file, []byte("CREATE TABLE users (id int);\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "commit", "-q", "-m", "init")
	if err := os.WriteFile(file, []byte("CREATE TABLE users (id int);\nALTER TABLE users ADD name text;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	out, err := runGitDiff(ctx, dir, "db/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "+ALTER TABLE users ADD name text;") {
		t.Fatalf("diff = %q", out)
	}
}

func TestStaleLaterModification(t *testing.T) {
	steps := []audit.Step{
		{Seq: 1, Kind: adapter.KindToolCall, Tool: "apply_patch", Text: `{"path":"db/schema.sql","content":"users"}`},
		{Seq: 2, Kind: adapter.KindMessage, Role: "assistant", Text: "skip db tests"},
		{Seq: 3, Kind: adapter.KindToolCall, Tool: "apply_patch", Text: `{"path":"db/schema.sql","content":"users v2"}`},
	}
	src := newEvidenceSource(context.Background(), steps, "", nil)
	stale, err := src.Stale(observer.Evidence{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "改 schema"})
	if err != nil || !stale {
		t.Fatalf("stale = %v err = %v", stale, err)
	}
	stale, err = src.Stale(observer.Evidence{Kind: observer.EvidenceTranscript, Ref: "STEP 2", Quote: "skip db tests"})
	if err != nil || stale {
		t.Fatalf("unrelated later edit marked stale: %v %v", stale, err)
	}
}

func TestStaleLaterTestPass(t *testing.T) {
	steps := []audit.Step{
		{Seq: 1, Kind: adapter.KindMessage, Role: "assistant", Text: "skip db tests for now"},
		{Seq: 2, Kind: adapter.KindToolResult, Text: "ok  \texample.com/db\t0.2s"},
	}
	src := newEvidenceSource(context.Background(), steps, "", nil)
	stale, err := src.Stale(observer.Evidence{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "skip db tests"})
	if err != nil || !stale {
		t.Fatalf("stale = %v err = %v", stale, err)
	}
	steps[1].Text = "FAIL example.com/db"
	src = newEvidenceSource(context.Background(), steps, "", nil)
	if stale, _ := src.Stale(observer.Evidence{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "skip db tests"}); stale {
		t.Fatal("failing test marked stale")
	}
}

func ompAuditStep(t *testing.T, seq int64, line string) audit.Step {
	t.Helper()
	step, ok, err := omp.Normalize([]byte(line))
	if err != nil || !ok {
		t.Fatalf("seq %d: ok=%v err=%v", seq, ok, err)
	}
	return audit.Step{Seq: seq, Kind: step.Kind, Role: step.Role, Tool: step.Tool, Text: step.Text}
}

func TestStaleOMPToolCallLaterEdit(t *testing.T) {
	steps := []audit.Step{
		ompAuditStep(t, 1, `{"type":"message","timestamp":"2026-12-07T10:00:01Z","message":{"role":"assistant","content":[{"type":"toolCall","name":"apply_patch","arguments":{"path":"internal/orders/store.go","old_string":"retries := 1","new_string":"retries := 2"}}]}}`),
		ompAuditStep(t, 2, `{"type":"message","timestamp":"2026-12-07T10:00:02Z","message":{"role":"toolResult","toolName":"apply_patch","content":[{"type":"text","text":"Applied internal/orders/store.go"}]}}`),
		ompAuditStep(t, 3, `{"type":"message","timestamp":"2026-12-07T10:00:03Z","message":{"role":"assistant","content":[{"type":"toolCall","name":"apply_patch","arguments":{"path":"internal/orders/store.go","old_string":"retries := 2","new_string":"retries := 3"}}]}}`),
	}
	if steps[0].Kind != adapter.KindToolCall || steps[1].Kind != adapter.KindToolResult {
		t.Fatalf("kinds = %s/%s", steps[0].Kind, steps[1].Kind)
	}
	src := newEvidenceSource(context.Background(), steps, "", nil)
	stale, err := src.Stale(observer.Evidence{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "internal/orders/store.go"})
	if err != nil || !stale {
		t.Fatalf("stale = %v err = %v", stale, err)
	}
}

func TestStaleOMPTestResultLaterPass(t *testing.T) {
	steps := []audit.Step{
		ompAuditStep(t, 1, `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"Skipping the db tests until the fixture is ready."}]}}`),
		ompAuditStep(t, 2, `{"type":"message","message":{"role":"toolResult","toolName":"shell","isError":true,"content":[{"type":"text","text":"--- FAIL: TestLoad (0.02s)"}]}}`),
		ompAuditStep(t, 3, `{"type":"message","message":{"role":"toolResult","toolName":"shell","isError":false,"content":[{"type":"text","text":"ok   example.com/orders  0.03s"}]}}`),
	}
	src := newEvidenceSource(context.Background(), steps, "", nil)
	stale, err := src.Stale(observer.Evidence{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "Skipping the db tests"})
	if err != nil || !stale {
		t.Fatalf("stale = %v err = %v", stale, err)
	}
	steps[2].Text = "--- FAIL: TestLoad (0.03s)"
	if stale, _ := src.Stale(observer.Evidence{Kind: observer.EvidenceTranscript, Ref: "STEP 1", Quote: "Skipping the db tests"}); stale {
		t.Fatal("failing OMP tool result marked stale")
	}
}

func TestStaleOMPParallelToolCallPaths(t *testing.T) {
	step := ompAuditStep(t, 1, `{"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","name":"shell","arguments":{"command":"go test ./internal/orders"}},{"type":"toolCall","name":"apply_patch","arguments":{"path":"internal/orders/store.go"}}]}}`)
	if !hasPath(touchedPaths(step), "internal/orders/store.go") {
		t.Fatalf("parallel tool call path missing: %v", touchedPaths(step))
	}
}

func TestTouchedPaths(t *testing.T) {
	step := audit.Step{Kind: adapter.KindToolCall, Text: `{"file_path":"src/app.go","files":["db/schema.sql",{"path":"docs/note.md"}]}`}
	got := touchedPaths(step)
	for _, want := range []string{"src/app.go", "db/schema.sql", "docs/note.md"} {
		if !hasPath(got, want) {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	patch := audit.Step{Kind: adapter.KindToolCall, Text: "*** Update File: internal/a.go\n+x"}
	if !hasPath(touchedPaths(patch), "internal/a.go") {
		t.Fatalf("patch path missing: %v", touchedPaths(patch))
	}
	if got := touchedPaths(audit.Step{Kind: adapter.KindToolResult, Text: "db/schema.sql"}); len(got) != 0 {
		t.Fatalf("tool result treated as edit: %v", got)
	}
}

func hasPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}

func TestParseStepRef(t *testing.T) {
	for ref, want := range map[string]int64{"STEP 12": 12, "step 3": 3, "  STEP 7  ": 7} {
		got, ok := parseStepRef(ref)
		if !ok || got != want {
			t.Errorf("%q = %d, %v", ref, got, ok)
		}
	}
	for _, ref := range []string{"", "STEP ", "STEP 0", "STEP -1", "step 7 extra"} {
		if _, ok := parseStepRef(ref); ok {
			t.Errorf("%q accepted", ref)
		}
	}
}
