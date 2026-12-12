package protocol

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/jsonx"
)

const (
	// TUIStatePath 回傳本機桌寵即時狀態與 Go 端統一渲染好的半塊字符 ANSI 行陣列（GET，需 Bearer Token）。
	TUIStatePath = "/v1/tui-state"
	// FeedbackPath 接受終端 Widget 或 sideeye tui 的回饋動作並寫入 SQLite 帳本（POST，需 Bearer Token）。
	FeedbackPath = "/v1/feedback"
	// MaxFeedbackBytes 限制單次回饋請求大小。
	MaxFeedbackBytes = 4 << 10
)

// BubbleState 描述目前桌寵氣泡的類型、文字與到期時間。
type BubbleState struct {
	Kind      string     `json:"kind"` // ""、"notice"、"murmur" 或 "alert"
	Text      string     `json:"text,omitempty"`
	Tag       string     `json:"tag,omitempty"`
	Severity  string     `json:"severity,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// FindingEvidence 是待處理訊號附帶的逐字證據摘要。
type FindingEvidence struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Quote string `json:"quote"`
}

// FindingSummary 是目前待決的風險訊號摘要，供 OMP /sideeye 與 sideeye tui 展開證據卡並送出回饋。
type FindingSummary struct {
	ID           string            `json:"id"`
	SessionID    string            `json:"session_id"`
	TopicKey     string            `json:"topic_key"`
	Tag          string            `json:"tag"`
	Attribution  string            `json:"attribution"`
	Severity     string            `json:"severity"`
	Mood         string            `json:"mood"`
	HookLine     string            `json:"hook_line"`
	Title        string            `json:"title"`
	ExplainMD    string            `json:"explain_md"`
	VerifyAction string            `json:"verify_action,omitempty"`
	Evidence     []FindingEvidence `json:"evidence,omitempty"`
}

// TUIState 是 GET /v1/tui-state 的即時狀態快照。
// Lines 由 Go internal/tui 直接渲染，確保 OMP Widget 與 sideeye tui 畫面完全同源一致。
type TUIState struct {
	Rev     uint64          `json:"rev"`
	Mood    string          `json:"mood"`
	Frame   string          `json:"frame"`
	Working bool            `json:"working"`
	Bubble  BubbleState     `json:"bubble"`
	Finding *FindingSummary `json:"finding,omitempty"`
	Lines   []string        `json:"lines"`
	Compact bool            `json:"compact"`
}

// FeedbackRequest 是 POST /v1/feedback 的請求本文。
type FeedbackRequest struct {
	FindingID string `json:"finding_id"`
	Action    string `json:"action"` // "archive"、"dismiss"、"knew_this" 或 "false_positive"
}

// Validate 檢查回饋請求欄位與合法動作。
func (f FeedbackRequest) Validate() error {
	if strings.TrimSpace(f.FindingID) == "" {
		return errors.New("finding_id 不可為空")
	}
	switch f.Action {
	case "archive", "dismiss", "knew_this", "false_positive":
		return nil
	default:
		return fmt.Errorf("action %q 不合法", f.Action)
	}
}

// ParseFeedback 以嚴格 JSON schema 解析並驗證回饋請求。
func ParseFeedback(r io.Reader) (FeedbackRequest, error) {
	var req FeedbackRequest
	if err := jsonx.DecodeOne(r, MaxFeedbackBytes, &req); err != nil {
		return FeedbackRequest{}, fmt.Errorf("回饋 JSON 不合法：%w", err)
	}
	return req, req.Validate()
}
