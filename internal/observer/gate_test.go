package observer

import (
	"errors"
	"testing"
	"time"
)

type fakeSource struct {
	texts map[string]string
	stale map[string]bool
	err   error
}

func (f fakeSource) key(kind, ref string) string { return kind + "|" + ref }

func (f fakeSource) Text(kind, ref string) (string, bool) {
	got, ok := f.texts[f.key(kind, ref)]
	return got, ok
}

func (f fakeSource) Stale(ev Evidence) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.stale[f.key(ev.Kind, ev.Ref)], nil
}

func testSignal(topic, ref, quote string) *Stage2 {
	return &Stage2{
		Status:   StatusSignal,
		Tag:      TagHeadsUp,
		TopicKey: topic,
		Evidence: []Evidence{{Kind: EvidenceTranscript, Ref: ref, Quote: quote}},
	}
}

func TestGateAcceptsVerbatimEvidence(t *testing.T) {
	src := fakeSource{texts: map[string]string{
		"transcript|STEP 3": "skip db tests",
		"transcript|STEP 5": "fix login",
	}}
	if err := NewGate(time.Minute).Check("s1", testSignal("t1", "STEP 3", "skip db tests"), src); err != nil {
		t.Fatal(err)
	}
	// 模型可能連模型可見的 [STEP k] 與角色前綴一起引用；比對前會還原成 payload。
	prefixed := testSignal("t2", "STEP 5", "[STEP 5] Developer requested: fix login")
	if err := NewGate(time.Minute).Check("s1", prefixed, src); err != nil {
		t.Fatalf("prefixed payload rejected: %v", err)
	}
}

func TestGateRejectsShortOrTemplateQuotes(t *testing.T) {
	src := fakeSource{texts: map[string]string{
		"transcript|STEP 5": "fix login",
		"git_diff|db/schema.sql": "diff --git a/db/schema.sql b/db/schema.sql\n" +
			"+++ b/db/schema.sql\n@@ -1 +1 @@\n+ALTER TABLE users ADD name text;\n",
	}}
	gate := NewGate(time.Minute)
	transcript := map[string]string{
		"single rune":          "e",
		"template word":        "STEP",
		"short ref":            "STEP 5",
		"prefix only":          "[STEP 5] Developer requested",
		"step only":            "[STEP 5]",
		"actor prefix only":    "MainAgent ran shell",
		"payload too short":    "[STEP 5] Developer requested: fix",
		"tool template only":   "Tool result",
		"session template":     "Session ended",
		"diff template header": "diff --git a/f b/f",
	}
	for name, quote := range transcript {
		sig := testSignal("t1", "STEP 5", quote)
		if err := gate.Check("s1", sig, src); !errors.Is(err, ErrEvidence) {
			t.Errorf("%s: quote %q accepted: %v", name, quote, err)
		}
	}
	diff := testSignal("t1", "STEP 5", "diff --git")
	diff.Evidence[0] = Evidence{Kind: EvidenceGitDiff, Ref: "db/schema.sql", Quote: "diff --git"}
	if err := gate.Check("s1", diff, src); !errors.Is(err, ErrEvidence) {
		t.Errorf("diff template accepted: %v", err)
	}
}

