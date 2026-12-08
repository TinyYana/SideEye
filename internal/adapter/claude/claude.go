// Package claude 正規化 Claude Code 的 JSONL transcript 與 hook payload。
// 上游欄位會隨版本增減，這裡一律用 encoding/json 寬鬆解碼，不做未知欄位拒絕。
//
// transcript 一列只產生一個步驟，維持 audit.Store 以列指紋去重的契約：
// 同一列同時有文字與 tool_use 時以工具呼叫為準；thinking 與圖片不進稽核日誌。
// isSidechain 列（子代理）預設逐列丟棄而不是把整個 session 標成背景，
// 因為主 transcript 可能穿插子代理列，不能因此讓前景對話失明。
package claude

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/protocol"
)

// ErrorPrefix 標在 is_error 的 tool_result 前面，讓稽核日誌分得出失敗輸出。
const ErrorPrefix = "[tool_error] "

type envelope struct {
	Type        string          `json:"type"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	Timestamp   string          `json:"timestamp"`
	Message     json.RawMessage `json:"message"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

// Normalize 把一列 Claude Code JSONL 轉成稽核步驟，丟棄 isSidechain 列。
// ok=false 代表 summary、system、isMeta 等雜訊或子代理列。
func Normalize(line []byte) (adapter.Step, bool, error) { return normalize(line, false) }

// NormalizeAll 與 Normalize 相同，但保留 isSidechain 列。
// 用在使用者以 SIDEEYE_IGNORE=0 顯式納入背景工作時，語意與 protocol.BackgroundFilter 一致。
func NormalizeAll(line []byte) (adapter.Step, bool, error) { return normalize(line, true) }

func normalize(line []byte, includeSidechain bool) (adapter.Step, bool, error) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil {
		return adapter.Step{}, false, err
	}
	if env.Type != "user" && env.Type != "assistant" {
		return adapter.Step{}, false, nil // summary、system、file-history-snapshot 等
	}
	if env.IsMeta || (env.IsSidechain && !includeSidechain) {
		return adapter.Step{}, false, nil
	}
	var m message
	if err := json.Unmarshal(env.Message, &m); err != nil {
		return adapter.Step{}, false, err
	}
	role := m.Role
	if role == "" {
		role = env.Type
	}
	ts := adapter.ParseTS(env.Timestamp)

	trimmed := bytes.TrimSpace(m.Content)
	if len(trimmed) == 0 {
		return adapter.Step{}, false, nil
	}
	if trimmed[0] == '"' {
		text := adapter.TextOf(trimmed)
		if text == "" {
			return adapter.Step{}, false, nil
		}
		return adapter.Step{Kind: adapter.KindMessage, Role: role, Text: text, TS: ts}, true, nil
	}
	var blocks []block
	if trimmed[0] != '[' || json.Unmarshal(trimmed, &blocks) != nil {
		return adapter.Step{}, false, nil
	}
	if text, ok := toolResults(blocks); ok {
		return adapter.Step{Kind: adapter.KindToolResult, Text: text, TS: ts}, true, nil
	}
	if tool, text, ok := toolUses(blocks); ok {
		return adapter.Step{Kind: adapter.KindToolCall, Tool: tool, Text: text, TS: ts}, true, nil
	}
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			texts = append(texts, b.Text)
		}
	}
	if len(texts) == 0 {
		return adapter.Step{}, false, nil
	}
	return adapter.Step{Kind: adapter.KindMessage, Role: role, Text: strings.Join(texts, "\n"), TS: ts}, true, nil
}

func toolResults(blocks []block) (string, bool) {
	var parts []string
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		text := adapter.TextOf(b.Content)
		if text == "" && b.IsError {
			text = "(no output)"
		}
		if text == "" {
			continue
		}
		if b.IsError {
			text = ErrorPrefix + text
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n"), len(parts) > 0
}

type invocation struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// toolUses 單一呼叫直接保留 input 的緊湊 JSON，多個呼叫才包成 [{name,input}]；
// 兩者都能被 Layer 2 的欄位遞迴解析（file_path 等）。
func toolUses(blocks []block) (string, string, bool) {
	var calls []invocation
	var names []string
	for _, b := range blocks {
		if b.Type != "tool_use" {
			continue
		}
		calls = append(calls, invocation{Name: b.Name, Input: b.Input})
		if b.Name != "" {
			names = append(names, b.Name)
		}
	}
	switch len(calls) {
	case 0:
		return "", "", false
	case 1:
		return calls[0].Name, adapter.RawText(calls[0].Input), true
	}
	data, err := json.Marshal(calls)
	if err != nil {
		return "", "", false
	}
	return strings.Join(names, ","), string(data), true
}

// HookInput 是 Claude Code hook 從 stdin 送來的寬鬆 payload。
type HookInput struct {
	SessionID      string          `json:"session_id"`
	TranscriptPath string          `json:"transcript_path"`
	CWD            string          `json:"cwd"`
	HookEventName  string          `json:"hook_event_name"`
	Prompt         string          `json:"prompt"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	ToolResponse   json.RawMessage `json:"tool_response"`
}

// ParseHook 寬鬆解析 hook payload；未知欄位一律忽略，格式錯誤回傳零值而不是錯誤。
func ParseHook(raw []byte) HookInput {
	var h HookInput
	_ = json.Unmarshal(raw, &h)
	return h
}

// EventFlag 把 hook_event_name 對應到 `sideeye emit --event` 的旗標值。
// SubagentStop 與 Stop 同為 stop；未知事件回傳 ok=false。
func (h HookInput) EventFlag() (string, bool) {
	switch h.HookEventName {
	case "SessionStart":
		return "session_start", true
	case "UserPromptSubmit":
		return "prompt_submit", true
	case "PostToolUse":
		return "tool_step", true
	case "Stop", "SubagentStop":
		return "stop", true
	case "SessionEnd":
		return "session_end", true
	default:
		return "", false
	}
}

// SessionSource 只有 SubagentStop 確定是子代理收尾，視為背景；其餘一律納入（SourceUnknown）。
// 不開 transcript、不看 payload 內未經實測的標記，Claude Code 實機行為見 docs/SPEC.md。
func (h HookInput) SessionSource() protocol.SourceClass {
	if h.HookEventName == "SubagentStop" {
		return protocol.SourceBackground
	}
	return protocol.SourceUnknown
}

// Event 把 hook payload 正規化成 protocol.Event。session_id 缺失時退回 transcript 檔名。
func (h HookInput) Event(source, eventType string, now time.Time) protocol.Event {
	session := h.SessionID
	if session == "" && h.TranscriptPath != "" {
		base := filepath.Base(h.TranscriptPath)
		session = strings.TrimSuffix(base, filepath.Ext(base))
	}
	ev := protocol.Event{
		Source: source, SessionID: session, Type: eventType,
		CWD: h.CWD, TS: now, TranscriptPath: h.TranscriptPath,
	}
	switch eventType {
	case protocol.EventPromptSubmit:
		ev.Prompt = h.Prompt
	case protocol.EventToolStep:
		ev.Tool = h.ToolName
		ev.Summary = truncate(adapter.RawText(h.ToolInput), 500)
	}
	return ev
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
