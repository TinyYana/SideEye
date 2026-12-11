package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// 沿用本機已登入的 Agent CLI 執行純文字審查。SideEye 不讀 ~/.codex、~/.claude、~/.omp 的任何檔案，
// 認證完全由官方 CLI 自己處理；這裡只負責組出「單次、無工具、不存檔、不載入擴充」的呼叫。
//
// 旗標已用本機實際安裝的版本核對過 --help（omp 19.4.10、claude 2.1.341、codex-cli 0.174.0）：
//
//	omp    -p --no-session --no-tools --no-extensions --no-skills --no-rules --no-context-files --no-lsp --no-title
//	       --system-prompt --thinking --model；使用者訊息走 stdin。--no-tools 同時不載入 MCP、LSP、擴充與記憶。
//	claude -p --no-session-persistence --tools "" --disable-slash-commands --strict-mcp-config --setting-sources ""
//	       --system-prompt --effort --model --output-format text；使用者訊息走 stdin。
//	       刻意不用 --bare：它會停用 OAuth 與 keychain，登入過的使用者反而無法使用。
//	codex  exec --ephemeral --ignore-user-config --ignore-rules -s read-only --skip-git-repo-check -C <dir>
//	       -o <file> -c model_reasoning_effort=… -m …，提示由 stdin（`-`）讀入；codex 沒有 system prompt 旗標，
//	       系統提示併入 stdin。--ignore-user-config 仍使用 CODEX_HOME 的登入狀態。
//	       codex 的 -o 與 -c 本機只驗證到旗標可被解析（測試帳號額度用盡），成功回應路徑尚未實測。

// 支援的 CLI 名稱，同時也是自動偵測的優先順序。
const (
	CLIOmp    = "omp"
	CLIClaude = "claude"
	CLICodex  = "codex"
)

// CLINames 是自動偵測順序。
var CLINames = []string{CLIOmp, CLIClaude, CLICodex}

const (
	// DefaultCLITimeout 是單次 CLI 呼叫的上限，涵蓋啟動與推理。
	DefaultCLITimeout = 120 * time.Second
	cliWaitDelay      = 3 * time.Second
	maxJSONCandidates = 16 // 說明文字裡的大括號不會讓擷取退化成平方時間
	jsonOnlyHint      = "\n\n只輸出單一 JSON 物件，不要使用 Markdown 程式碼圍籬，也不要加任何說明文字。\n"
)

// 本機 CLI 的固定診斷類別。錯誤只回這些值：不帶使用者填的名稱、暫存目錄與執行檔路徑（PathError 會含 TMPDIR）、
// 結束碼文字，也不帶 CLI 的輸出，診斷輸出才不會把這些東西帶進日誌或終端機。
var (
	ErrCLIInvalidName = errors.New("cli_invalid_name")
	ErrCLIInvalidPath = errors.New("cli_invalid_path")
	ErrCLITempDir     = errors.New("cli_tempdir_error")
	ErrCLIStart       = errors.New("cli_start_error")
	ErrCLITimeout     = errors.New("cli_timeout")
	ErrCLICanceled    = errors.New("cli_canceled")
	ErrCLIExec        = errors.New("cli_exec_error")
	ErrCLIOutput      = errors.New("cli_output_error")
)

// CLIConfig 設定一個本機 CLI。Model 只有使用者明確指定時才傳給 CLI，空字串代表沿用該 CLI 自己的預設模型。
type CLIConfig struct {
	Name           string
	Path           string
	Model          string
	Timeout        time.Duration
	MaxOutputBytes int64
}

// CLIProvider 以子程序呼叫本機 Agent CLI，實作 Provider。
type CLIProvider struct {
	name, path, model string
	timeout           time.Duration
	maxOutput         int64
}

// NewCLI 建立 CLIProvider。名稱必須是支援的 CLI，Path 為已解析的執行檔路徑。
func NewCLI(cfg CLIConfig) (*CLIProvider, error) {
	known := false
	for _, n := range CLINames {
		known = known || n == cfg.Name
	}
	if !known {
		return nil, ErrCLIInvalidName
	}
	if cfg.Path == "" {
		return nil, ErrCLIInvalidPath
	}
	p := &CLIProvider{name: cfg.Name, path: cfg.Path, model: strings.TrimSpace(cfg.Model), timeout: cfg.Timeout, maxOutput: cfg.MaxOutputBytes}
	if p.timeout <= 0 {
		p.timeout = DefaultCLITimeout
	}
	if p.maxOutput <= 0 {
		p.maxOutput = DefaultMaxResponseBytes
	}
	return p, nil
}

