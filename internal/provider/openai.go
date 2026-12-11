package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// OpenAIConfig 是 OpenAI-compatible 端點的設定。測試一律指向 httptest.Server。
type OpenAIConfig struct {
	BaseURL          string
	Model            string
	APIKey           string
	EffortField      string
	EffortValues     EffortValues
	HTTPClient       *http.Client
	MaxResponseBytes int64
}

// Client 是 OpenAI-compatible Chat Completions 實作。
type Client struct {
	endpoint    string
	model       string
	key         string
	effortField string
	efforts     EffortValues
	http        *http.Client
	maxResponse int64
	// openCodeSessionID 只在 opencode.ai 上游使用，其他端點為空字串。
	openCodeSessionID string
}

// 診斷類別：錯誤訊息只含這些固定字串，不含端點網址、狀態行或任何對方回的內容。
var (
	ErrInvalidURL = errors.New("http_invalid_url")
	ErrTimeout    = errors.New("http_timeout")
	ErrTransport  = errors.New("http_transport_error")
	// ErrInvalidEffort 表示推理檔位不合法或沒有對應值；ErrEncode 表示請求本文無法編碼成 JSON。
	// 兩者都不回顯呼叫端或設定給的任何值。
	ErrInvalidEffort = errors.New("http_invalid_effort")
	ErrEncode        = errors.New("http_encode_error")
	// ErrInvalidConfig 與 ErrInvalidRequest 是兩種後端共用的輸入錯誤，同樣只回固定類別。
	ErrInvalidConfig  = errors.New("provider_invalid_config")
	ErrInvalidRequest = errors.New("provider_invalid_request")
)

// classifyTransport 把 http.Client.Do 的錯誤歸到固定類別。
func classifyTransport(err error) error {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return ErrTimeout
	case errors.Is(err, context.Canceled):
		return context.Canceled
	}
	// 網址本身有問題（例如少了 scheme 或 host）時，http.Client 會在送出前就失敗。
	var ue *url.Error
	if errors.As(err, &ue) {
		if msg := ue.Err.Error(); strings.Contains(msg, "unsupported protocol scheme") || strings.Contains(msg, "no Host in request URL") {
			return ErrInvalidURL
		}
	}
	return ErrTransport
}

// ErrInvalidResponse 表示模型服務回了 HTTP 200，但內容不是合法 JSON。訊息是固定的診斷類別，不含任何回覆內容。
var ErrInvalidResponse = errors.New("http_invalid_response")

// DefaultMaxResponseBytes 限制模型回應大小；超過視為失敗而不是截斷後硬解析。
const DefaultMaxResponseBytes = 1 << 20

// NewOpenAI 建立 client。金鑰為空直接拒絕，避免對外送出不帶認證的請求。
func NewOpenAI(cfg OpenAIConfig) (*Client, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" || strings.TrimSpace(cfg.Model) == "" || cfg.APIKey == "" {
		return nil, ErrInvalidConfig
	}
	endpoint := strings.TrimRight(cfg.BaseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}
	field := cfg.EffortField
	if field == "" {
		field = "reasoning_effort"
	}
	efforts := cfg.EffortValues
	if efforts == nil {
		efforts = DefaultEffortValues()
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 120 * time.Second}
	}
	maxResponse := cfg.MaxResponseBytes
	if maxResponse <= 0 {
		maxResponse = DefaultMaxResponseBytes
	}
	openCodeSessionID := ""
	if IsOpenCodeBaseURL(cfg.BaseURL) {
		openCodeSessionID = NewSessionID()
	}
	return &Client{
		endpoint: endpoint, model: cfg.Model, key: cfg.APIKey,
		effortField: field, efforts: efforts, http: httpClient, maxResponse: maxResponse,
		openCodeSessionID: openCodeSessionID,
	}, nil
}

