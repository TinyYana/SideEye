// Package protocol 定義 adapter 送進常駐實例的事件（POST /v1/events）與 ~/.sideeye/runtime.json。
// 邊界上的未知輸入只在這裡驗證一次，往內傳的都是合法值。
package protocol

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/jsonx"
)

const (
	// EventsPath 是常駐實例唯一的寫入端點。
	EventsPath = "/v1/events"
	// HealthPath 回報常駐實例活著（GET，同樣要 Bearer Token）。
	HealthPath = "/v1/health"
	// NotifyTestPath 讓 sideeye doctor --ping 請桌寵顯示一則確認便箋（POST，同樣要 Bearer Token）。
	// 它不經審查管線，不呼叫任何模型，不耗 token。
	NotifyTestPath = "/v1/notify-test"
	// MaxEventBytes 限制單一請求大小，超過視為不合法。
	MaxEventBytes = 256 << 10
	// MaxRuntimeBytes 限制 runtime.json 大小。
	MaxRuntimeBytes = 4 << 10

	EventSessionStart = "session_start"
	EventPromptSubmit = "prompt_submit"
	EventToolStep     = "tool_step"
	EventTurnStop     = "turn_stop"
	EventSessionEnd   = "session_end"
)

var (
	sourcePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	eventTypes    = map[string]bool{
		EventSessionStart: true, EventPromptSubmit: true, EventToolStep: true,
		EventTurnStop: true, EventSessionEnd: true,
	}
)

// Event 是各 adapter 統一後的事件。Stage 1/2 只靠它與 transcript 重建稽核日誌。
type Event struct {
	Source         string    `json:"source"`
	SessionID      string    `json:"session_id"`
	Type           string    `json:"type"`
	CWD            string    `json:"cwd"`
	TS             time.Time `json:"ts"`
	TranscriptPath string    `json:"transcript_path,omitempty"`
	Prompt         string    `json:"prompt,omitempty"`
	Tool           string    `json:"tool,omitempty"`
	Summary        string    `json:"summary,omitempty"`
}

// Validate 檢查必要欄位與列舉值。
func (e Event) Validate() error {
	switch {
	case !sourcePattern.MatchString(e.Source):
		return fmt.Errorf("source %q 不合法：需為小寫識別字，例如 codex、omp", e.Source)
	case e.SessionID == "":
		return errors.New("session_id 不可為空")
	case !eventTypes[e.Type]:
		return fmt.Errorf("type %q 不合法", e.Type)
	case e.TS.IsZero():
		return errors.New("ts 不可為空")
	case e.Type == EventPromptSubmit && e.Prompt == "":
		return errors.New("prompt_submit 需要 prompt")
	case e.Type == EventToolStep && e.Tool == "":
		return errors.New("tool_step 需要 tool")
	}
	return nil
}

// ParseEvent 從請求本文解析並驗證事件。超過 MaxEventBytes、未知欄位、第二個 JSON 或尾隨雜訊都視為錯誤，
// 避免 adapter 與 core 悄悄漂移。
func ParseEvent(r io.Reader) (Event, error) {
	var e Event
	if err := jsonx.DecodeOne(r, MaxEventBytes, &e); err != nil {
		return Event{}, fmt.Errorf("事件 JSON 不合法：%w", err)
	}
	return e, e.Validate()
}

// Runtime 是常駐實例寫入 ~/.sideeye/runtime.json 的連線資訊。
// Addr 為 127.0.0.1:port（或 "unix:<path>"），Token 為隨機 Bearer Token。
type Runtime struct {
	Version int       `json:"version"`
	Addr    string    `json:"addr"`
	Token   string    `json:"token"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
}

const minTokenLen = 32

// Validate 要求位址只能是 loopback 或本機 socket，且 token 夠長。
func (rt Runtime) Validate() error {
	if rt.Version != 1 {
		return fmt.Errorf("runtime version %d 不支援", rt.Version)
	}
	if len(rt.Token) < minTokenLen {
		return fmt.Errorf("token 至少 %d 字元", minTokenLen)
	}
	if rt.PID <= 0 {
		return errors.New("pid 不合法")
	}
	if strings.HasPrefix(rt.Addr, "unix:") && len(rt.Addr) > len("unix:") {
		return nil
	}
	host, port, err := net.SplitHostPort(rt.Addr)
	if err != nil {
		return fmt.Errorf("addr %q 不合法：%w", rt.Addr, err)
	}
	if !asciiDigits(port) {
		return fmt.Errorf("addr %q 的埠號只能是數字", rt.Addr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("addr %q 的埠號需為 1 至 65535", rt.Addr)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("addr %q 必須綁定 loopback", rt.Addr)
	}
	return nil
}

// LoadRuntime 讀取並驗證 runtime.json。Unix 上權限比 0600 寬就拒絕，因為檔案內含 token。
func LoadRuntime(path string) (Runtime, error) {
	f, err := os.Open(path)
	if err != nil {
		return Runtime{}, err
	}
	defer f.Close()
	if runtime.GOOS != "windows" {
		st, err := f.Stat()
		if err != nil {
			return Runtime{}, err
		}
		if st.Mode().Perm()&0o077 != 0 {
			return Runtime{}, fmt.Errorf("%s 權限為 %o，需為 0600", path, st.Mode().Perm())
		}
	}
	var rt Runtime
	if err := jsonx.DecodeOne(f, MaxRuntimeBytes, &rt); err != nil {
		return Runtime{}, fmt.Errorf("%s 不合法：%w", path, err)
	}
	return rt, rt.Validate()
}

// BackgroundFilter 決定某個 session 是否為無人背景 worker，需排除。
// IgnoreEnv 為「只要設定且非空就排除」的環境變數名，來自 config.toml 的自訂名單，預設為空。
// SIDEEYE_IGNORE=1 一律排除，SIDEEYE_IGNORE=0 一律納入，兩者優先於 IgnoreEnv。
// 注意：ORCA_PANE_KEY 不可放進名單。實測它出現在 Orca 的前景互動 TTY，不出現在結構化背景 worker。
type BackgroundFilter struct {
	IgnoreEnv []string
}

// DefaultBackgroundFilter 只認顯式的 SIDEEYE_IGNORE。可靠的派工標記確認前不預設任何環境變數名，見 docs/SPEC.md 5.4。
func DefaultBackgroundFilter() BackgroundFilter { return BackgroundFilter{} }

// Skip 回報該環境下的 session 是否應被忽略；沒有 session source 時只套用前兩層規則。
func (f BackgroundFilter) Skip(getenv func(string) string) bool {
	return f.SkipSource(getenv, SourceForeground)
}

// asciiDigits 排除 Atoi 會接受的正負號。
func asciiDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}
