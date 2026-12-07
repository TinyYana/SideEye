package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// SourceClass 是 Codex session_meta.payload.source 的分類結果，決定了 5.4 的第三層過濾。
// 上游型別不固定：可能是字串（"cli"、"vscode"）或物件（{"subagent":...}）。
type SourceClass int

const (
	// SourceUnknown 是無法辨識的 variant。依規格視為互動來源納入追蹤，並由呼叫端記錄警告。
	SourceUnknown SourceClass = iota
	// SourceForeground 是使用者正在看的互動對話。
	SourceForeground
	// SourceBackground 是無人背景 worker，預設排除。
	SourceBackground
)

func (s SourceClass) String() string {
	switch s {
	case SourceForeground:
		return "foreground"
	case SourceBackground:
		return "background"
	default:
		return "unknown"
	}
}

// ParseSessionSource 解析 Codex 的 session_meta.payload.source。
// 先看第一個非空白位元組分流：字串與物件走不同規則，未知 variant 回傳 SourceUnknown 而不是錯誤，
// 讓呼叫端能依 5.4「寧可多追蹤」處理。
func ParseSessionSource(raw json.RawMessage) (SourceClass, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return SourceUnknown, errors.New("session source 為空")
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return SourceUnknown, fmt.Errorf("session source 字串不合法：%w", err)
		}
		switch s {
		case "cli", "vscode":
			return SourceForeground, nil
		default:
			return SourceUnknown, nil
		}
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return SourceUnknown, fmt.Errorf("session source 物件不合法：%w", err)
		}
		if len(obj) != 1 {
			return SourceUnknown, fmt.Errorf("session source 物件需恰好一個 variant，收到 %d 個", len(obj))
		}
		for variant := range obj {
			switch variant {
			case "custom":
				return SourceForeground, nil
			case "subagent", "internal":
				return SourceBackground, nil
			default:
				return SourceUnknown, nil
			}
		}
	}
	return SourceUnknown, errors.New("session source 需為 JSON 字串或物件")
}

// SkipSource 依 5.4 的優先序判定是否排除：SIDEEYE_IGNORE、IgnoreEnv、SessionSource variant。
// SourceUnknown 一律納入，未知 variant 不得讓前景對話被誤丟。
func (f BackgroundFilter) SkipSource(getenv func(string) string, source SourceClass) bool {
	switch getenv("SIDEEYE_IGNORE") {
	case "1":
		return true
	case "0":
		return false
	}
	for _, name := range f.IgnoreEnv {
		if getenv(name) != "" {
			return true
		}
	}
	return source == SourceBackground
}
