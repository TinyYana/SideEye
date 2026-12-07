// Package adapter 定義 Codex 與 OMP 共用的正規化步驟型別。
// 上游 JSONL 一律寬鬆解碼，正規化成這裡的 Step 後才進入審查管線。
package adapter

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/protocol"
)

// Kind 是稽核步驟的種類，Stage 2 之後據此渲染成 [STEP k]。
type Kind string

const (
	KindSessionMeta   Kind = "session_meta"
	KindSessionStart  Kind = "session_start"
	KindSessionExit   Kind = "session_exit"
	KindGoalCompleted Kind = "goal_completed"
	KindMessage       Kind = "message"
	KindToolCall      Kind = "tool_call"
	KindToolResult    Kind = "tool_result"
	KindTaskStart     Kind = "task_start"
	KindTaskComplete  Kind = "task_complete"
)

// Step 是上游一列正規化後的稽核步驟。Source 只有 session_meta 會填。
type Step struct {
	Kind    Kind
	Role    string
	Tool    string
	Text    string
	TS      time.Time
	Source  protocol.SourceClass
	Warning string // 未知 variant 等可追蹤但不阻斷的問題
}

// TextOf 從上游 content 取出可讀文字。content 可能是字串，也可能是多型別陣列。
func TextOf(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	case '[':
		var parts []json.RawMessage
		if json.Unmarshal(trimmed, &parts) != nil {
			return ""
		}
		var b strings.Builder
		for _, part := range parts {
			var p struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Thinking  string          `json:"thinking"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(part, &p) != nil {
				continue
			}
			switch {
			case p.Type == "toolCall":
				appendText(&b, p.Name+" "+RawText(p.Arguments))
			case p.Text != "":
				// text、input_text、output_text 等不同上游命名都只取 text 欄位。
				appendText(&b, p.Text)
			case p.Thinking != "":
				appendText(&b, p.Thinking)
			}
		}
		return b.String()
	}
	return ""
}

func appendText(b *strings.Builder, s string) {
	if s == "" {
		return
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	b.WriteString(s)
}

// RawText 把上游的字串或任意 JSON 物件轉成可讀文字，物件以緊湊 JSON 表示。
func RawText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	var v any
	if json.Unmarshal(trimmed, &v) != nil {
		return ""
	}
	out, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(out)
}

// ParseTS 解析上游時間戳；壞值回傳零值，不讓一列壞時間毀掉整批。
func ParseTS(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999Z07:00"} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts
		}
	}
	return time.Time{}
}
