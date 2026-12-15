package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 以下旗標都是以本機 omp 19.4.9 的 `omp --help` 與實測確認的真實旗標。
//
// 串流模式選 `-p --mode=json`：每輪一個行程、事件以 JSON Lines 逐行輸出，沒有雙向 stdin 協定要維護，
// 逾時與取消就是整組行程終止；多輪靠同一個 --session-dir 加 --continue 接續同一份 .jsonl。
// （--mode=rpc 需要常駐行程與指令協定，狀態與清理面都更大。）
//
// 規格寫的 `--no-tools --tools=...` 不能用：實測 `--no-tools cannot be combined with --extension`。
// 工具面改由 `--tools=` 白名單加 web guard 擴充的 tool_call 守衛收斂（見 omp_guard.js）。
// `find` 需要 judge model、`ls` 不是內建工具名，實測分別為「Built-in tool unavailable」與不存在，
// 檔案搜尋改用內建 `glob`，列目錄用 `read`。
var ompToolList = "read,edit,write,grep,glob,run_tests"

const (
	maxOmpLine       = 4 << 20
	maxOmpStderrKeep = 2048
	ompWaitDelay     = 3 * time.Second
)

// ompKillGrace 是 --max-time 之外多給的硬性寬限，到期後整組行程直接 SIGKILL。測試會縮短它。
var ompKillGrace = 10 * time.Second

// ompRunParams 是單輪 omp 子程序的啟動參數。
type ompRunParams struct {
	Bin          string
	Box          *ompBox
	Prompt       string
	Observe      bool    // true 才載入官方 SideEye 事件擴充
	MaxCost      float64 // --max-cost（USD）
	MaxTime      time.Duration
	GoBin        string
	GoPath       string
	BwrapBin     string
	RequireBwrap bool
	StubEnv      []string // 測試用：附加到子程序環境
}

// ompPromptArg 避免訪客訊息被 omp 當成旗標（以 - 開頭）或檔案附件（以 @ 開頭）。
func ompPromptArg(prompt string) string {
	p := strings.TrimSpace(prompt)
	if strings.HasPrefix(p, "@") || strings.HasPrefix(p, "-") {
		return "任務：" + p
	}
	return p
}

func (p ompRunParams) args(continueSession bool) []string {
	args := []string{
		"-p", "--mode=json",
		"--model", ompModelProvider + "/" + ompModelID,
		"--tools=" + ompToolList,
	}
	if p.Observe {
		args = append(args, "-e", p.Box.sideeyeExtPath())
	}
	args = append(args,
		"-e", p.Box.guardExtPath(),
		"--no-extensions", "--no-skills", "--no-rules", "--no-context-files",
		"--no-lsp", "--no-pty", "--offline", "--no-title",
		"--max-cost", strconv.FormatFloat(p.MaxCost, 'f', 4, 64),
		"--max-time", strconv.Itoa(max(1, int(p.MaxTime/time.Second))),
		"--session-dir", p.Box.sessionsDir(),
		"--cwd", p.Box.workspace(),
	)
	if continueSession {
		args = append(args, "--continue")
	}
	return append(args, ompPromptArg(p.Prompt))
}

// env 從零組起：不繼承宿主任何環境變數（金鑰、HOME、XDG 都不會洩漏進去）。
func (p ompRunParams) env(self string) []string {
	b := p.Box
	env := []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + b.homeDir(),
		"XDG_CONFIG_HOME=" + b.homeDir() + "/.config",
		"XDG_DATA_HOME=" + b.homeDir() + "/.local/share",
		"XDG_CACHE_HOME=" + b.homeDir() + "/.cache",
		"TMPDIR=" + b.tmpDir(),
		"PI_CODING_AGENT_DIR=" + b.agentDir(),
		"PI_NO_PTY=1",
		"NO_COLOR=1",
		"SIDEEYE_HOME=" + b.sideeyeDir(),
		"SIDEEYE_RUNTIME=" + b.runtimePath(),
		"SIDEEYE_IGNORE=0",
		// omp 會依模型挑 edit 工具變體（部分模型預設 hashline，參數是單一 input 字串）。
		// 沙盒守衛與帳本都靠 path 參數驗證寫入範圍，這裡固定成 path/old_string/new_string 的 replace 變體，換模型不影響防線。
		"PI_EDIT_VARIANT=replace",
		"SIDEEYE_WEB_WORKSPACE=" + b.workspace(),
		"SIDEEYE_WEB_GOCACHE=" + b.goCacheDir(),
		"SIDEEYE_WEB_CACHE_SEED=" + b.cacheSeed(),
		"SIDEEYE_WEB_SELF_BIN=" + self,
		"SIDEEYE_WEB_BWRAP_BIN=" + p.BwrapBin,
		"SIDEEYE_WEB_REQUIRE_BWRAP=" + strconv.FormatBool(p.RequireBwrap),
		"SIDEEYE_WEB_GOPATH=" + b.tmpDir() + "/gopath",
		"SIDEEYE_WEB_TEST_HOME=" + b.tmpDir(),
	}
	if p.GoBin != "" {
		env = append(env, "SIDEEYE_WEB_GO_BIN="+p.GoBin)
	}
	if p.GoPath != "" {
		env = append(env, "SIDEEYE_WEB_GO_PATH="+p.GoPath)
	}
	return append(env, p.StubEnv...)
}

