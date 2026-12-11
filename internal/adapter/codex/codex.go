// Package codex 正規化 Codex CLI 的 hook payload 與 JSONL transcript。
// 上游欄位會隨版本增減，這裡一律用 encoding/json 寬鬆解碼，不做未知欄位拒絕。
package codex

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/protocol"
)

type envelope struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

// Normalize 把一列 Codex JSONL 轉成稽核步驟。ok=false 代表高頻或無用雜訊。
func Normalize(line []byte) (adapter.Step, bool, error) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil {
		return adapter.Step{}, false, err
	}
	ts := adapter.ParseTS(env.Timestamp)
	switch env.Type {
	case "session_meta":
		return normalizeSessionMeta(env.Payload, ts)
	case "response_item":
		return normalizeResponseItem(env.Payload, ts)
	case "event_msg":
		return normalizeEventMsg(env.Payload, ts)
	default:
		return adapter.Step{}, false, nil
	}
}

func normalizeSessionMeta(raw json.RawMessage, ts time.Time) (adapter.Step, bool, error) {
	var p struct {
		Source json.RawMessage `json:"source"`
		CWD    string          `json:"cwd"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return adapter.Step{}, false, err
	}
	class, err := protocol.ParseSessionSource(p.Source)
	step := adapter.Step{Kind: adapter.KindSessionMeta, Text: p.CWD, TS: ts, Source: class}
	switch {
	case err != nil:
		step.Source = protocol.SourceUnknown
		step.Warning = err.Error()
	case class == protocol.SourceUnknown:
		step.Warning = "未知 session source variant，視為互動來源"
	}
	return step, true, nil
}

func normalizeResponseItem(raw json.RawMessage, ts time.Time) (adapter.Step, bool, error) {
	var p struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		Arguments json.RawMessage `json:"arguments"`
		Output    json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return adapter.Step{}, false, err
	}
	switch p.Type {
	case "message":
		// developer 與 system 訊息是 Codex 自己注入的權限、記憶、多代理與指令狀態，
		// 使用者貼進對話的 AGENTS.md 也是一整頁規則：它們不是這個 session 做了什麼的證據，
		// 卻會把審查提示撐到數萬字，讓本機 CLI 變慢到逾時。實測 33 步的 session 有 4 成是這類文字。
		if p.Role == "developer" || p.Role == "system" {
			return adapter.Step{}, false, nil
		}
		text := adapter.TextOf(p.Content)
		if text == "" || (p.Role == "user" && injectedContext(p.Content, text)) {
			return adapter.Step{}, false, nil
		}
		return adapter.Step{Kind: adapter.KindMessage, Role: p.Role, Text: text, TS: ts}, true, nil
	case "custom_tool_call", "function_call":
		text := adapter.RawText(p.Input)
		if text == "" {
			text = adapter.RawText(p.Arguments)
		}
		return adapter.Step{Kind: adapter.KindToolCall, Tool: p.Name, Text: text, TS: ts}, true, nil
	case "custom_tool_call_output", "function_call_output":
		return adapter.Step{Kind: adapter.KindToolResult, Text: adapter.RawText(p.Output), TS: ts}, true, nil
	default:
		// reasoning、additional_tools、configuration_update 等不進稽核日誌。
		return adapter.Step{}, false, nil
	}
}

// injectedContext 辨認 Codex 在使用者訊息位置自動塞入的專案指引與環境描述，不是使用者本人的請求。
//
// 只認 Codex 信封的完整結構，不看單一前綴：整則訊息只有一個 input_text 區塊，內容從信封開頭
// 一路到信封結尾標籤為止，中間不再出現同名開頭。使用者在問題前後引用或貼上這些字樣，
// 訊息就不會同時符合開頭與結尾，一律保留。信封之外的人話不會被丟掉。
func injectedContext(content json.RawMessage, text string) bool {
	var parts []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(content, &parts) != nil || len(parts) != 1 || parts[0].Type != "input_text" {
		return false
	}
	t := strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(t, "# AGENTS.md instructions for "); ok {
		head, body, ok := strings.Cut(rest, "\n\n<INSTRUCTIONS>\n")
		return ok && head != "" && !strings.Contains(head, "\n") &&
			strings.HasSuffix(body, "\n</INSTRUCTIONS>") && !strings.Contains(body, "# AGENTS.md instructions for ")
	}
	return taggedBlock(t, "environment_context") || taggedBlock(t, "user_instructions")
}

// taggedBlock 判斷 t 是不是單一個 <tag>…</tag> 區塊，標籤各出現一次且分別是開頭與結尾。
func taggedBlock(t, tag string) bool {
	open, closing := "<"+tag+">", "</"+tag+">"
	return strings.HasPrefix(t, open) && strings.HasSuffix(t, closing) &&
		strings.Count(t, open) == 1 && strings.Count(t, closing) == 1
}

func normalizeEventMsg(raw json.RawMessage, ts time.Time) (adapter.Step, bool, error) {
	var p struct {
		Type             string `json:"type"`
		LastAgentMessage string `json:"last_agent_message"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return adapter.Step{}, false, err
	}
	switch p.Type {
	case "task_started":
		return adapter.Step{Kind: adapter.KindTaskStart, TS: ts}, true, nil
	case "task_complete":
		return adapter.Step{Kind: adapter.KindTaskComplete, Text: p.LastAgentMessage, TS: ts}, true, nil
	default:
		// token_count、item_completed、thread_settings_applied 等高頻事件不推進步數。
		return adapter.Step{}, false, nil
	}
}

