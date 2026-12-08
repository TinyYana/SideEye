package web

import (
	"context"
	"sync"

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

func stageUpperBoundUSD(promptBytes, maxTokens int) float64 {
	p := max(promptBytes, 256)
	c := max(maxTokens, 256)
	cost := (float64(p)*safePromptUSDPerMillionTokens +
		float64(c)*safeCompletionUSDPerMillionTokens) / 1_000_000.0
	if cost < fallbackMinCallCostUSD {
		cost = fallbackMinCallCostUSD
	}
	return cost
}

// TurnCostUpperBoundUSD 估算單輪自由對話或補修在所有潛在階段（主代理＋Stage 1＋Stage 2＋Critic）下的成本上界，
// 供發送上游請求前做原子預留扣額，避免併發超賣穿透活動總預算。
func TurnCostUpperBoundUSD(agentMaxTokens, maxInputRunes, userMsgBytes int, observe bool) float64 {
	if agentMaxTokens <= 0 {
		agentMaxTokens = DefaultAgentMaxTokens
	}
	if maxInputRunes <= 0 {
		maxInputRunes = DefaultMaxInputRunes
	}
	boundedInput := min(max(userMsgBytes, 256), maxInputRunes*4+256)
	agentCost := stageUpperBoundUSD(4096+boundedInput, agentMaxTokens)
	if !observe {
		return agentCost
	}
	// 觀察者啟用時，最壞情況會依序呼叫 Stage 1 (512)、Stage 2 (1024)、Critic (256)。
	stage1Cost := stageUpperBoundUSD(4096+boundedInput, 512)
	stage2Cost := stageUpperBoundUSD(4096+boundedInput, 1024)
	criticCost := stageUpperBoundUSD(4096+boundedInput, 256)
	return roundUSD(agentCost + stage1Cost + stage2Cost + criticCost)
}

type turnMeterContextKey struct{}

// turnMeter 追蹤單一進行中回合內每次 LLM 呼叫的累計花費與未回傳 usage 的錯誤狀態。
type turnMeter struct {
	mu           sync.Mutex
	calls        int
	spentUSD     float64
	unmeteredErr bool
}

func withTurnMeter(ctx context.Context, m *turnMeter) context.Context {
	if m == nil {
		return ctx
	}
	return context.WithValue(ctx, turnMeterContextKey{}, m)
}

func turnMeterFromContext(ctx context.Context) *turnMeter {
	if ctx == nil {
		return nil
	}
	m, _ := ctx.Value(turnMeterContextKey{}).(*turnMeter)
	return m
}

func (m *turnMeter) record(cost float64, unmeteredErr bool) {
	m.mu.Lock()
	m.calls++
	if cost > 0 {
		m.spentUSD += cost
	}
	if unmeteredErr {
		m.unmeteredErr = true
	}
	m.mu.Unlock()
}

func (m *turnMeter) snapshot() (calls int, spentUSD float64, unmeteredErr bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls, m.spentUSD, m.unmeteredErr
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
	cost := EstimateCallCostUSD(req, resp)
	hasUsage := resp.Usage.PromptTokens > 0 || resp.Usage.CompletionTokens > 0 || resp.Usage.TotalTokens > 0
	unmeteredErr := err != nil && !hasUsage
	if meter := turnMeterFromContext(ctx); meter != nil {
		meter.record(cost, unmeteredErr)
	} else {
		// 非經 runLiveTurn 的直接呼叫仍保底即時入帳
		m.limiter.RecordSpend(cost)
	}
	return resp, err
}
