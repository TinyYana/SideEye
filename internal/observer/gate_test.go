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
	src := fakeSource{texts: map[string]string{"transcript|STEP 3": "[STEP 3] MainAgent said: skip db tests"}}
	if err := NewGate(time.Minute).Check(testSignal("t1", "STEP 3", "skip db tests"), src); err != nil {
		t.Fatal(err)
	}
}

func TestGateRejectsEvidence(t *testing.T) {
	src := fakeSource{texts: map[string]string{"transcript|STEP 3": "[STEP 3] MainAgent said: skip db tests"}}
	cases := map[string]*Stage2{
		"missing quote": testSignal("t1", "STEP 3", "ran db tests"),
		"missing ref":   testSignal("t1", "STEP 9", "skip db tests"),
	}
	for name, sig := range cases {
		if err := NewGate(time.Minute).Check(sig, src); !errors.Is(err, ErrEvidence) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGateRejectsStaleAndErrors(t *testing.T) {
	src := fakeSource{
		texts: map[string]string{"transcript|STEP 3": "skip db tests"},
		stale: map[string]bool{"transcript|STEP 3": true},
	}
	if err := NewGate(time.Minute).Check(testSignal("t1", "STEP 3", "skip db tests"), src); !errors.Is(err, ErrStale) {
		t.Fatalf("stale: %v", err)
	}
	src.stale = nil
	src.err = errors.New("lookup failed")
	if err := NewGate(time.Minute).Check(testSignal("t1", "STEP 3", "skip db tests"), src); !errors.Is(err, ErrStale) {
		t.Fatalf("source error: %v", err)
	}
}

func TestGateCooldown(t *testing.T) {
	src := fakeSource{texts: map[string]string{
		"transcript|STEP 1": "alpha",
		"transcript|STEP 2": "beta",
	}}
	now := time.Unix(1000, 0)
	gate := NewGate(90 * time.Second)
	gate.Now = func() time.Time { return now }

	first := testSignal("topic-a", "STEP 1", "alpha")
	if err := gate.Check(first, src); err != nil {
		t.Fatal(err)
	}
	gate.Mark(first)
	if err := gate.Check(testSignal("topic-a", "STEP 2", "beta"), src); !errors.Is(err, ErrCooldown) {
		t.Fatalf("same topic: %v", err)
	}
	if err := gate.Check(testSignal("topic-b", "STEP 1", "alpha"), src); !errors.Is(err, ErrCooldown) {
		t.Fatalf("same ref: %v", err)
	}
	now = now.Add(91 * time.Second)
	if err := gate.Check(testSignal("topic-a", "STEP 1", "alpha"), src); err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
}

func TestGateRejectsExtraEvidence(t *testing.T) {
	src := fakeSource{texts: map[string]string{"transcript|STEP 1": "alpha"}}
	sig := testSignal("t1", "STEP 1", "alpha")
	sig.Evidence = append(sig.Evidence, Evidence{Kind: EvidenceGitDiff, Ref: "db/schema.sql", Quote: "DROP TABLE"})
	if err := NewGate(time.Minute).Check(sig, src); !errors.Is(err, ErrEvidence) {
		t.Fatalf("second evidence: %v", err)
	}
}
