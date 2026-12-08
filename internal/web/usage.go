package web

import (
	"context"

	"github.com/TinyYana/SideEye/internal/provider"
)

const (
	// 保守估價單價（USD / 1M tokens）：刻意高於一般 Flash 模型定價，避免低估實際開銷。
	safePromptUSDPerMillionTokens     = 1.00
	safeCompletionUSDPerMillionTokens = 3.00
	// 當上游回應未帶 usage tokens 時，單次呼叫的最低保守記帳金額（USD）。
	fallbackMinCallCostUSD = 0.002
)

// EstimateCallCostUSD 依實測 usage tokens 計算單次模型呼叫花費；
// 若回應未附帶 token 欄位，改以請求與 MaxTokens 上限做保守估算，防止漏記。
func EstimateCallCostUSD(req provider.Request, resp provider.Response) float64 {
	u := resp.Usage
	if u.PromptTokens > 0 || u.CompletionTokens > 0 {
		prompt := max(u.PromptTokens, 0)
		completion := max(u.CompletionTokens, 0)
		return (float64(prompt)*safePromptUSDPerMillionTokens +
			float64(completion)*safeCompletionUSDPerMillionTokens) / 1_000_000.0
	}
	if u.TotalTokens > 0 {
		return float64(u.TotalTokens) * safeCompletionUSDPerMillionTokens / 1_000_000.0
	}

	estPrompt := max(len(req.System)+len(req.User), 256)
	estCompletion := max(len(resp.Text), max(req.MaxTokens, 256))
	cost := (float64(estPrompt)*safePromptUSDPerMillionTokens +
		float64(estCompletion)*safeCompletionUSDPerMillionTokens) / 1_000_000.0
	if cost < fallbackMinCallCostUSD {
		cost = fallbackMinCallCostUSD
	}
	return cost
}

type meteredProvider struct {
	inner   provider.Provider
	limiter *DailyLimiter
}

func newMeteredProvider(inner provider.Provider, limiter *DailyLimiter) provider.Provider {
	if inner == nil || limiter == nil {
		return inner
	}
	return &meteredProvider{inner: inner, limiter: limiter}
}

func (m *meteredProvider) Complete(ctx context.Context, req provider.Request) (provider.Response, error) {
	resp, err := m.inner.Complete(ctx, req)
	if err != nil {
		return resp, err
	}
	m.limiter.RecordSpend(EstimateCallCostUSD(req, resp))
	return resp, nil
}
