package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/server"
)

// 預設模型端點。名稱與參數尚未向官方文件逐項核對，可用環境變數覆寫；測試不連外。
const (
	defaultLLMBaseURL = "https://api.deepseek.com/v1"
	defaultLLMModel   = "deepseek-v4.1-flash"
)

// serve 啟動 M1 的無 GUI 常駐實例；GUI 接上同一台伺服器後可移除這個過渡子命令。
func serve(args []string, stderr io.Writer) int {
	fs := newFlagSet("serve")
	runtimePath := fs.String("runtime", config.RuntimePath(), "runtime.json 路徑")
	socket := fs.String("socket", "", "改用 UDS 路徑（預設綁 127.0.0.1 隨機埠）")
	dbPath := fs.String("db", config.Path("sideeye.db"), "SQLite 資料庫路徑")
	reviewEvery := fs.Int64("review-every", pipeline.DefaultReviewEvery, "Stage 2 每幾步審查一次")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	store, err := audit.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye serve: 開啟資料庫：%v\n", err)
		return 1
	}
	defer store.Close()

	cfgFile, err := config.Load(config.Path("config.toml"))
	if err != nil {
		fmt.Fprintf(stderr, "sideeye serve: 設定檔不合法，只套用預設值：%v\n", err)
		cfgFile = config.File{}
	}
	var llm provider.Provider
	model, err := modelFromEnv()
	if err != nil {
		if errors.Is(err, provider.ErrNoKey) {
			fmt.Fprintf(stderr, "sideeye serve: 未設定模型金鑰，只記錄稽核日誌（%s 或資料目錄的 api_key）\n", provider.APIKeyEnv)
		} else {
			fmt.Fprintf(stderr, "sideeye serve: 模型設定不可用，只記錄稽核日誌：%v\n", err)
		}
	} else {
		llm = model
	}
	p, err := pipeline.New(pipeline.Config{
		Store:       store,
		LLM:         llm,
		ReviewEvery: *reviewEvery,
		Filter:      protocol.BackgroundFilter{IgnoreEnv: cfgFile.Filter.IgnoreEnv},
	})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye serve: %v\n", err)
		return 1
	}
	s, err := server.Start(server.Options{RuntimePath: *runtimePath, SocketPath: *socket})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye serve: %v\n", err)
		return 1
	}
	defer s.Close()
	rt := s.Runtime()
	fmt.Fprintf(stderr, "sideeye serve: 監聽 %s，runtime.json=%s\n", rt.Addr, *runtimePath)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-s.Events():
				if _, err := p.Handle(ctx, ev); err != nil {
					fmt.Fprintf(stderr, "sideeye serve: 處理事件失敗：%v\n", err)
				}
			}
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	<-sig
	cancel()
	s.Close()
	<-done
	return 0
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
