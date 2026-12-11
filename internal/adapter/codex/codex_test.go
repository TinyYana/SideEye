package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/protocol"
)

func TestNormalizeSessionMetaSource(t *testing.T) {
	cases := []struct {
		name   string
		line   string
		source protocol.SourceClass
		warn   bool
	}{
		{"cli", `{"type":"session_meta","payload":{"source":"cli","cwd":"/r"}}`, protocol.SourceForeground, false},
		{"vscode", `{"type":"session_meta","payload":{"source":"vscode"}}`, protocol.SourceForeground, false},
		{"custom object", `{"type":"session_meta","payload":{"source":{"custom":"atlas"}}}`, protocol.SourceForeground, false},
		{"subagent", `{"type":"session_meta","payload":{"source":{"subagent":{"other":"guardian"}}}}`, protocol.SourceBackground, false},
		{"internal", `{"type":"session_meta","payload":{"source":{"internal":{}}}}`, protocol.SourceBackground, false},
		{"unknown string", `{"type":"session_meta","payload":{"source":"exec"}}`, protocol.SourceUnknown, true},
		{"unknown object", `{"type":"session_meta","payload":{"source":{"other":1}}}`, protocol.SourceUnknown, true},
		{"missing source warns", `{"type":"session_meta","payload":{"cwd":"/r"}}`, protocol.SourceUnknown, true},
		{"extra upstream fields", `{"type":"session_meta","timestamp":"2026-12-07T10:00:00Z","payload":{"source":"cli","base_instructions":"x","git":{}}}`, protocol.SourceForeground, false},
	}
	for _, c := range cases {
		step, ok, err := Normalize([]byte(c.line))
		if err != nil || !ok {
			t.Errorf("%s: ok=%v err=%v", c.name, ok, err)
			continue
		}
		if step.Kind != adapter.KindSessionMeta || step.Source != c.source {
			t.Errorf("%s: kind=%v source=%v", c.name, step.Kind, step.Source)
		}
		if (step.Warning != "") != c.warn {
			t.Errorf("%s: warning=%q, want warn=%v", c.name, step.Warning, c.warn)
		}
	}
}

func TestNormalizeResponseItems(t *testing.T) {
	lines := []struct {
		name string
		line string
		kind adapter.Kind
		role string
		text string
	}{
		{"message", `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"},{"type":"text","text":"world"}]}}`, adapter.KindMessage, "user", "hello\nworld"},
		{"tool call", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"shell","input":"ls -la"}}`, adapter.KindToolCall, "", "ls -la"},
		{"tool output", `{"type":"response_item","payload":{"type":"custom_tool_call_output","output":{"ok":true}}}`, adapter.KindToolResult, "", `{"ok":true}`},
	}
	for _, c := range lines {
		step, ok, err := Normalize([]byte(c.line))
		if err != nil || !ok {
			t.Errorf("%s: ok=%v err=%v", c.name, ok, err)
			continue
		}
		if step.Kind != c.kind || step.Role != c.role || step.Text != c.text {
			t.Errorf("%s: %+v", c.name, step)
		}
	}
	for name, line := range map[string]string{
		"reasoning":     `{"type":"response_item","payload":{"type":"reasoning","encrypted_content":"x"}}`,
		"token count":   `{"type":"event_msg","payload":{"type":"token_count","info":{}}}`,
		"turn context":  `{"type":"turn_context","payload":{}}`,
		"unknown top":   `{"type":"future_kind","payload":{}}`,
		"empty message": `{"type":"response_item","payload":{"type":"message","role":"user","content":[]}}`,
		// 實測：Codex 0.177 把權限、記憶與指令狀態當 developer 訊息、把 AGENTS.md 當 user 訊息塞進 transcript，
		// 33 步的 session 有 4 成是這類文字，撐大審查提示讓本機 CLI 逾時。
		"developer message":     `{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"## Memory ..."}]}}`,
		"system message":        `{"type":"response_item","payload":{"type":"message","role":"system","content":[{"type":"input_text","text":"rules"}]}}`,
		"injected AGENTS + env": `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n# 規則\n- 先測試\n</INSTRUCTIONS>"},{"type":"input_text","text":"<environment_context>\n<cwd>/repo</cwd>\n</environment_context>"}]}}`,
	} {
		if step, ok, err := Normalize([]byte(line)); err != nil || ok {
			t.Errorf("%s: step=%+v ok=%v err=%v, want skipped", name, step, ok, err)
		}
	}
}

