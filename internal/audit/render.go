// Package audit 是 Layer 1：把正規化後的上游步驟改寫成第三方視角的稽核日誌，
// 並把渲染結果以 append-only 方式鎖進 SQLite。改渲染邏輯只影響新步驟。
package audit

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/adapter"
)

// MaxTextBytes 限制單一步驟保留的上游文字，避免一列巨大工具輸出撐爆資料庫與 prompt。
// 超過上限的引文會在 Layer 2 逐字核對時失敗，這是精準優先的取捨。
const MaxTextBytes = 8 << 10

// Fingerprint 是上游列的內容指紋。重新同步後用它比對已鎖定的步驟，避免重複。
// 完全相同的兩列會被視為同一列，這是 SPEC 5.2 以內容指紋去重的既定取捨。
func Fingerprint(text []byte) [32]byte { return sha256.Sum256(text) }

// PendingStep 是一列待鎖定的稽核步驟。Seq 由 store 在交易內指派。
type PendingStep struct {
	Step        adapter.Step
	Fingerprint [32]byte
}

// Render 把正規化步驟改寫成第三方視角的一行稽核日誌。回傳值含結尾換行，
// 讓呼叫端可以直接串接成不可變前綴。
func Render(seq int64, step adapter.Step) string {
	text := clipText(step.Text)
	var b strings.Builder
	fmt.Fprintf(&b, "[STEP %d] ", seq)
	switch step.Kind {
	case adapter.KindMessage:
		if step.Role == "user" {
			b.WriteString("Developer requested")
		} else {
			b.WriteString(actor(step.Role))
			b.WriteString(" said")
		}
		writeText(&b, text)
	case adapter.KindToolCall:
		b.WriteString("MainAgent ran ")
		b.WriteString(toolName(step.Tool))
		writeText(&b, text)
	case adapter.KindToolResult:
		b.WriteString("Tool result")
		writeText(&b, text)
	case adapter.KindSessionMeta:
		b.WriteString("Session metadata")
		writeText(&b, text)
		b.WriteString(" source=")
		b.WriteString(step.Source.String())
	case adapter.KindSessionStart:
		b.WriteString("Session started")
		writeText(&b, text)
	case adapter.KindSessionExit:
		b.WriteString("Session ended")
	case adapter.KindGoalCompleted:
		b.WriteString("Goal completed")
	case adapter.KindTaskStart:
		b.WriteString("MainAgent started a task")
	case adapter.KindTaskComplete:
		b.WriteString("MainAgent finished the task")
		writeText(&b, text)
	default:
		b.WriteString("Event ")
		b.WriteString(string(step.Kind))
		writeText(&b, text)
	}
	if step.Warning != "" {
		b.WriteString(" (warning: ")
		b.WriteString(clipText(step.Warning))
		b.WriteString(")")
	}
	b.WriteByte('\n')
	return b.String()
}

func actor(role string) string {
	switch role {
	case "user":
		return "Developer"
	case "assistant":
		return "MainAgent"
	default:
		return "Participant"
	}
}

func toolName(name string) string {
	if name == "" {
		return "a tool"
	}
	return name
}

func writeText(b *strings.Builder, text string) {
	if text == "" {
		return
	}
	b.WriteString(": ")
	b.WriteString(text)
}

// clipText 截斷過長文字並保留合法 UTF-8；不靜默吞掉截斷事實。
func clipText(s string) string {
	if len(s) <= MaxTextBytes {
		return s
	}
	cut := MaxTextBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n[truncated]"
}
