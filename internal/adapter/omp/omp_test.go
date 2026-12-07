package omp

import (
	"testing"

	"github.com/TinyYana/SideEye/internal/adapter"
)

func TestNormalizeMessage(t *testing.T) {
	line := `{"type":"message","timestamp":"2026-12-07T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"hello"}]},"extra":1}`
	step, ok, err := Normalize([]byte(line))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if step.Kind != adapter.KindMessage || step.Role != "user" || step.Text != "hello" {
		t.Fatalf("step = %+v", step)
	}
}

func TestCustomNoiseFiltered(t *testing.T) {
	for name, line := range map[string]string{
		"tool execution": `{"type":"custom","customType":"tool_execution_start","data":{}}`,
		"approval":       `{"type":"custom","customType":"tool_approval_requested","data":{}}`,
		"mode change":    `{"type":"mode_change","data":{}}`,
		"title":          `{"type":"title","title":"x"}`,
		"model change":   `{"type":"model_change","model":"x"}`,
		"custom message": `{"type":"custom_message","customType":"note"}`,
	} {
		if step, ok, err := Normalize([]byte(line)); err != nil || ok {
			t.Errorf("%s: step=%+v ok=%v err=%v, want skipped", name, step, ok, err)
		}
	}
}

func TestCustomBoundariesKept(t *testing.T) {
	cases := map[string]adapter.Kind{
		"session_exit":   adapter.KindSessionExit,
		"goal-completed": adapter.KindGoalCompleted,
	}
	for customType, kind := range cases {
		line := `{"type":"custom","customType":"` + customType + `","data":{}}`
		step, ok, err := Normalize([]byte(line))
		if err != nil || !ok || step.Kind != kind {
			t.Errorf("%s: step=%+v ok=%v err=%v", customType, step, ok, err)
		}
	}
}

func TestSessionHeaderAndInvalidJSON(t *testing.T) {
	step, ok, err := Normalize([]byte(`{"type":"session","id":"s1","cwd":"/repo","version":3}`))
	if err != nil || !ok || step.Kind != adapter.KindSessionStart || step.Text != "/repo" {
		t.Fatalf("step=%+v ok=%v err=%v", step, ok, err)
	}
	if _, _, err := Normalize([]byte(`{`)); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}
