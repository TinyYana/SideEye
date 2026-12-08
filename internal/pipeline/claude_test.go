package pipeline

import (
	"strings"
	"testing"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/protocol"
)

const (
	claudePrompt    = `{"type":"user","timestamp":"2026-01-05T09:00:00Z","message":{"role":"user","content":"Run the ledger tests."}}`
	claudeToolUse   = `{"type":"assistant","timestamp":"2026-01-05T09:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./internal/ledger"}}]}}`
	claudeToolError = `{"type":"user","timestamp":"2026-01-05T09:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"panic: assignment to entry in nil map"}]}}`
	claudeSidechain = `{"type":"assistant","isSidechain":true,"timestamp":"2026-01-05T09:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"subagent noise"}]}}`
)

func TestPipelineClaudeNormalizesAuditSteps(t *testing.T) {
	fake := newFakeLLM(t)
	p, store := newTestPipeline(t, fake, 100)
	path := writeTranscript(t,
		`{"type":"summary","summary":"old session","leafUuid":"u"}`,
		claudePrompt, claudeSidechain, claudeToolUse, claudeToolError,
	)
	res := handle(t, p, event("claude", "c1", protocol.EventSessionStart, path, "/repo"))
	if res.Steps != 3 {
		t.Fatalf("steps = %d，sidechain 與 summary 不應推進步數", res.Steps)
	}
	steps, err := store.Steps(testCtx(t), "c1")
	if err != nil {
		t.Fatal(err)
	}
	wantKinds := []adapter.Kind{adapter.KindMessage, adapter.KindToolCall, adapter.KindToolResult}
	for i, kind := range wantKinds {
		if steps[i].Kind != kind {
			t.Errorf("step %d kind = %s，預期 %s", i+1, steps[i].Kind, kind)
		}
	}
	for i, want := range []string{
		"[STEP 1] Developer requested: Run the ledger tests.",
		`[STEP 2] MainAgent ran Bash: {"command":"go test ./internal/ledger"}`,
		"[STEP 3] Tool result: [tool_error] panic: assignment to entry in nil map",
	} {
		if !strings.HasPrefix(steps[i].Rendered, want) {
			t.Errorf("rendered[%d] = %q，預期前綴 %q", i, steps[i].Rendered, want)
		}
	}
}

// 主 transcript 穿插 sidechain 列時，前景 session 不能因此被整個忽略。
func TestPipelineClaudeSidechainDoesNotBlindSession(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 100)
	path := writeTranscript(t, claudePrompt, claudeSidechain)
	handle(t, p, event("claude", "c1", protocol.EventSessionStart, path, "/repo"))
	appendTranscript(t, path, claudeSidechain, claudeToolUse)
	res := handle(t, p, event("claude", "c1", protocol.EventToolStep, path, ""))
	if res.Steps != 2 {
		t.Fatalf("steps = %d，主列仍需持續被審查", res.Steps)
	}
}

func TestPipelineClaudeExplicitIncludeKeepsSidechain(t *testing.T) {
	fake := newFakeLLM(t)
	p, _ := newTestPipeline(t, fake, 100)
	p.cfg.Getenv = func(name string) string {
		if name == "SIDEEYE_IGNORE" {
			return "0"
		}
		return ""
	}
	path := writeTranscript(t, claudePrompt, claudeSidechain)
	res := handle(t, p, event("claude", "c1", protocol.EventSessionStart, path, "/repo"))
	if res.Steps != 2 {
		t.Fatalf("SIDEEYE_IGNORE=0 應納入 sidechain，steps = %d", res.Steps)
	}
}