// Complete 呼叫 chat/completions。錯誤只帶狀態碼與類別，不帶金鑰或回應本文。
func (c *Client) Complete(ctx context.Context, req Request) (Response, error) {
	if strings.TrimSpace(req.User) == "" {
		return Response{}, ErrInvalidRequest
	}
	payload := map[string]any{
		"model":    c.model,
		"stream":   false,
		"messages": []map[string]string{{"role": "system", "content": req.System}, {"role": "user", "content": req.User}},
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	}
	if req.Effort != "" {
		if !req.Effort.Valid() {
			return Response{}, ErrInvalidEffort
		}
		value, ok := c.efforts.Value(req.Effort)
		if !ok {
			return Response{}, ErrInvalidEffort
		}
		payload[c.effortField] = value
	}
	if req.JSON {
		payload["response_format"] = map[string]string{"type": "json_object"}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Response{}, ErrEncode // 編碼錯誤會帶出型別或欄位細節，只報固定類別
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return Response{}, fmt.Errorf("建立模型請求失敗（%w）", ErrInvalidURL)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.key)
	if c.openCodeSessionID != "" {
		httpReq.Header.Set(OpenCodeSessionHeader, c.openCodeSessionID)
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		// 底層錯誤會帶出端點網址或對方回的畸形狀態行，一律只報固定類別。
		return Response{}, fmt.Errorf("模型呼叫失敗（%w）", classifyTransport(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxResponse+1))
	if err != nil {
		// 讀本文的錯誤（例如畸形的 chunk 或 trailer）會回顯對方送來的原字串，一律只報固定類別。
		return Response{}, fmt.Errorf("讀取模型回應失敗（%w）", classifyTransport(err))
	}
	if int64(len(data)) > c.maxResponse {
		return Response{}, fmt.Errorf("模型回應超過上限 %d bytes", c.maxResponse)
	}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	jsonErr := json.Unmarshal(data, &out)
	usage := TokenUsage{
		PromptTokens:     out.Usage.PromptTokens,
		CompletionTokens: out.Usage.CompletionTokens,
		TotalTokens:      out.Usage.TotalTokens,
	}
	if resp.StatusCode != http.StatusOK {
		if jsonErr == nil && (usage.PromptTokens > 0 || usage.CompletionTokens > 0 || usage.TotalTokens > 0) {
			return Response{Model: out.Model, Usage: usage}, fmt.Errorf("模型服務回傳 HTTP %d", resp.StatusCode)
		}
		return Response{}, fmt.Errorf("模型服務回傳 HTTP %d", resp.StatusCode)
	}
	if jsonErr != nil {
		// json 的錯誤訊息會帶出回覆裡的字元，一律只報類別。
		return Response{}, ErrInvalidResponse
	}
	if len(out.Choices) == 0 || out.Choices[0].Message.Content == "" {
		return Response{Model: out.Model, Usage: usage}, errors.New("模型回應沒有內容")
	}
	return Response{
		Text:         out.Choices[0].Message.Content,
		Model:        out.Model,
		FinishReason: out.Choices[0].FinishReason,
		Usage:        usage,
	}, nil
}

var (
	urlUserInfo = regexp.MustCompile(`(?i)(https?://)[^/@\s]+@`)
	// 查詢字串整段換成 redacted；結尾的引號與冒號由 redactQuery 保留，避免錯誤訊息黏成不可讀的字串。
	urlQuery  = regexp.MustCompile(`(?i)(https?://[^\s?#]+)\?[^\s#]+`)
	urlInText = regexp.MustCompile(`(?i)https?://[^\s"'<>()\[\],;]+`)
	// 常見 API 路徑型金鑰：/<key|keys|token|...>/<secret>，或像憑證的單一路徑段。
	credentialSegment = regexp.MustCompile(`(?i)^(?:sk|pk|rk|ghp|gho|ghs|github_pat|xox[a-z]|key|tok|secret)[-_].{4,}$`)
	// Telegram 的 bot token 是單一路徑段 bot<digits>:<token>。
	telegramBotSegment = regexp.MustCompile(`(?i)^bot[0-9]{4,}:[A-Za-z0-9_-]{8,}$`)
	opaqueSegment      = regexp.MustCompile(`^[A-Za-z0-9_-]{24,}$`)
)

const redactedSegment = "redacted"

var secretPathNames = map[string]bool{
	"key": true, "keys": true, "token": true, "tokens": true,
	"secret": true, "secrets": true, "apikey": true, "api-key": true,
	"api_key": true, "credential": true, "credentials": true,
	"authorization": true, "auth": true, "bearer": true,
	"access_token": true, "access-token": true,
}

// redactPathSegments 遮蔽路徑中的金鑰片段，其餘 host 與一般路徑保持可讀。
// 例如 /v1/keys/<secret>/usage 只換掉 <secret>，/v1/chat/completions 不變。
func redactPathSegments(p string) string {
	if p == "" || p == "/" {
		return p
	}
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		if i > 0 && secretPathNames[strings.ToLower(segs[i-1])] {
			segs[i] = redactedSegment
			continue
		}
		if looksSecretSegment(seg) {
			segs[i] = redactedSegment
		}
	}
	return strings.Join(segs, "/")
}

// looksSecretSegment 只認明顯的憑證形狀：已知前綴，或同時有字母與數字的長不透明字串。
// 一般檔名與 API 版本路徑不會命中。
func looksSecretSegment(seg string) bool {
	if seg == "" || seg == redactedSegment {
		return false
	}
	if credentialSegment.MatchString(seg) || telegramBotSegment.MatchString(seg) {
		return true
	}
	if !opaqueSegment.MatchString(seg) {
		return false
	}
	var digit, alpha bool
	for _, r := range seg {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			alpha = true
		}
	}
	return digit && alpha
}

// safeEndpoint 移除 URL 的 userinfo、query、fragment 與路徑型金鑰，避免錯誤訊息帶出憑證或 token。
func safeEndpoint(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "模型端點"
	}
	u.User = nil
	u.Path = redactPathSegments(u.Path)
	u.RawPath = ""
	if u.RawQuery != "" {
		u.RawQuery = "redacted"
	}
	u.Fragment = ""
	return u.String()
}

// redactEndpointText 清掉任意錯誤字串中的 URL userinfo、query 與路徑型金鑰。
func redactEndpointText(s string) string {
	s = urlUserInfo.ReplaceAllString(s, "$1")
	s = urlQuery.ReplaceAllStringFunc(s, redactQuery)
	return urlInText.ReplaceAllStringFunc(s, redactURLPath)
}

// redactQuery 只換掉查詢字串，保留結尾標點，讓 `Get "https://…?redacted": dial tcp`
// 這類錯誤訊息仍然可讀。
func redactQuery(match string) string {
	base, suffix := splitTrailingPunctuation(match)
	q := strings.IndexByte(base, '?')
	if q < 0 {
		return match
	}
	return base[:q] + "?redacted" + suffix
}

func splitTrailingPunctuation(s string) (string, string) {
	end := len(s)
	for end > 0 {
		switch s[end-1] {
		case '"', '\'', ':':
			end--
		default:
			return s[:end], s[end:]
		}
	}
	return s[:end], s[end:]
}

func redactURLPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Path = redactPathSegments(u.Path)
	u.RawPath = ""
	return u.String()
}

func safeCause(err error) string {
	if err == nil {
		return ""
	}
	return redactEndpointText(err.Error())
}
