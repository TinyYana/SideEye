// Package omp 正規化 OhMyPi（omp）的 JSONL transcript。
// type="custom" 是高頻狀態雜訊，只有關鍵邊界（session_exit、goal-completed）保留。
package omp

import (
	"encoding/json"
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

// Normalize 把一列 OMP JSONL 轉成稽核步驟。ok=false 代表狀態雜訊。
func Normalize(line []byte) (adapter.Step, bool, error) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil {
		return adapter.Step{}, false, err
	}
	ts := adapter.ParseTS(env.Timestamp)
	switch env.Type {
	case "message":
		var m struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(env.Message, &m); err != nil {
			return adapter.Step{}, false, err
		}
		text := adapter.TextOf(m.Content)
		if text == "" {
			return adapter.Step{}, false, nil
		}
		return adapter.Step{Kind: adapter.KindMessage, Role: m.Role, Text: text, TS: ts}, true, nil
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
