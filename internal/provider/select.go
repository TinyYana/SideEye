package provider

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrNoBackend 表示沒有金鑰、也找不到任何本機 Agent CLI。
var ErrNoBackend = errors.New("尚未偵測到推理後端：可先登入本機 omp、claude 或 codex，或在 ~/.sideeye/env 設定 " + APIKeyEnv)

// Resolve 的固定診斷類別。訊息只含固定欄位名稱與已驗證的 CLI 名稱，不回顯使用者填的值。
var (
	ErrInvalidProvider = errors.New(ProviderEnv + " 的格式無效，可用：http、openai、cli、cli:omp、cli:claude、cli:codex")
	ErrCLINotFound     = errors.New("cli_not_found")
)

// 後端種類。
const (
	KindHTTP = "http"
	KindCLI  = "cli"
)

// Selection 是後端選擇的結果。Kind 為 KindHTTP 時 CLI 與 Path 為空。
type Selection struct {
	Provider Provider
	Kind     string
	CLI      string
	Path     string
}

// Resolve 依 LLM_PROVIDER、金鑰與本機 CLI 決定推理後端，是唯一的選擇入口。
//
//	LLM_PROVIDER=http|openai   走 OpenAI-compatible，需要 LLM_API_KEY
//	LLM_PROVIDER=cli           依 omp、claude、codex 順序找第一個可用的本機 CLI
//	LLM_PROVIDER=cli:<name>    只用指定的 CLI，找不到就報錯，不改用別家
//	未設定                     有金鑰走 HTTP，沒有就自動偵測本機 CLI
//
// 只有使用者明確設定 LLM_MODEL 時才會傳給 CLI；沒設就沿用該 CLI 自己的預設模型。
// lookPath 為 nil 時使用 exec.LookPath，測試可注入假的查找函式。
func Resolve(getenv func(string) string, dir string, lookPath func(string) (string, error)) (Selection, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	mode := strings.ToLower(strings.TrimSpace(getenv(ProviderEnv)))
	model := strings.TrimSpace(getenv(ModelEnv))

	switch {
	case mode == "":
		key, err := LoadAPIKey(getenv, dir)
		if err == nil {
			return httpSelection(getenv, key)
		}
		if !errors.Is(err, ErrNoKey) {
			return Selection{}, err
		}
		if sel, ok, err := firstCLI(lookPath, model); ok || err != nil {
			return sel, err
		}
		return Selection{}, ErrNoBackend
	case mode == "http" || mode == "openai":
		key, err := LoadAPIKey(getenv, dir)
		if err != nil {
			return Selection{}, fmt.Errorf("%s=%s：%w", ProviderEnv, mode, err)
		}
		return httpSelection(getenv, key)
	case mode == "cli":
		sel, ok, err := firstCLI(lookPath, model)
		if err != nil || ok {
			return sel, err
		}
		return Selection{}, fmt.Errorf("%s=cli，但在 PATH 上找不到 %s：%w", ProviderEnv, strings.Join(CLINames, "、"), ErrCLINotFound)
	}
	if name, ok := strings.CutPrefix(mode, "cli:"); ok {
		for _, known := range CLINames {
			if name != known {
				continue
			}
			path, err := lookPath(name)
			if err != nil {
				return Selection{}, fmt.Errorf("%s=%s，但在 PATH 上找不到 %s：%w", ProviderEnv, mode, name, ErrCLINotFound)
			}
			return cliSelection(name, path, model)
		}
	}
	// 錯誤訊息刻意不回顯使用者填的值：它可能是貼錯位置的金鑰，診斷輸出只說明欄位名稱與可用選項。
	return Selection{}, ErrInvalidProvider
}

func httpSelection(getenv func(string) string, key string) (Selection, error) {
	baseURL, model := strings.TrimSpace(getenv(BaseURLEnv)), strings.TrimSpace(getenv(ModelEnv))
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if model == "" {
		model = DefaultModel
	}
	c, err := NewOpenAI(OpenAIConfig{BaseURL: baseURL, Model: model, APIKey: key})
	if err != nil {
		return Selection{}, err
	}
	return Selection{Provider: c, Kind: KindHTTP}, nil
}

func firstCLI(lookPath func(string) (string, error), model string) (Selection, bool, error) {
	for _, name := range CLINames {
		if path, err := lookPath(name); err == nil {
			sel, err := cliSelection(name, path, model)
			return sel, err == nil, err
		}
	}
	return Selection{}, false, nil
}

func cliSelection(name, path, model string) (Selection, error) {
	p, err := NewCLI(CLIConfig{Name: name, Path: path, Model: model})
	if err != nil {
		return Selection{}, err
	}
	return Selection{Provider: p, Kind: KindCLI, CLI: name, Path: path}, nil
}

// ErrProvider 是診斷輸出遇到白名單以外的錯誤時的固定類別。
var ErrProvider = errors.New("provider_error")

// safeErrors 是診斷輸出可以印出的錯誤白名單。每一項都是固定字串，不含使用者輸入、路徑或模型輸出。
var safeErrors = []error{
	ErrNoKey, ErrNoBackend, ErrInvalidProvider, ErrCLINotFound, ErrKeyRead, ErrKeyTooLarge,
	ErrInvalidResponse, ErrInvalidURL, ErrTimeout, ErrTransport, ErrInvalidEffort, ErrEncode, ErrInvalidConfig, ErrInvalidRequest,
	ErrCLIInvalidName, ErrCLIInvalidPath, ErrCLITempDir, ErrCLIStart, ErrCLITimeout, ErrCLICanceled, ErrCLIExec, ErrCLIOutput,
}

// SafeCause 把 provider 相關錯誤轉成可以印出的固定字串。只認白名單，其餘一律回 provider_error，
// 永遠不回傳任意 err.Error()：包裝過的錯誤可能夾帶 PathError、使用者輸入或 CLI 輸出。
func SafeCause(err error) string {
	for _, known := range safeErrors {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return ErrProvider.Error()
}
