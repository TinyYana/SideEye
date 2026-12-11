// Package provider 是審查管線唯一的模型邊界：概念檔位、請求／回應型別、OpenAI-compatible 實作、
// 沿用本機 Agent CLI 的實作，以及後端選擇（Resolve）。
// 金鑰只從呼叫端提供的環境查詢或資料目錄讀取，不寫入任何檔案，也不會出現在錯誤訊息。
package provider

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Effort 是上層唯一需要表達的推理檔位；實際 wire 值由各 provider 的映射決定。
type Effort string

const (
	EffortLow  Effort = "low"
	EffortHigh Effort = "high"
	EffortMax  Effort = "max"
)

// Valid 回報檔位是否為已定義的概念值。
func (e Effort) Valid() bool {
	return e == EffortLow || e == EffortHigh || e == EffortMax
}

// Request 是一次模型呼叫。System 與 User 分開傳，讓不可變前綴維持在 system 與 user 開頭。
type Request struct {
	System string
	User   string
	Effort Effort
	JSON   bool // 要求 JSON 物件輸出
	// Fast 表示這次呼叫寧可快一點：沿用使用者預設大模型的本機 CLI 會把推理檔位降一級，
	// HTTP 後端忽略它。只給會阻塞事件迴圈、而且不是最後一道防線的呼叫用（Stage 2）。
	Fast      bool
	MaxTokens int
}

// TokenUsage 記錄單次模型回應回報的 token 數量；上游未回報時各欄位皆為 0。
type TokenUsage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// Response 是模型輸出的文字。解析與驗證由呼叫端負責。
type Response struct {
	Text         string
	Model        string
	FinishReason string
	Usage        TokenUsage
}

// Provider 是審查管線依賴的最小介面，測試可替換成 httptest 背後的實作。
type Provider interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// EffortValues 把概念檔位映射成供應商實際欄位值。數值刻度由各 provider 自行決定。
type EffortValues map[Effort]any

// Value 回傳檔位對應值；未設定時 false，呼叫端不得送出猜測值。
func (v EffortValues) Value(e Effort) (any, bool) {
	if v == nil {
		return nil, false
	}
	got, ok := v[e]
	return got, ok
}

// DefaultEffortValues 是 OpenAI-compatible 的 reasoning_effort 字串映射。實際可用值仍須向供應商文件核對。
func DefaultEffortValues() EffortValues {
	return EffortValues{EffortLow: "low", EffortHigh: "high", EffortMax: "max"}
}

// NumericEffortValues 給支援數值刻度的第三方 provider 使用；刻度由該 provider 定義。
func NumericEffortValues(low, high, max int) EffortValues {
	return EffortValues{EffortLow: low, EffortHigh: high, EffortMax: max}
}

// 模型設定一律用中性的 LLM_* 變數，端點可換成任何 OpenAI-compatible 服務。
const (
	// APIKeyEnv 是唯一會讀取的金鑰環境變數。
	APIKeyEnv = "LLM_API_KEY"
	// BaseURLEnv 覆寫端點，例如自架或第三方 OpenAI-compatible 服務。
	BaseURLEnv = "LLM_BASE_URL"
	// ModelEnv 覆寫模型名稱。
	ModelEnv = "LLM_MODEL"
	// ProviderEnv 選擇推理後端：http、openai、cli、cli:omp、cli:claude、cli:codex；未設定時自動判斷。
	ProviderEnv = "LLM_PROVIDER"
	// DefaultBaseURL 是預設端點。
	DefaultBaseURL = "https://api.openai.com/v1"
	// DefaultModel 是預設模型；實際可用名稱與參數以供應商文件為準。
	DefaultModel = "gpt-6-luna"
)

// MaxKeyBytes 限制金鑰檔大小，避免誤讀巨大檔案。
const MaxKeyBytes = 4 << 10

// ErrNoKey 表示環境與資料目錄都沒有可用金鑰。
var ErrNoKey = errors.New("未設定模型金鑰（" + APIKeyEnv + " 或 sideeye 資料目錄的 api_key）")

// 金鑰檔的固定診斷類別，不帶路徑或內容。
var (
	ErrKeyRead     = errors.New("api_key_read_error")
	ErrKeyTooLarge = errors.New("api_key_too_large")
)

// LoadAPIKey 先讀環境變數，再讀 dir/api_key。錯誤訊息只提來源，不含金鑰內容。
func LoadAPIKey(getenv func(string) string, dir string) (string, error) {
	if getenv != nil {
		if key := strings.TrimSpace(getenv(APIKeyEnv)); key != "" {
			return key, nil
		}
	}
	if dir == "" {
		return "", ErrNoKey
	}
	path := filepath.Join(dir, "api_key")
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNoKey
		}
		return "", ErrKeyRead // PathError 帶資料目錄路徑，不外傳
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxKeyBytes+1))
	if err != nil {
		return "", ErrKeyRead
	}
	if len(data) > MaxKeyBytes {
		return "", ErrKeyTooLarge
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", ErrNoKey
	}
	return key, nil
}