// ompEvent 是從 omp `--mode=json` 串流萃取出的、前端與預算需要的事件。
type ompEvent struct {
	Kind       string // session | text | tool_start | tool_end | usage | end
	SessionID  string
	Text       string
	ToolID     string
	Tool       string
	Args       json.RawMessage
	IsError    bool
	Prompt     int64
	Completion int64
	Total      int64
}

type ompRawEvent struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	AME  *struct {
		Type  string `json:"type"`
		Delta string `json:"delta"`
	} `json:"assistantMessageEvent"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Args       json.RawMessage `json:"args"`
	IsError    bool            `json:"isError"`
	Result     *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
	Message *struct {
		Role  string `json:"role"`
		Usage *struct {
			Input       int64 `json:"input"`
			Output      int64 `json:"output"`
			TotalTokens int64 `json:"totalTokens"`
		} `json:"usage"`
	} `json:"message"`
}

// parseOmpLine 把一行 omp JSON 事件轉成 ompEvent；不關心的事件回傳 ok=false。
func parseOmpLine(line []byte) (ompEvent, bool) {
	var raw ompRawEvent
	if json.Unmarshal(line, &raw) != nil {
		return ompEvent{}, false
	}
	switch raw.Type {
	case "session":
		return ompEvent{Kind: "session", SessionID: raw.ID}, true
	case "message_update":
		if raw.AME != nil && raw.AME.Type == "text_delta" && raw.AME.Delta != "" {
			return ompEvent{Kind: "text", Text: raw.AME.Delta}, true
		}
	case "tool_execution_start":
		return ompEvent{Kind: "tool_start", ToolID: raw.ToolCallID, Tool: raw.ToolName, Args: raw.Args}, true
	case "tool_execution_end":
		var sb strings.Builder
		if raw.Result != nil {
			for _, c := range raw.Result.Content {
				if c.Type == "text" {
					sb.WriteString(c.Text)
				}
			}
		}
		return ompEvent{Kind: "tool_end", ToolID: raw.ToolCallID, Tool: raw.ToolName, Text: sb.String(), IsError: raw.IsError}, true
	case "message_end":
		if raw.Message != nil && raw.Message.Role == "assistant" && raw.Message.Usage != nil {
			u := raw.Message.Usage
			total := u.TotalTokens
			if total == 0 {
				total = u.Input + u.Output
			}
			return ompEvent{Kind: "usage", Prompt: u.Input, Completion: u.Output, Total: total}, true
		}
	case "agent_end":
		return ompEvent{Kind: "end"}, true
	}
	return ompEvent{}, false
}

// ompRunResult 描述一輪子程序的結局。
type ompRunResult struct {
	Started  bool
	TimedOut bool
	Canceled bool
	ExitErr  error
	Stderr   string
}

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > maxOmpStderrKeep {
		t.buf = t.buf[len(t.buf)-maxOmpStderrKeep:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// runOmpTurn 啟動一輪隔離的 omp 子程序並逐行回報事件。
// 取消、逾時或正常結束後，整個行程群組都會被終止（含 go test 等後代），確保零殘留行程。
func runOmpTurn(ctx context.Context, p ompRunParams, onEvent func(ompEvent)) ompRunResult {
	var res ompRunResult
	turnCtx, cancel := context.WithTimeout(ctx, p.MaxTime+ompKillGrace)
	defer cancel()

	cmd := exec.CommandContext(turnCtx, p.Bin, p.args(p.Box.hasSessionFile())...)
	cmd.Dir = p.Box.workspace()
	self, err := os.Executable()
	if err != nil || self == "" {
		res.ExitErr = errors.New("無法定位 Go 驗證器")
		return res
	}
	cmd.Env = p.env(self)
	cmd.Stdin = nil // /dev/null：非 TTY 的 stdin 會讓 omp 卡在 readPipedInput 等 EOF
	setProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			killProcessGroup(cmd.Process.Pid)
		}
		return nil
	}
	cmd.WaitDelay = ompWaitDelay
	stderr := &tailBuffer{}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		res.ExitErr = err
		return res
	}
	if err := cmd.Start(); err != nil {
		res.ExitErr = errors.New("omp 無法啟動")
		return res
	}
	res.Started = true

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), maxOmpLine)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		if ev, ok := parseOmpLine(line); ok && onEvent != nil {
			onEvent(ev)
		}
	}
	// 輸出結束（正常結束或被殺）：先在 leader 還沒被回收時終止整個群組，再 Wait。
	killProcessGroup(cmd.Process.Pid)
	if scanErr := scanner.Err(); scanErr != nil {
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()
	switch {
	case errors.Is(turnCtx.Err(), context.DeadlineExceeded):
		res.TimedOut = true
	case ctx.Err() != nil:
		res.Canceled = true
	}
	res.ExitErr = waitErr
	res.Stderr = stderr.String()
	return res
}

// ompCleanError 把子程序結局轉成不含路徑與金鑰的簡短原因，供日誌使用。
func ompCleanError(r ompRunResult) string {
	switch {
	case r.TimedOut:
		return "timeout"
	case r.Canceled:
		return "canceled"
	case r.ExitErr != nil:
		var ee *exec.ExitError
		if errors.As(r.ExitErr, &ee) {
			return fmt.Sprintf("exit_%d", ee.ExitCode())
		}
		return "run_failed"
	}
	return ""
}

func ompBinUsable(path string) error {
	if path == "" {
		return errors.New("未設定")
	}
	info, err := os.Stat(path)
	if err != nil {
		return errors.New("找不到檔案")
	}
	if info.IsDir() || info.Mode().Perm()&0o111 == 0 {
		return errors.New("不是可執行檔")
	}
	return nil
}