// HookInput 是 Codex hook 從 stdin 送來的寬鬆 payload。
type HookInput struct {
	SessionID      string          `json:"session_id"`
	CWD            string          `json:"cwd"`
	TranscriptPath string          `json:"transcript_path"`
	Prompt         string          `json:"prompt"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	Source         json.RawMessage `json:"source"`
}

const (
	maxSessionMetaLineBytes = 4 << 20
	maxSessionMetaScanBytes = 8 << 20
	maxSessionMetaLines     = 128
	sessionSourceTimeout    = 25 * time.Millisecond
)

// SessionSource 先看 hook payload 是否帶可辨識的 session source，否則讀 transcript 開頭的 session_meta。
// Codex SessionStart 的 source 是 startup、resume 等啟動原因，不是 SessionSource；
// 解析成 SourceUnknown 時必須回查 transcript，不能被啟動原因遮蔽。
// 讀不到時回傳 SourceUnknown，依 5.4 視為互動來源納入。
func (h HookInput) SessionSource() protocol.SourceClass {
	if len(h.Source) > 0 {
		if class, err := protocol.ParseSessionSource(h.Source); err == nil && class != protocol.SourceUnknown {
			return class
		}
	}
	if h.TranscriptPath != "" {
		if class, ok := SessionSourceFromTranscript(h.TranscriptPath); ok {
			return class
		}
	}
	return protocol.SourceUnknown
}

// SessionSourceFromTranscript 只讀 transcript 開頭少量完整列，找 session_meta.payload.source。
// 有總期限與整段掃描位元組上限，hook 路徑不會無上限開檔掃描。
func SessionSourceFromTranscript(path string) (protocol.SourceClass, bool) {
	return sessionSourceFromTranscript(path, time.Now().Add(sessionSourceTimeout), maxSessionMetaScanBytes)
}

func sessionSourceFromTranscript(path string, deadline time.Time, maxBytes int64) (protocol.SourceClass, bool) {
	return sessionSourceFromTranscriptAt(path, deadline, maxBytes, time.Now)
}

func sessionSourceFromTranscriptAt(path string, deadline time.Time, maxBytes int64, now func() time.Time) (protocol.SourceClass, bool) {
	expired := func() bool {
		return !deadline.IsZero() && !now().Before(deadline)
	}
	if maxBytes <= 0 || expired() {
		return protocol.SourceUnknown, false
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return protocol.SourceUnknown, false
	}
	f, err := os.Open(path)
	if err != nil {
		return protocol.SourceUnknown, false
	}
	defer f.Close()
	if expired() {
		return protocol.SourceUnknown, false
	}
	// 上限直接包在底層 reader；bufio 的預讀也不會超過 maxBytes。
	br := bufio.NewReaderSize(io.LimitReader(f, maxBytes), 64<<10)
	var scanned int64
	for range maxSessionMetaLines {
		if expired() {
			return protocol.SourceUnknown, false
		}
		remaining := maxBytes - scanned
		if remaining <= 0 {
			return protocol.SourceUnknown, false
		}
		lineMax := min(int64(maxSessionMetaLineBytes), remaining)
		line, readErr := readLineLimited(br, int(lineMax))
		scanned += int64(len(line))
		if len(line) > 0 {
			var env struct {
				Type    string `json:"type"`
				Payload struct {
					Source json.RawMessage `json:"source"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &env) == nil && env.Type == "session_meta" {
				class, parseErr := protocol.ParseSessionSource(env.Payload.Source)
				if parseErr != nil || expired() {
					return protocol.SourceUnknown, false
				}
				return class, true
			}
		}
		if readErr != nil || expired() {
			return protocol.SourceUnknown, false
		}
	}
	return protocol.SourceUnknown, false
}

var errMetaLineTooLong = errors.New("session_meta 列過長")

func readLineLimited(br *bufio.Reader, max int) ([]byte, error) {
	var out []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(out)+len(frag) > max {
			return nil, errMetaLineTooLong
		}
		out = append(out, frag...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(out) > 0 {
			return out, io.EOF
		}
		return out, err
	}
}

// ParseHook 寬鬆解析 hook payload；未知欄位一律忽略，格式錯誤回傳零值而不是錯誤。
func ParseHook(raw []byte) HookInput {
	var h HookInput
	_ = json.Unmarshal(raw, &h)
	return h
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
	return s[:n]
}
