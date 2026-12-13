package pipeline

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

type captureProvider struct {
	calls      atomic.Int32
	lastPrompt string
}

func (c *captureProvider) Complete(_ context.Context, req provider.Request) (provider.Response, error) {
	c.calls.Add(1)
	c.lastPrompt = req.User
	return provider.Response{Text: `{"high_risk":false,"watchlist":[]}`}, nil
}

func TestPipelineHotReloadLLMAndDefaultPreferences(t *testing.T) {
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p, err := New(Config{Store: store})
	if err != nil {
		t.Fatal(err)
	}

	// 無 LLM 時提交提問不應呼叫模型
	if _, err := p.Handle(context.Background(), protocol.Event{
		Source: "codex", SessionID: "s-hot", Type: protocol.EventPromptSubmit, Prompt: "先幫我看看",
	}); err != nil {
		t.Fatal(err)
	}

	// 熱重載新 LLM 與新偏好（套用到既有與新會話）
	prov := &captureProvider{}
	p.SetLLM(prov)
	p.SetDefaultPreferences(observer.Preferences{Sensitivity: observer.SensitivityHigh, Voice: "gremlin"})

	if _, err := p.Handle(context.Background(), protocol.Event{
		Source: "codex", SessionID: "s-hot", Type: protocol.EventPromptSubmit, Prompt: "請開始修改",
	}); err != nil {
		t.Fatal(err)
	}
	if prov.calls.Load() != 1 {
		t.Fatalf("熱重載 LLM 後應立即被呼叫：calls=%d", prov.calls.Load())
	}
	if !strings.Contains(prov.lastPrompt, "VOICE: gremlin") || !strings.Contains(prov.lastPrompt, "INTERVENTION: proactive") {
		t.Errorf("SetDefaultPreferences 未同步套用到既有會話：%s", prov.lastPrompt)
	}
}