// Complete 在一次性空暫存目錄中執行 CLI。錯誤只回上面的固定類別，不帶名稱、路徑、結束碼、stderr 或輸出內容。
func (p *CLIProvider) Complete(ctx context.Context, req Request) (Response, error) {
	if strings.TrimSpace(req.User) == "" {
		return Response{}, ErrInvalidRequest
	}
	if req.Effort != "" && !req.Effort.Valid() {
		return Response{}, ErrInvalidEffort
	}
	dir, err := os.MkdirTemp("", "se-cli-*")
	if err != nil {
		return Response{}, ErrCLITempDir
	}
	defer os.RemoveAll(dir)

	outFile := filepath.Join(dir, "out.txt") // 只有 codex 使用
	args, stdin := p.command(req, dir, outFile)

	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.path, args...)
	cmd.Dir = dir
	cmd.Env = cliEnv(os.Environ())
	cmd.Stdin = strings.NewReader(stdin)
	stdout := &cappedBuffer{max: p.maxOutput}
	cmd.Stdout = stdout
	cmd.Stderr = nil // /dev/null：stderr 可能帶認證或路徑資訊，不收集
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = cliWaitDelay

	runErr := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return Response{}, ErrCLITimeout
		}
		return Response{}, ErrCLICanceled
	}
	if runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			return Response{}, ErrCLIExec
		}
		return Response{}, ErrCLIStart
	}
	if stdout.overflow {
		return Response{}, ErrCLIOutput
	}

	raw := stdout.buf.Bytes()
	if p.name == CLICodex {
		if data, err := readCapped(outFile, p.maxOutput); err == nil && len(bytes.TrimSpace(data)) > 0 {
			raw = data
		}
	}
	text := strings.TrimSpace(string(raw))
	if req.JSON {
		obj, err := extractJSONObject(text)
		if err != nil {
			return Response{}, ErrCLIOutput
		}
		text = obj
	}
	if text == "" {
		return Response{}, ErrCLIOutput
	}
	model := p.model
	if model == "" {
		model = "cli:" + p.name
	}
	return Response{Text: text, Model: model, FinishReason: "stop"}, nil
}

// cliEffort 在 fast 時把概念檔位降一級給 omp 與 claude：本機 CLI 沿用使用者預設的大模型，
// 同一份 3 萬字審查提示在 high 實測有的 27 秒完成、有的超過 90 秒被逾時終止（樣本很小），
// 而審查是循序進行的，一次逾時就讓整輪提醒落空。low 維持 low；不是 fast 的呼叫（Critic）維持原檔位。
func cliEffort(e Effort, fast bool) string {
	if fast {
		switch e {
		case EffortHigh:
			return "medium"
		case EffortMax:
			return "high"
		}
	}
	return string(e)
}

// command 組出該 CLI 的參數與 stdin。提示一律走 stdin，避免命令列過長或被誤判成旗標。
func (p *CLIProvider) command(req Request, dir, outFile string) (args []string, stdin string) {
	user := req.User
	if req.JSON {
		user += jsonOnlyHint
	}
	switch p.name {
	case CLIOmp:
		args = []string{"-p", "--no-session", "--no-tools", "--no-extensions", "--no-skills", "--no-rules",
			"--no-context-files", "--no-lsp", "--no-title"}
		if req.System != "" {
			args = append(args, "--system-prompt="+req.System)
		}
		if req.Effort != "" {
			args = append(args, "--thinking="+cliEffort(req.Effort, req.Fast))
		}
		if p.model != "" {
			args = append(args, "--model="+p.model)
		}
		return args, user
	case CLIClaude:
		args = []string{"-p", "--no-session-persistence", "--tools", "", "--disable-slash-commands",
			"--strict-mcp-config", "--setting-sources", "", "--output-format", "text"}
		if req.System != "" {
			args = append(args, "--system-prompt="+req.System)
		}
		if req.Effort != "" {
			args = append(args, "--effort="+cliEffort(req.Effort, req.Fast))
		}
		if p.model != "" {
			args = append(args, "--model="+p.model)
		}
		return args, user
	default: // CLICodex；NewCLI 已限制名稱
		args = []string{"exec", "--ephemeral", "--ignore-user-config", "--ignore-rules", "-s", "read-only",
			"--skip-git-repo-check", "-C", dir, "-o", outFile}
		if req.Effort != "" {
			effort := string(req.Effort)
			if req.Effort == EffortMax {
				effort = "xhigh" // codex 的最高檔位名稱
			}
			args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
		}
		if p.model != "" {
			args = append(args, "-m", p.model)
		}
		args = append(args, "-")
		if req.System != "" {
			user = req.System + "\n\n---\n\n" + user
		}
		return args, user
	}
}

// cliEnv 複製行程環境，強制 SIDEEYE_IGNORE=1 讓 CLI 的 hook 不會回打 SideEye，並移除 SideEye 自己的金鑰。
func cliEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, "SIDEEYE_IGNORE") || strings.EqualFold(key, APIKeyEnv) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "SIDEEYE_IGNORE=1")
}

// cappedBuffer 只保留前 max bytes；超出的部分丟棄並標記，但仍回報寫入成功，避免子程序卡在管線上。
type cappedBuffer struct {
	buf      bytes.Buffer
	max      int64
	overflow bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.max - int64(b.buf.Len()); int64(n) > room {
		b.overflow = true
		p = p[:max(room, 0)]
	}
	b.buf.Write(p)
	return n, nil
}

func readCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// extractJSONObject 從 CLI 輸出擷取第一個完整的 JSON 物件，容許前後說明文字與 Markdown 圍籬。
// 只負責取出位元組；欄位驗證仍由 internal/observer 的嚴格解碼負責。
func extractJSONObject(text string) (string, error) {
	for i, tries := 0, 0; i < len(text) && tries < maxJSONCandidates; i++ {
		if text[i] != '{' {
			continue
		}
		tries++
		var obj json.RawMessage
		dec := json.NewDecoder(strings.NewReader(text[i:]))
		if err := dec.Decode(&obj); err == nil {
			return string(obj), nil
		}
	}
	return "", errors.New("no json object")
}