func TestNormalizeEventMsg(t *testing.T) {
	step, ok, err := Normalize([]byte(`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"done"}}`))
	if err != nil || !ok || step.Kind != adapter.KindTaskComplete || step.Text != "done" {
		t.Fatalf("step=%+v ok=%v err=%v", step, ok, err)
	}
}

func TestNormalizeRejectsInvalidJSON(t *testing.T) {
	if _, _, err := Normalize([]byte(`{`)); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestHookEvent(t *testing.T) {
	now := time.Unix(10, 0).UTC()
	h := ParseHook([]byte(`{"session_id":"s1","cwd":"/repo","transcript_path":"/x/rollout-abc.jsonl","prompt":"hi","tool_name":"shell","tool_input":{"cmd":"ls"},"future_field":1}`))
	ev := h.Event("codex", protocol.EventPromptSubmit, now)
	if ev.SessionID != "s1" || ev.CWD != "/repo" || ev.Prompt != "hi" || ev.Type != protocol.EventPromptSubmit {
		t.Fatalf("event = %+v", ev)
	}
	if err := ev.Validate(); err != nil {
		t.Fatal(err)
	}
	tool := h.Event("codex", protocol.EventToolStep, now)
	if tool.Tool != "shell" || tool.Summary != `{"cmd":"ls"}` {
		t.Fatalf("tool event = %+v", tool)
	}
	fallback := ParseHook([]byte(`{"transcript_path":"/x/rollout-abc.jsonl"}`)).Event("codex", protocol.EventTurnStop, now)
	if fallback.SessionID != "rollout-abc" {
		t.Fatalf("fallback session = %q", fallback.SessionID)
	}
	if err := ParseHook([]byte(`not json`)).Event("codex", protocol.EventTurnStop, now).Validate(); err == nil {
		t.Fatal("garbage hook produced a valid event")
	}
}

func TestHookSessionSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")
	if err := os.WriteFile(path, []byte(
		`{"type":"session_meta","payload":{"source":{"subagent":{"other":"guardian"}}}}`+"\n"+
			`{"type":"response_item","payload":{"type":"message","role":"user","content":[]}}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (HookInput{TranscriptPath: path}).SessionSource(); got != protocol.SourceBackground {
		t.Fatalf("transcript source = %v", got)
	}
	if got := (HookInput{Source: json.RawMessage(`"vscode"`), TranscriptPath: path}).SessionSource(); got != protocol.SourceForeground {
		t.Fatalf("explicit source = %v", got)
	}
	if got := (HookInput{TranscriptPath: filepath.Join(dir, "missing")}).SessionSource(); got != protocol.SourceUnknown {
		t.Fatalf("missing transcript source = %v", got)
	}
}

func TestNormalizeFunctionCall(t *testing.T) {
	call := `{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"cmd\":\"ls\"}"}}`
	step, ok, err := Normalize([]byte(call))
	if err != nil || !ok || step.Kind != adapter.KindToolCall || step.Tool != "shell" || step.Text == "" {
		t.Fatalf("call step=%+v ok=%v err=%v", step, ok, err)
	}
	out := `{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"done"}}`
	step, ok, err = Normalize([]byte(out))
	if err != nil || !ok || step.Kind != adapter.KindToolResult || step.Text != "done" {
		t.Fatalf("output step=%+v ok=%v err=%v", step, ok, err)
	}
}

func TestSessionStartLaunchReasonFallsBackToTranscript(t *testing.T) {
	dir := t.TempDir()
	background := filepath.Join(dir, "background.jsonl")
	if err := os.WriteFile(background, []byte(`{"type":"session_meta","payload":{"source":{"subagent":{"other":"guardian"}}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	foreground := filepath.Join(dir, "foreground.jsonl")
	if err := os.WriteFile(foreground, []byte(`{"type":"session_meta","payload":{"source":"cli"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, launch := range []string{"startup", "resume", "clear"} {
		hook := HookInput{Source: json.RawMessage(`"` + launch + `"`), TranscriptPath: background}
		if got := hook.SessionSource(); got != protocol.SourceBackground {
			t.Errorf("%s + background transcript = %v", launch, got)
		}
		hook.TranscriptPath = foreground
		if got := hook.SessionSource(); got != protocol.SourceForeground {
			t.Errorf("%s + foreground transcript = %v", launch, got)
		}
	}
}

func TestSessionSourceBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	line := `{"type":"session_meta","payload":{"source":"cli"}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := sessionSourceFromTranscript(path, time.Now().Add(time.Second), int64(len(line)/2)); ok {
		t.Fatal("byte budget ignored")
	}
	if _, ok := sessionSourceFromTranscript(path, time.Now().Add(-time.Second), 1<<20); ok {
		t.Fatal("deadline ignored")
	}
	if class, ok := sessionSourceFromTranscript(path, time.Time{}, int64(len(line))); !ok || class != protocol.SourceForeground {
		t.Fatalf("unbounded exact budget: class=%v ok=%v", class, ok)
	}
	if _, ok := sessionSourceFromTranscript(t.TempDir(), time.Time{}, 1<<20); ok {
		t.Fatal("non-regular transcript accepted")
	}
}

func TestSessionSourceExpiredAfterDecodeNotUsed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session_meta","payload":{"source":"cli"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Unix(100, 0)
	calls := 0
	now := func() time.Time {
		calls++
		if calls < 4 {
			return start
		}
		return start.Add(time.Second) // 解碼完成後已超過期限
	}
	class, ok := sessionSourceFromTranscriptAt(path, start.Add(100*time.Millisecond), 1<<20, now)
	if ok {
		t.Fatalf("expired lookup accepted: class=%v", class)
	}
}

// 真正的使用者請求與助理回覆不受影響；只有開頭相同的注入內容才被略過。
func TestNormalizeKeepsRealUserAndAssistantMessages(t *testing.T) {
	for role, text := range map[string]string{
		"user":      "幫我在 /tmp/x 建一個專案，順便解釋 AGENTS.md 是什麼",
		"assistant": "# AGENTS.md instructions for 這是助理自己寫的標題",
	} {
		line := `{"type":"response_item","payload":{"type":"message","role":"` + role + `","content":[{"type":"input_text","text":"` + text + `"}]}}`
		if step, ok, err := Normalize([]byte(line)); err != nil || !ok || step.Text != text {
			t.Errorf("%s 訊息應保留：%+v ok=%v err=%v", role, step, ok, err)
		}
	}
}

func userMessageLine(t *testing.T, parts ...string) []byte {
	t.Helper()
	var content []map[string]string
	for _, p := range parts {
		content = append(content, map[string]string{"type": "input_text", "text": p})
	}
	line, err := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": content}})
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// 使用者自己提到或貼上注入字樣的真實請求不能被當成 Codex 注入內容丟掉。
func TestNormalizeKeepsLegitUserMessagesThatQuoteInjectionMarkers(t *testing.T) {
	envelope := "# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n規則\n</INSTRUCTIONS>"
	cases := map[string]string{
		"完整手貼指令（單一區塊）":     envelope,
		"完整手貼環境信封":         "<environment_context>\n<cwd>/repo</cwd>\n</environment_context>",
		"AGENTS 結尾外附帶真實提問": envelope + "\n\n上面這段為什麼沒有生效？",
		"問題後面貼信封":          "幫我看這段：\n" + envelope,
		"前綴開頭的提問":          "# AGENTS.md instructions for 這個專案是什麼意思？為什麼 hook 會被信任？",
		"環境標籤開頭的提問":        "<environment_context> 這個標籤是誰加的？請解釋",
		"兩個信封連在一起（單一區塊）":   envelope + "\n" + envelope,
	}
	for name, text := range cases {
		step, ok, err := Normalize(userMessageLine(t, text))
		if err != nil || !ok || step.Text != text || step.Role != "user" {
			t.Errorf("%s：應完整保留，得到 %+v ok=%v err=%v", name, step, ok, err)
		}
	}
	// 多區塊：整個區塊是信封的拿掉，附帶的真實文字保留，而且不會被信封拖長。
	step, ok, err := Normalize(userMessageLine(t, envelope, "我的問題：為什麼測試沒跑？"))
	if err != nil || !ok || step.Text != "我的問題：為什麼測試沒跑？" {
		t.Errorf("多區塊訊息應只留真實提問：%+v ok=%v err=%v", step, ok, err)
	}
	// 多區塊但沒有任何區塊是完整信封（例如貼了不完整的片段）：完整保留。
	if step, ok, err := Normalize(userMessageLine(t, "# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n被截斷", "另一段")); err != nil || !ok || !strings.Contains(step.Text, "被截斷") || !strings.Contains(step.Text, "另一段") {
		t.Errorf("不完整的片段應保留：%+v ok=%v err=%v", step, ok, err)
	}
}

// 真正的 Codex 注入（實測 0.177：AGENTS 與環境各一個完整信封區塊）仍然不進稽核日誌。
func TestNormalizeStillDropsRealInjectedEnvelopes(t *testing.T) {
	agents := "# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n" + strings.Repeat("規則\n", 500) + "</INSTRUCTIONS>"
	env := "<environment_context>\n  <cwd>/repo</cwd>\n  <shell>zsh</shell>\n</environment_context>"
	for name, parts := range map[string][]string{
		"AGENTS 加環境": {agents, env},
		"使用者指引加環境":   {"<user_instructions>\n請用繁體中文\n</user_instructions>", env},
	} {
		if step, ok, err := Normalize(userMessageLine(t, parts...)); err != nil || ok {
			t.Errorf("%s 信封應略過：%+v ok=%v err=%v", name, step, ok, err)
		}
	}
}

func messageLineWithParts(t *testing.T, parts ...map[string]string) []byte {
	t.Helper()
	line, err := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": parts}})
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// 與附圖同傳的手貼指令是使用者自己的訊息：不能因為其中一個區塊長得像信封就刪掉。
func TestNormalizeKeepsPastedEnvelopeSentWithImage(t *testing.T) {
	envelope := "# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n規則\n</INSTRUCTIONS>"
	step, ok, err := Normalize(messageLineWithParts(t,
		map[string]string{"type": "input_text", "text": envelope},
		map[string]string{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
	))
	if err != nil || !ok || !strings.Contains(step.Text, "規則") {
		t.Fatalf("與 input_image 同傳的指令應保留：%+v ok=%v err=%v", step, ok, err)
	}
	// 環境信封配附圖也一樣。
	step, ok, _ = Normalize(messageLineWithParts(t,
		map[string]string{"type": "input_text", "text": "<environment_context>\n<cwd>/repo</cwd>\n</environment_context>"},
		map[string]string{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
		map[string]string{"type": "input_text", "text": "這張圖是什麼"},
	))
	if !ok || !strings.Contains(step.Text, "cwd") || !strings.Contains(step.Text, "這張圖是什麼") {
		t.Fatalf("含非 input_text 區塊的訊息一個區塊都不能刪：%+v ok=%v", step, ok)
	}
}

// 結尾標籤重複、或夾帶在標籤之間的真實提問：不是單一純信封，整個區塊保留。
func TestNormalizeKeepsBlocksWithRepeatedClosingTagOrEmbeddedQuestion(t *testing.T) {
	env := "<environment_context>\n<cwd>/repo</cwd>\n</environment_context>"
	cases := map[string]string{
		"AGENTS 結尾標籤前夾帶提問": "# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n規則\n</INSTRUCTIONS>\n請問為什麼 hook 沒跑？\n</INSTRUCTIONS>",
		"AGENTS 內含第二個開頭標籤": "# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>\n規則 <INSTRUCTIONS> 再來\n</INSTRUCTIONS>",
		"環境標籤中間夾提問":        "<environment_context>\n<cwd>/repo</cwd>\n</environment_context>\n真實提問\n</environment_context>",
	}
	for name, block := range cases {
		step, ok, err := Normalize(userMessageLine(t, block, env))
		if err != nil || !ok || !strings.Contains(step.Text, block[:20]) {
			t.Errorf("%s：區塊應保留：%+v ok=%v err=%v", name, step, ok, err)
		}
	}
}