func TestGateRejectsEvidence(t *testing.T) {
	src := fakeSource{texts: map[string]string{"transcript|STEP 3": "skip db tests"}}
	cases := map[string]*Stage2{
		"missing quote": testSignal("t1", "STEP 3", "ran db tests"),
		"missing ref":   testSignal("t1", "STEP 9", "skip db tests"),
	}
	for name, sig := range cases {
		if err := NewGate(time.Minute).Check("s1", sig, src); !errors.Is(err, ErrEvidence) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGateRejectsStaleAndErrors(t *testing.T) {
	src := fakeSource{
		texts: map[string]string{"transcript|STEP 3": "skip db tests"},
		stale: map[string]bool{"transcript|STEP 3": true},
	}
	if err := NewGate(time.Minute).Check("s1", testSignal("t1", "STEP 3", "skip db tests"), src); !errors.Is(err, ErrStale) {
		t.Fatalf("stale: %v", err)
	}
	src.stale = nil
	src.err = errors.New("lookup failed")
	if err := NewGate(time.Minute).Check("s1", testSignal("t1", "STEP 3", "skip db tests"), src); !errors.Is(err, ErrStale) {
		t.Fatalf("source error: %v", err)
	}
}

func TestGateCooldown(t *testing.T) {
	src := fakeSource{texts: map[string]string{
		"transcript|STEP 1":   "alpha payload",
		"transcript|STEP 2":   "beta payload",
		"transcript|step 1":   "alpha payload",
		"transcript| step 1 ": "alpha payload",
	}}
	now := time.Unix(1000, 0)
	gate := NewGate(90 * time.Second)
	gate.Now = func() time.Time { return now }

	first := testSignal("Topic A", "STEP 1", "alpha payload")
	if err := gate.Check("session-a", first, src); err != nil {
		t.Fatal(err)
	}
	gate.Mark("session-a", first)
	if err := gate.Check("session-a", testSignal("topic-b", "STEP 2", "beta payload"), src); err != nil {
		t.Fatalf("different topic/ref: %v", err)
	}
	// 同一 session 的大小寫與空白變體必須命中同一冷卻鍵。
	variant := testSignal("  topic   a ", " step 1 ", "alpha payload")
	if err := gate.Check("session-a", variant, src); !errors.Is(err, ErrCooldown) {
		t.Fatalf("normalized variant: %v", err)
	}
	now = now.Add(91 * time.Second)
	if err := gate.Check("session-a", testSignal("topic-a", "STEP 1", "alpha payload"), src); err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
}

func TestGateCooldownIsolatedBySession(t *testing.T) {
	src := fakeSource{texts: map[string]string{"transcript|STEP 1": "alpha payload"}}
	gate := NewGate(time.Hour)
	gate.Now = func() time.Time { return time.Unix(1000, 0) }
	sig := testSignal("shared-topic", "STEP 1", "alpha payload")
	if err := gate.Check("session-a", sig, src); err != nil {
		t.Fatal(err)
	}
	gate.Mark("session-a", sig)
	if err := gate.Check("session-a", sig, src); !errors.Is(err, ErrCooldown) {
		t.Fatalf("same session not cooled: %v", err)
	}
	if err := gate.Check("session-b", sig, src); err != nil {
		t.Fatalf("different session blocked: %v", err)
	}
}

func TestGateRejectsExtraEvidence(t *testing.T) {
	src := fakeSource{texts: map[string]string{"transcript|STEP 1": "alpha payload"}}
	sig := testSignal("t1", "STEP 1", "alpha payload")
	sig.Evidence = append(sig.Evidence, Evidence{Kind: EvidenceGitDiff, Ref: "db/schema.sql", Quote: "DROP TABLE"})
	if err := NewGate(time.Minute).Check("s1", sig, src); !errors.Is(err, ErrEvidence) {
		t.Fatalf("second evidence: %v", err)
	}
}

func TestQuoteForMatch(t *testing.T) {
	cases := []struct {
		name  string
		ev    Evidence
		match string
		ok    bool
	}{
		{"transcript payload", Evidence{Kind: EvidenceTranscript, Quote: "fix login"}, "fix login", true},
		{"transcript prefix", Evidence{Kind: EvidenceTranscript, Quote: "[STEP 5] Developer requested: fix login"}, "fix login", true},
		{"transcript short", Evidence{Kind: EvidenceTranscript, Quote: "e"}, "", false},
		{"transcript template", Evidence{Kind: EvidenceTranscript, Quote: "[STEP 5] Developer requested"}, "", false},
		{"git diff payload", Evidence{Kind: EvidenceGitDiff, Quote: "+ALTER TABLE"}, "+ALTER TABLE", true},
		{"git diff template", Evidence{Kind: EvidenceGitDiff, Quote: "diff --git a/f b/f"}, "", false},
		{"git diff hunk", Evidence{Kind: EvidenceGitDiff, Quote: "@@ -1 +1 @@\n--- a/f\n+++ b/f"}, "", false},
	}
	for _, c := range cases {
		got, ok := quoteForMatch(c.ev)
		if ok != c.ok || got != c.match {
			t.Errorf("%s: got %q, %v; want %q, %v", c.name, got, ok, c.match, c.ok)
		}
	}
}
