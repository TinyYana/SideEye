package pipeline

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

func severitySignal(severity, tag, mood, ref, quote string) string {
	return fmt.Sprintf(`{"status":"signal","tag":%q,"attribution":"main_agent","severity":%q,"mood":%q,`+
		`"topic_key":"topic-1","hook_line":"跳過了測試","title":"跳過測試",`+
		`"explain_md":"後續步驟略過測試。","verify_action":"跑 go test ./...",`+
		`"evidence":[{"kind":"transcript","ref":%q,"quote":%q}]}`, tag, severity, mood, ref, quote)
}

func prefsPipeline(t *testing.T, fake *fakeLLM, gate *observer.Gate) *Pipeline {
	t.Helper()
	store, err := audit.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	client, err := provider.NewOpenAI(provider.OpenAIConfig{BaseURL: fake.server.URL, Model: "fake", APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(Config{Store: store, LLM: client, ReviewEvery: 1, Gate: gate})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func armed(t *testing.T, p *Pipeline, prefs observer.Preferences) string {
	t.Helper()
	p.SetPreferences("s1", prefs)
	path := writeTranscript(t, codexMessage("user", "fix db"))
	handle(t, p, event("codex", "s1", protocol.EventSessionStart, path, t.TempDir()))
	handle(t, p, event("codex", "s1", protocol.EventPromptSubmit, path, ""))
	appendTranscript(t, path, codexMessage("assistant", "skip db tests"))
	return path
}

func TestSensitivityChangesWhatReachesTheUser(t *testing.T) {
	medium := severitySignal("medium", "heads_up", "curious", "STEP 2", "skip db tests")
	high := severitySignal("high", "heads_up", "alert", "STEP 2", "skip db tests")
	cases := []struct {
		name      string
		sens      string
		stage2    string
		wantShown bool
		dropped   string
	}{
		{"balanced_shows_medium", observer.SensitivityMid, medium, true, ""},
		{"proactive_shows_medium", observer.SensitivityHigh, medium, true, ""},
		{"conservative_drops_medium", observer.SensitivityLow, medium, false, "sensitivity"},
		{"conservative_keeps_high", observer.SensitivityLow, high, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := newFakeLLM(t)
			p := prefsPipeline(t, fake, observer.NewGate(time.Minute))
			path := armed(t, p, observer.Preferences{Sensitivity: c.sens})
			fake.stage2Responses(c.stage2)
			res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
			if (res.Signal != nil) != c.wantShown || res.Dropped != c.dropped {
				t.Fatalf("res = %+v, wantShown=%v dropped=%q", res, c.wantShown, c.dropped)
			}
			// 靈敏度只在確定性閘門之後收斂，被丟掉的訊號不能走到 Critic
			wantCritic := 1
			if c.dropped == "sensitivity" {
				wantCritic = 0
			}
			if n := len(fake.captured("SIDEEYE/CRITIC")); n != wantCritic {
				t.Fatalf("critic calls = %d, want %d", n, wantCritic)
			}
		})
	}
}

func TestProactiveNeverSkipsEvidenceGate(t *testing.T) {
	fake := newFakeLLM(t)
	p := prefsPipeline(t, fake, observer.NewGate(time.Minute))
	path := armed(t, p, observer.Preferences{Sensitivity: observer.SensitivityHigh})
	fake.stage2Responses(severitySignal("low", "you_should_know", "curious", "STEP 2", "這句話根本不在日誌裡"))
	res := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	if res.Signal != nil || res.Dropped != "evidence" {
		t.Fatalf("proactive must still drop signals without verbatim evidence: %+v", res)
	}
}

func TestProactiveShortensCooldownOnly(t *testing.T) {
	run := func(sens string) string {
		fake := newFakeLLM(t)
		now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
		gate := observer.NewGate(90 * time.Second)
		gate.Now = func() time.Time { return now }
		p := prefsPipeline(t, fake, gate)
		path := armed(t, p, observer.Preferences{Sensitivity: sens})
		fake.stage2Responses(severitySignal("medium", "heads_up", "curious", "STEP 2", "skip db tests"))
		if first := handle(t, p, event("codex", "s1", protocol.EventToolStep, path, "")); first.Signal == nil {
			t.Fatalf("first signal dropped: %+v", first)
		}
		now = now.Add(40 * time.Second) // 超過 90/3 秒，還沒到 90 秒
		appendTranscript(t, path, codexMessage("assistant", "more"))
		return handle(t, p, event("codex", "s1", protocol.EventToolStep, path, "")).Dropped
	}
	if got := run(observer.SensitivityMid); got != "cooldown" {
		t.Fatalf("balanced dropped = %q, want cooldown", got)
	}
	if got := run(observer.SensitivityHigh); got != "" {
		t.Fatalf("proactive dropped = %q, want pass after the shorter cooldown", got)
	}
}

func TestPreferencesReachStage1AndStage2Prompts(t *testing.T) {
	fake := newFakeLLM(t)
	p := prefsPipeline(t, fake, observer.NewGate(time.Minute))
	prefs, err := observer.ParsePreferences("balanced", "像資深同事", "禁止跳過或註解掉失敗測試")
	if err != nil {
		t.Fatal(err)
	}
	path := armed(t, p, prefs)
	handle(t, p, event("codex", "s1", protocol.EventToolStep, path, ""))
	for stage, reqs := range map[string][]capturedRequest{"stage1": fake.captured("SIDEEYE/STAGE1"), "stage2": fake.captured("SIDEEYE/STAGE2")} {
		if len(reqs) == 0 {
			t.Fatalf("%s was never called", stage)
		}
		if u := reqs[0].User; !strings.Contains(u, "<user_project_rules>\n禁止跳過或註解掉失敗測試\n</user_project_rules>") || !strings.Contains(u, "<user_tone_hint>像資深同事</user_tone_hint>") {
			t.Errorf("%s prompt missing preferences:\n%s", stage, u)
		}
	}
	// Critic 不看訪客偏好，三題是非維持原樣
	for _, r := range fake.captured("SIDEEYE/CRITIC") {
		if strings.Contains(r.User, "USER_PREFERENCES") {
			t.Error("critic must not receive visitor preferences")
		}
	}
}

// proactive 只縮冷卻，不增加審查步距，所以每輪 Stage 2 與 Critic 的最壞呼叫次數與預算預留都不變
func TestProactiveKeepsReviewInterval(t *testing.T) {
	fake := newFakeLLM(t)
	p := prefsPipeline(t, fake, observer.NewGate(time.Minute))
	p.cfg.ReviewEvery = 6
	p.SetPreferences("s1", observer.Preferences{Sensitivity: observer.SensitivityHigh})
	if got := p.interval(p.session("s1")); got != 6 {
		t.Fatalf("proactive interval = %d, want unchanged 6", got)
	}
}
