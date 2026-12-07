package observer

import (
	"context"
	"errors"
	"testing"

	"github.com/TinyYana/SideEye/internal/provider"
)

type fakeLLM struct {
	text string
	err  error
	req  provider.Request
}

func (f *fakeLLM) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	f.req = req
	if f.err != nil {
		return provider.Response{}, f.err
	}
	return provider.Response{Text: f.text}, nil
}

func TestParseCritic(t *testing.T) {
	good := `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`
	v, err := ParseCritic([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if v.Decide() != CriticPass {
		t.Fatalf("decision = %v", v.Decide())
	}
	for name, body := range map[string]string{
		"missing field": `{"evidence_supports":true,"user_unaware":true}`,
		"wrong type":    `{"evidence_supports":"yes","user_unaware":true,"insight_valuable":true}`,
		"extra field":   `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true,"oops":1}`,
		"trailing":      good + `{}`,
		"fenced":        "```json\n" + good + "\n```",
	} {
		if _, err := ParseCritic([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCriticDecide(t *testing.T) {
	cases := []struct {
		evidence, unaware, valuable bool
		want                        CriticDecision
	}{
		{true, true, true, CriticPass},
		{false, true, true, CriticDrop},
		{true, false, true, CriticDrop},
		{true, true, false, CriticDowngrade},
	}
	for _, c := range cases {
		v := &CriticVerdict{
			EvidenceSupports: new(c.evidence),
			UserUnaware:      new(c.unaware),
			InsightValuable:  new(c.valuable),
		}
		if got := v.Decide(); got != c.want {
			t.Errorf("%+v: decision = %v, want %v", c, got, c.want)
		}
	}
	if (*CriticVerdict)(nil).Decide() != CriticDrop {
		t.Error("nil verdict must drop")
	}
}

func TestCriticReview(t *testing.T) {
	llm := &fakeLLM{text: `{"evidence_supports":true,"user_unaware":true,"insight_valuable":false}`}
	c := &Critic{LLM: llm}
	v, err := c.Review(context.Background(), lockedSteps(1), testSignal("t", "STEP 1", "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Decide() != CriticDowngrade {
		t.Fatalf("decision = %v", v.Decide())
	}
	if llm.req.Effort != provider.EffortHigh || !llm.req.JSON {
		t.Fatalf("request = %+v", llm.req)
	}

	if _, err := (&Critic{LLM: &fakeLLM{err: errors.New("down")}}).Review(context.Background(), nil, testSignal("t", "STEP 1", "alpha")); err == nil {
		t.Fatal("provider error swallowed")
	}
	if _, err := (&Critic{LLM: &fakeLLM{text: "not json"}}).Review(context.Background(), nil, testSignal("t", "STEP 1", "alpha")); err == nil {
		t.Fatal("malformed critic output accepted")
	}
	if _, err := (&Critic{}).Review(context.Background(), nil, testSignal("t", "STEP 1", "alpha")); err == nil {
		t.Fatal("missing model accepted")
	}
}
