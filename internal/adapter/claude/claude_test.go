package claude

import (
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/protocol"
)

func norm(t *testing.T, line string) (adapter.Step, bool) {
	t.Helper()
	step, ok, err := Normalize([]byte(line))
	if err != nil {
		t.Fatalf("Normalize(%s): %v", line, err)
	}
	return step, ok
}

func TestNormalizeUserPrompt(t *testing.T) {
	step, ok := norm(t, `{"type":"user","timestamp":"2026-01-05T09:00:00Z","message":{"role":"user","content":"Run the tests."}}`)
	if !ok || step.Kind != adapter.KindMessage || step.Role != "user" || step.Text != "Run the tests." {
		t.Fatalf("step = %+v ok=%v", step, ok)
	}
	if step.TS.IsZero() {
		t.Fatal("timestamp 未解析")
	}
	step, ok = norm(t, `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Fix it"},{"type":"text","text":"now"}]}}`)
	if !ok || step.Text != "Fix it\nnow" {
		t.Fatalf("array prompt = %+v ok=%v", step, ok)
	}
}

func TestNormalizeAssistantTextAndToolUse(t *testing.T) {
	step, ok := norm(t, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"Running tests."}]}}`)
	if !ok || step.Kind != adapter.KindMessage || step.Role != "assistant" || step.Text != "Running tests." {
		t.Fatalf("text step = %+v ok=%v", step, ok)
	}
	step, ok = norm(t, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...","description":"run"}}]}}`)
	if !ok || step.Kind != adapter.KindToolCall || step.Tool != "Bash" || step.Text != `{"command":"go test ./...","description":"run"}` {
		t.Fatalf("tool step = %+v ok=%v", step, ok)
	}
	// 文字與 tool_use 同列：以工具呼叫為準。
	step, ok = norm(t, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Editing"},{"type":"tool_use","name":"Edit","input":{"file_path":"a.go"}}]}}`)
	if !ok || step.Kind != adapter.KindToolCall || step.Tool != "Edit" {
		t.Fatalf("mixed step = %+v", step)
	}
	// 多個 tool_use 合併成一步。
	step, ok = norm(t, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Read","input":{"file_path":"a.go"}},{"type":"tool_use","name":"Grep","input":{"pattern":"x"}}]}}`)
	if !ok || step.Tool != "Read,Grep" || !strings.HasPrefix(step.Text, `[{"name":"Read"`) {
		t.Fatalf("multi step = %+v", step)
	}
}

func TestNormalizeToolResult(t *testing.T) {
	step, ok := norm(t, `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok   example.com/auth  0.03s"}]}}`)
	if !ok || step.Kind != adapter.KindToolResult || step.Text != "ok   example.com/auth  0.03s" {
		t.Fatalf("result = %+v ok=%v", step, ok)
	}
	step, ok = norm(t, `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":[{"type":"text","text":"Exit code 1\npanic: nil map"}]}]}}`)
	if !ok || step.Kind != adapter.KindToolResult || step.Text != ErrorPrefix+"Exit code 1\npanic: nil map" {
		t.Fatalf("error result = %+v ok=%v", step, ok)
	}
	step, ok = norm(t, `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":""}]}}`)
	if !ok || step.Text != ErrorPrefix+"(no output)" {
		t.Fatalf("empty error = %+v ok=%v", step, ok)
	}
	if _, ok := norm(t, `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":""}]}}`); ok {
		t.Fatal("空輸出不應產生步驟")
	}
}

func TestNormalizeDropsNoise(t *testing.T) {
	for name, line := range map[string]string{
		"summary":     `{"type":"summary","summary":"x","leafUuid":"u"}`,
		"system":      `{"type":"system","content":"x"}`,
		"snapshot":    `{"type":"file-history-snapshot","snapshot":{}}`,
		"meta":        `{"type":"user","isMeta":true,"message":{"role":"user","content":"Caveat: ..."}}`,
		"sidechain":   `{"type":"assistant","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"sub"}]}}`,
		"thinking":    `{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"}]}}`,
		"empty":       `{"type":"assistant","message":{"role":"assistant","content":""}}`,
		"unknown":     `{"type":"queue-operation"}`,
		"non-array":   `{"type":"user","message":{"role":"user","content":{"x":1}}}`,
		"no-contents": `{"type":"user","message":{"role":"user"}}`,
	} {
		if step, ok := norm(t, line); ok {
			t.Errorf("%s 應被丟棄：%+v", name, step)
		}
	}
	if _, _, err := Normalize([]byte(`{bad`)); err == nil {
		t.Fatal("壞 JSON 應回傳錯誤，由呼叫端略過")
	}
}

func TestNormalizeAllKeepsSidechain(t *testing.T) {
	line := `{"type":"assistant","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"sub"}]}}`
	step, ok, err := NormalizeAll([]byte(line))
	if err != nil || !ok || step.Text != "sub" {
		t.Fatalf("step = %+v ok=%v err=%v", step, ok, err)
	}
}

func TestHookEventFlagAndSource(t *testing.T) {
	for name, want := range map[string]string{
		"SessionStart": "session_start", "UserPromptSubmit": "prompt_submit", "PostToolUse": "tool_step",
		"Stop": "stop", "SubagentStop": "stop", "SessionEnd": "session_end",
	} {
		got, ok := HookInput{HookEventName: name}.EventFlag()
		if !ok || got != want {
			t.Errorf("%s -> %q ok=%v，預期 %q", name, got, ok, want)
		}
	}
	if _, ok := (HookInput{HookEventName: "PreToolUse"}).EventFlag(); ok {
		t.Error("未知 hook 事件不應有對應")
	}
	if got := (HookInput{HookEventName: "SubagentStop"}).SessionSource(); got != protocol.SourceBackground {
		t.Errorf("SubagentStop source = %v", got)
	}
	if got := (HookInput{HookEventName: "Stop"}).SessionSource(); got != protocol.SourceUnknown {
		t.Errorf("Stop source = %v，應納入", got)
	}
}

func TestHookEvent(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	h := ParseHook([]byte(`{"session_id":"s1","transcript_path":"/t/s1.jsonl","cwd":"/repo","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"ls"},"tool_response":{"stdout":"x"},"extra":1}`))
	ev := h.Event("claude", protocol.EventToolStep, now)
	if err := ev.Validate(); err != nil {
		t.Fatal(err)
	}
	if ev.Tool != "Bash" || ev.Summary != `{"command":"ls"}` || ev.CWD != "/repo" || ev.TranscriptPath != "/t/s1.jsonl" {
		t.Fatalf("ev = %+v", ev)
	}
	p := ParseHook([]byte(`{"transcript_path":"/t/abc.jsonl","prompt":"hi"}`)).Event("claude", protocol.EventPromptSubmit, now)
	if p.SessionID != "abc" || p.Prompt != "hi" {
		t.Fatalf("prompt ev = %+v", p)
	}
	if got := ParseHook([]byte(`not json`)); got.SessionID != "" {
		t.Fatal("壞 payload 應回傳零值")
	}
	long := ParseHook([]byte(`{"session_id":"s","tool_name":"Bash","tool_input":{"c":"`+strings.Repeat("字", 400)+`"}}`)).Event("claude", protocol.EventToolStep, now)
	if len(long.Summary) > 500 || !strings.HasSuffix(long.Summary, "字") {
		t.Fatalf("Summary 需在 UTF-8 邊界截斷：%d bytes", len(long.Summary))
	}
}
