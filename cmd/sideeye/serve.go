package main

import (
	"context"
	"flag"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/provider"
)

// 預設模型端點。名稱與參數尚未向官方文件逐項核對，可用環境變數覆寫；測試不連外。
const (
	defaultLLMBaseURL = "https://api.deepseek.com/v1"
	defaultLLMModel   = "deepseek-v4.1-flash"
)

// serve 是 `sideeye serve`：預設無 GUI 的常駐實例，M1 過渡時期的入口。加 --pet 就與裸 `sideeye` 相同。
func serve(args []string, stderr io.Writer) int {
	return resident("serve", false, args, stderr)
}

// desktop 是裸 `sideeye`：預設啟動桌寵，--no-gui 退回純伺服器。
func desktop(args []string, stderr io.Writer) int {
	return resident("sideeye", true, args, stderr)
}

func resident(name string, defaultGUI bool, args []string, stderr io.Writer) int {
	o, code := parseResident(name, defaultGUI, args, stderr)
	if code != 0 {
		return code
	}
	if o.gui {
		// mygo 自己處理 SIGINT 與 SIGTERM（等同 Quit），Run 必須佔用 main goroutine。
		return residentRun(context.Background(), o, stderr)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return residentRun(ctx, o, stderr)
}

// modelFromEnv 只在金鑰存在時建立 provider；金鑰本身不寫入任何輸出。
func modelFromEnv() (provider.Provider, error) {
	key, err := provider.LoadAPIKey(os.Getenv, config.Home())
	if err != nil {
		return nil, err
	}
	return provider.NewOpenAI(provider.OpenAIConfig{
		BaseURL: envOr("SIDEEYE_LLM_BASE_URL", defaultLLMBaseURL),
		Model:   envOr("SIDEEYE_LLM_MODEL", defaultLLMModel),
		APIKey:  key,
	})
}

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// newFlagSet 讓子命令共用一致的錯誤輸出設定；呼叫端只處理回傳錯誤。
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}
