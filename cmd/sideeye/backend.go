package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/provider"
)

// lookPath 找本機 Agent CLI；預設補查常見使用者安裝路徑，測試換成假的以避免偵測開發機真實 CLI。
var lookPath = provider.LookupCLI

// backendEnv 讀取 ~/.sideeye/env，回傳「行程環境優先、檔案補洞」的查詢函式與檔案提供的鍵。
// 只有原生 sideeye 會走這裡；公開 Web 殼絕不讀家目錄檔案。
func backendEnv(stderr io.Writer) (getenv func(string) string, fromFile map[string]string) {
	fromFile = config.LoadEnvFile(config.Home(), os.Getenv, stderr)
	return func(key string) string {
		if v := os.Getenv(key); strings.TrimSpace(v) != "" {
			return v
		}
		return fromFile[key]
	}, fromFile
}

// backend 是選定的推理後端與其來源說明（不含任何機密）。
type backend struct {
	provider.Selection
	keyFrom string // 只有 HTTP 後端有值
}

func selectBackend(stderr io.Writer) (backend, error) {
	getenv, fromFile := backendEnv(stderr)
	sel, err := provider.Resolve(getenv, config.Home(), lookPath)
	if err != nil {
		return backend{}, err
	}
	b := backend{Selection: sel}
	if sel.Kind == provider.KindHTTP {
		switch {
		case strings.TrimSpace(os.Getenv(provider.APIKeyEnv)) != "":
			b.keyFrom = "環境變數"
		case fromFile[provider.APIKeyEnv] != "":
			b.keyFrom = "~/.sideeye/env"
		default:
			b.keyFrom = "資料目錄的 api_key"
		}
	}
	return b, nil
}

// summary 是啟動日誌用的一句話。
func (b backend) summary() string {
	if b.Kind == provider.KindCLI {
		return "本機 " + b.CLI + " CLI，沿用它已登入的帳號"
	}
	return "OpenAI-compatible API（金鑰來自" + b.keyFrom + "）"
}

// keyFromPhrase 在 ASCII 路徑前後補空白，中英文之間才好讀。
func (b backend) keyFromPhrase() string {
	if b.keyFrom != "" && b.keyFrom[0] < 0x80 {
		return " " + b.keyFrom + " "
	}
	return b.keyFrom
}

// setupBackendLine 是 `sideeye setup` 的後端回報，只描述，不影響 setup 的結果。
func setupBackendLine(stderr io.Writer) string {
	b, err := selectBackend(stderr)
	switch {
	case err == nil && b.Kind == provider.KindCLI:
		return fmt.Sprintf("推理後端：已偵測到本機 %s CLI，免另填 API Key 即可直接啟動 sideeye。", b.CLI)
	case err == nil:
		return fmt.Sprintf("推理後端：已從%s載入 API Key，可直接啟動 sideeye。", b.keyFromPhrase())
	case errors.Is(err, provider.ErrNoBackend):
		return "推理後端：尚未偵測到本機 Agent CLI，可先登入 omp、claude 或 codex，或在 ~/.sideeye/env 設定 LLM_API_KEY。"
	}
	return fmt.Sprintf("推理後端：設定不可用：%s", causeText("provider", err))
}

// modelStatus 供原生狀態與引導小卡顯示目前生效的審查模型來源，不含任何完整金鑰。
func modelStatus(stderr io.Writer) (ready bool, summary string, customKeyActive bool) {
	getenv, fromFile := backendEnv(stderr)
	if fromFile[provider.APIKeyEnv] != "" {
		customKeyActive = true
	} else if _, err := os.Stat(config.Path("api_key")); err == nil {
		customKeyActive = true
	}
	b, err := selectBackend(stderr)
	if err != nil {
		if errors.Is(err, provider.ErrNoBackend) {
			return false, "尚未設定模型來源", customKeyActive
		}
		return false, "模型設定無效，請檢查金鑰或後端", customKeyActive
	}
	if b.Kind == provider.KindCLI {
		return true, fmt.Sprintf("自動沿用本機 %s（免填金鑰）", b.CLI), customKeyActive
	}
	key, _ := provider.LoadAPIKey(getenv, config.Home())
	masked := config.MaskAPIKey(key)
	if b.keyFrom == "環境變數" {
		if masked != "" {
			return true, fmt.Sprintf("已從環境變數載入 API 金鑰（%s）", masked), customKeyActive
		}
		return true, "已從環境變數載入 API 金鑰", customKeyActive
	}
	if masked != "" {
		return true, fmt.Sprintf("已設定自訂 API 金鑰（%s）", masked), true
	}
	return true, "已設定自訂 API 金鑰", true
}

// causeText 把審查失敗原因轉成可印出的一句話，只認固定診斷碼白名單：Stage 1 解析、Stage 2 解析與 Critic 的類別，
// 以及 provider 套件的固定類別。其餘任何錯誤（包括含路徑、使用者輸入或模型輸出的）一律落到 provider_error，
// 不直接印出 err.Error()。
func causeText(dropped string, err error) string {
	switch {
	case errors.Is(err, pipeline.ErrStage1Parse):
		return pipeline.ErrStage1Parse.Error()
	case dropped == "parse":
		return "stage2_parse_failed"
	case dropped == "critic":
		return "critic_failed"
	}
	return provider.SafeCause(err)
}
