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

func TestNormalizeToolCall(t *testing.T) {
	line := `{"type":"message","timestamp":"2026-12-07T10:00:01Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"apply_patch","arguments":{"path":"internal/orders/store.go","old_string":"retries := 1","new_string":"retries := 2"},"partialArgs":{},"streamIndex":0}]}}`
	step, ok, err := Normalize([]byte(line))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if step.Kind != adapter.KindToolCall || step.Tool != "apply_patch" {
		t.Fatalf("step = %+v", step)
	}
	want := `{"new_string":"retries := 2","old_string":"retries := 1","path":"internal/orders/store.go"}`
	if step.Text != want {
		t.Fatalf("text = %q, want %q", step.Text, want)
	}
}

func TestNormalizeParallelToolCalls(t *testing.T) {
	line := `{"type":"message","timestamp":"2026-12-07T10:00:02Z","message":{"role":"assistant","content":[{"type":"toolCall","name":"shell","arguments":{"command":"go test ./internal/orders"}},{"type":"toolCall","name":"apply_patch","arguments":{"path":"internal/orders/store.go"}}]}}`
	step, ok, err := Normalize([]byte(line))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if step.Kind != adapter.KindToolCall || step.Tool != "shell,apply_patch" {
		t.Fatalf("step = %+v", step)
	}
	want := `[{"name":"shell","arguments":{"command":"go test ./internal/orders"}},{"name":"apply_patch","arguments":{"path":"internal/orders/store.go"}}]`
	if step.Text != want {
		t.Fatalf("text = %q, want %q", step.Text, want)
	}
}

func TestNormalizeToolResults(t *testing.T) {
	for name, role := range map[string]string{"current": "toolResult", "legacy": "tool"} {
		line := `{"type":"message","timestamp":"2026-12-07T10:00:03Z","message":{"role":"` + role + `","toolName":"shell","isError":false,"content":[{"type":"text","text":"ok   example.com/orders  0.02s"}]}}`
		step, ok, err := Normalize([]byte(line))
		if err != nil || !ok {
			t.Fatalf("%s: ok=%v err=%v", name, ok, err)
		}
		if step.Kind != adapter.KindToolResult || step.Text != "ok   example.com/orders  0.02s" {
			t.Errorf("%s: step = %+v", name, step)
		}
	}
}

func TestNormalizeAssistantTextAlongsideToolCall(t *testing.T) {
	line := `{"type":"message","timestamp":"2026-12-07T10:00:04Z","message":{"role":"assistant","content":[{"type":"text","text":"Running the focused test."},{"type":"toolCall","name":"shell","arguments":{"command":"go test ./internal/orders"}}]}}`
	step, ok, err := Normalize([]byte(line))
	if err != nil || !ok || step.Kind != adapter.KindToolCall {
		t.Fatalf("step=%+v ok=%v err=%v", step, ok, err)
	}
	if step.Text != `{"command":"go test ./internal/orders"}` {
		t.Fatalf("text = %q", step.Text)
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
