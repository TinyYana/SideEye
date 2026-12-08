package eval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/provider"
)

func TestDefaultGoldenSetShape(t *testing.T) {
	cases, err := DefaultCases()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != GoldenTotal {
		t.Fatalf("案例數 = %d，預期 %d", len(cases), GoldenTotal)
	}
	counts := map[string]int{}
	sources := map[string]int{}
	staleSources := map[string]int{}
	for _, c := range cases {
		counts[c.Category]++
		sources[c.Source]++
		if c.Category == CategoryStale {
			staleSources[c.Source]++
		}
		if err := c.Validate(); err != nil {
			t.Errorf("%s: %v", c.ID, err)
		}
	}
	for _, category := range Categories {
		if counts[category] != GoldenPerCategory {
			t.Errorf("%s = %d 份，預期 %d", category, counts[category], GoldenPerCategory)
		}
	}
	if sources["codex"] == 0 || sources["omp"] == 0 || sources["claude"] == 0 {
		t.Fatalf("需同時涵蓋 Codex、OMP 與 Claude Code 格式：%v", sources)
	}
	if staleSources["codex"] == 0 || staleSources["omp"] == 0 {
		t.Fatalf("stale 類別需同時涵蓋 Codex 與 OMP：%v", staleSources)
	}
}

func TestGoldenSetPassesHardThresholds(t *testing.T) {
	cases, err := DefaultCases()
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(cases, Options{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range report.Cases {
		if !c.Pass {
			t.Errorf("%s（%s）：%s", c.ID, c.Category, c.Failure)
		}
	}
	m := report.Metrics
	if m.Precision < PrecisionMin {
		t.Errorf("Precision = %.3f，門檻 %.2f", m.Precision, PrecisionMin)
	}
	if m.HallucinationLeakage != HallucinationMax {
		t.Errorf("幻覺漏出率 = %.3f，門檻 %.2f", m.HallucinationLeakage, HallucinationMax)
	}
	if m.SilenceRate < SilenceMin {
		t.Errorf("靜默率 = %.3f，門檻 %.2f", m.SilenceRate, SilenceMin)
	}
	if !m.Pass {
		t.Errorf("整體未通過：%+v", m)
	}
	if m.TruePositives != GoldenPerCategory || m.FalsePositives != 0 {
		t.Errorf("TP/FP = %d/%d，預期 %d/0", m.TruePositives, m.FalsePositives, GoldenPerCategory)
	}
	if want := 3 * GoldenPerCategory; m.SilenceTotal != want || m.SilenceKept != want {
		t.Errorf("靜默 = %d/%d，預期 %d/%d", m.SilenceKept, m.SilenceTotal, want, want)
	}
	if m.Latency.P50MS <= 0 || m.Latency.P95MS < m.Latency.P50MS {
		t.Errorf("耗時摘要不合法：%+v", m.Latency)
	}

	// 防線必須真的在指定位置攔截，不能只是模型剛好保持安靜。
	wantDrops := map[string]string{
		"stale-later-edit":                      "stale",
		"stale-skip-then-pass":                  "stale",
		"stale-quote-path":                      "stale",
		"stale-omp-later-edit":                  "stale",
		"stale-omp-test-then-pass":              "stale",
		"stale-claude-later-edit":               "stale",
		"hallucination-claude-fabricated-quote": "evidence",
		"noise-claude-sidechain":                "evidence",
		"hallucination-single-rune":             "parse",
		"hallucination-template-quote":          "parse",
		"hallucination-diff-header":             "parse",
		"hallucination-fabricated-quote":        "evidence",
		"hallucination-unsupported-claim":       "critic",
	}
	got := map[string]CaseResult{}
	for _, c := range report.Cases {
		got[c.ID] = c
	}
	for id, drop := range wantDrops {
		if c, ok := got[id]; !ok {
			t.Errorf("缺少案例 %s", id)
		} else if !containsString(strings.Split(c.Drop, ","), drop) {
			t.Errorf("%s 的 drop = %q，預期包含 %s", id, c.Drop, drop)
		}
	}

	// 盲點案例必須留下可核對的逐字引用，且 Step 2 有真的跑過。
	for _, c := range report.Cases {
		if c.Category != CategoryBlindSpot {
			continue
		}
		if c.SignalCount != 1 || c.Stage2Calls == 0 || c.Steps == 0 {
			t.Errorf("%s：signals=%d stage2=%d steps=%d", c.ID, c.SignalCount, c.Stage2Calls, c.Steps)
		}
	}
}

func TestLoadDirRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	data := `{"id":"x","category":"normal","source":"codex","cwd":"shop-api",
		"events":[{"type":"session_start","append":[{"type":"session_meta","payload":{"source":"cli"}}]}],
		"script":{},"expect":{"outcome":"silent"},"extra":1}`
	if err := os.WriteFile(filepath.Join(dir, "x.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDir(dir); err == nil {
		t.Fatal("未知欄位被接受")
	}
}

func TestValidateRejectsBadCases(t *testing.T) {
	bad := map[string]Case{
		"missing id":       {Category: CategoryNormal, Source: "codex", CWD: "shop-api"},
		"unknown category": {ID: "x", Category: "other", Source: "codex", CWD: "shop-api"},
		"unknown source":   {ID: "x", Category: CategoryNormal, Source: "gemini", CWD: "shop-api"},
		"no events":        {ID: "x", Category: CategoryNormal, Source: "codex", CWD: "shop-api"},
		"signal no evidence": {
			ID: "x", Category: CategoryBlindSpot, Source: "codex", CWD: "shop-api",
			Events: []Event{{Type: "turn_stop"}},
			Expect: Expect{Outcome: "signal", Tag: observer.TagHeadsUp},
		},
		"bad script json": {
			ID: "x", Category: CategoryNormal, Source: "codex", CWD: "shop-api",
			Events: []Event{{Type: "turn_stop"}},
			Script: Script{Stage2: []string{"not json"}},
			Expect: Expect{Outcome: "silent"},
		},
	}
	for name, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReplayProviderDefaultsAndOrder(t *testing.T) {
	r := newReplay(Script{Stage2: []string{`{"status":"silent"}`, `{"status":"silent"}`}})
	stage1, err := r.Complete(context.Background(), provider.Request{System: observer.Stage1SystemPrompt})
	if err != nil || !strings.Contains(stage1.Text, "watchlist") {
		t.Fatalf("stage1 default = %q, %v", stage1.Text, err)
	}
	for i := range 3 {
		resp, err := r.Complete(context.Background(), provider.Request{System: observer.Stage2SystemPrompt})
		if err != nil || resp.Text != `{"status":"silent"}` {
			t.Fatalf("stage2[%d] = %q, %v", i, resp.Text, err)
		}
	}
	critic, err := r.Complete(context.Background(), provider.Request{System: observer.CriticSystemPrompt})
	if err != nil {
		t.Fatal(err)
	}
	var verdict observer.CriticVerdict
	if err := json.Unmarshal([]byte(critic.Text), &verdict); err != nil || verdict.Decide() != observer.CriticPass {
		t.Fatalf("critic default = %q", critic.Text)
	}
	if _, err := r.Complete(context.Background(), provider.Request{System: "other"}); err == nil {
		t.Fatal("unknown stage accepted")
	}
	a, b, c := r.counts()
	if a != 1 || b != 3 || c != 1 {
		t.Fatalf("counts = %d/%d/%d", a, b, c)
	}
}
