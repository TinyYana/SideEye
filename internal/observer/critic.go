package observer

import (
	"context"
	"errors"
	"fmt"

	"github.com/TinyYana/SideEye/internal/provider"
)

// CriticVerdict 是 Layer 3 三題是非審核的嚴格輸出。缺任何一題都視為不合法。
type CriticVerdict struct {
	EvidenceSupports *bool `json:"evidence_supports"`
	UserUnaware      *bool `json:"user_unaware"`
	InsightValuable  *bool `json:"insight_valuable"`
}

// CriticDecision 是候選訊號的處置。
type CriticDecision int

const (
	// CriticPass 三題全過，可以依 Stage 2 的 mood 出聲。
	CriticPass CriticDecision = iota
	// CriticDrop 直接吞掉，不改變 mood。
	CriticDrop
	// CriticDowngrade 吞掉氣泡，只留 Lv.1 side_eye 微表情。
	CriticDowngrade
)

// Decide 把三題映射成處置。證據或知情與否不成立時直接丟棄；
// 只有價值不足時降級，保留使用者的注意力而不打斷。
func (v *CriticVerdict) Decide() CriticDecision {
	switch {
	case v == nil || v.EvidenceSupports == nil || v.UserUnaware == nil || v.InsightValuable == nil:
		return CriticDrop
	case !*v.EvidenceSupports || !*v.UserUnaware:
		return CriticDrop
	case !*v.InsightValuable:
		return CriticDowngrade
	default:
		return CriticPass
	}
}

// ParseCritic 嚴格解碼 Critic 輸出；未知欄位、尾隨內容與缺欄位都拒絕。
func ParseCritic(data []byte) (*CriticVerdict, error) {
	var v CriticVerdict
	if err := decode(data, &v); err != nil {
		return nil, err
	}
	if v.EvidenceSupports == nil || v.UserUnaware == nil || v.InsightValuable == nil {
		return nil, errors.New("Critic 輸出缺少三題之一")
	}
	return &v, nil
}

// Critic 是 Layer 3 的模型審核者。
type Critic struct {
	LLM provider.Provider
}

// Review 對候選訊號做一次獨立的對抗式審核。模型或解析失敗都回傳錯誤，由呼叫端吞掉訊號。
func (c *Critic) Review(ctx context.Context, steps []LockedStep, sig *Stage2) (*CriticVerdict, error) {
	if c == nil || c.LLM == nil {
		return nil, errors.New("未設定 Critic 模型")
	}
	resp, err := c.LLM.Complete(ctx, BuildCritic(steps, sig))
	if err != nil {
		return nil, fmt.Errorf("Critic 呼叫失敗：%w", err)
	}
	return ParseCritic([]byte(resp.Text))
}
