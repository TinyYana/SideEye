// Package omp 正規化 OhMyPi（omp）的 JSONL transcript。
// type="custom" 的狀態列與 tool_execution_start 是高頻雜訊；工具呼叫與結果以
// message.content 的 toolCall 與 role="toolResult" 列為準，避免同一呼叫重複計步。
package omp

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
)

// KeepCustom 列出 type="custom" 中必須保留的邊界事件。
func KeepCustom(customType string) bool {
	switch customType {
	case "session_exit", "goal-completed":
		return true
	default:
		return false
	}
}

type envelope struct {
	Type       string          `json:"type"`
	CustomType string          `json:"customType"`
	Timestamp  string          `json:"timestamp"`
	Message    json.RawMessage `json:"message"`
	CWD        string          `json:"cwd"`
	ID         string          `json:"id"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type contentPart struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Normalize 把一列 OMP JSONL 轉成稽核步驟。ok=false 代表狀態雜訊。
// 一列只產生一個步驟，維持 audit.Store 以列指紋去重的契約；同一列若有多個
// toolCall，會合併成一個工具呼叫步驟，參數保持結構化 JSON 供 Layer 2 取路徑。
func Normalize(line []byte) (adapter.Step, bool, error) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil {
		return adapter.Step{}, false, err
	}
	ts := adapter.ParseTS(env.Timestamp)
	switch env.Type {
	case "message":
		return normalizeMessage(env.Message, ts)
	case "session":
		return adapter.Step{Kind: adapter.KindSessionStart, Text: env.CWD, TS: ts}, true, nil
	case "custom":
		return boundary(env.CustomType, ts)
	case "session_exit", "goal-completed":
		return boundary(env.Type, ts)
	default:
		// title、model_change、mode_change、change 等狀態列不推進步數。
		return adapter.Step{}, false, nil
	}
}

func normalizeMessage(raw json.RawMessage, ts time.Time) (adapter.Step, bool, error) {
	var m message
	if err := json.Unmarshal(raw, &m); err != nil {
		return adapter.Step{}, false, err
	}
	// 同一列同時有文字與 toolCall 時以工具呼叫為準；一列只鎖一個步驟，
	// 文字不另存，避免相同列指紋在 Store 被去重成兩步。
	switch m.Role {
	case "toolResult", "tool":
		// toolResult 是現行格式；tool 是舊版與既有合成案例使用的別名。
		text := adapter.TextOf(m.Content)
		if text == "" {
			return adapter.Step{}, false, nil
		}
		return adapter.Step{Kind: adapter.KindToolResult, Text: text, TS: ts}, true, nil
	}
	if tool, text, ok := toolCall(m.Content); ok {
		return adapter.Step{Kind: adapter.KindToolCall, Tool: tool, Text: text, TS: ts}, true, nil
	}
	text := adapter.TextOf(m.Content)
	if text == "" {
		return adapter.Step{}, false, nil
	}
	return adapter.Step{Kind: adapter.KindMessage, Role: m.Role, Text: text, TS: ts}, true, nil
}

type toolInvocation struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// toolCall 從 content 陣列取出工具呼叫。單一呼叫直接保留 arguments 的緊湊 JSON，
// 多個呼叫才包成 [{name, arguments}] 陣列；兩者都能被 Layer 2 的欄位遞迴解析。
func toolCall(content json.RawMessage) (string, string, bool) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return "", "", false
	}
	var parts []contentPart
	if json.Unmarshal(trimmed, &parts) != nil {
		return "", "", false
	}
	calls := make([]toolInvocation, 0, len(parts))
	names := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Type != "toolCall" {
			continue
		}
		calls = append(calls, toolInvocation{Name: part.Name, Arguments: part.Arguments})
		if part.Name != "" {
			names = append(names, part.Name)
		}
	}
	switch len(calls) {
	case 0:
		return "", "", false
	case 1:
		return calls[0].Name, adapter.RawText(calls[0].Arguments), true
	default:
		data, err := json.Marshal(calls)
		if err != nil {
			return "", "", false
		}
		return strings.Join(names, ","), string(data), true
	}
}

func boundary(name string, ts time.Time) (adapter.Step, bool, error) {
	if !KeepCustom(name) {
		return adapter.Step{}, false, nil
	}
	kind := adapter.KindSessionExit
	if name == "goal-completed" {
		kind = adapter.KindGoalCompleted
	}
	return adapter.Step{Kind: kind, TS: ts}, true, nil
}
