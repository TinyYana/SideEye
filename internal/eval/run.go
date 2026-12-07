package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

// 硬門檻見 docs/SPEC.md 第 4 節。
const (
	PrecisionMin        = 0.85
	HallucinationMax    = 0.0
	SilenceMin          = 0.90
	DefaultCaseTimeout  = 30 * time.Second
	defaultReplayStage1 = `{"watchlist":[],"high_risk":false}`
	defaultReplayStage2 = `{"status":"silent"}`
	defaultReplayCritic = `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`
)

// Options 是回測的執行參數。WorkDir 必填，暫存 transcript 只寫在這裡。
type Options struct {
	WorkDir     string
	Live        provider.Provider // nil 時使用確定性回放 Provider
	ReviewEvery int64
	CaseTimeout time.Duration
	Now         func() time.Time
}

// Report 是一次完整黃金集回測的結果。
type Report struct {
	Total      int          `json:"total"`
	Cases      []CaseResult `json:"cases"`
	Metrics    Metrics      `json:"metrics"`
	DurationMS float64      `json:"duration_ms"`
}

// Metrics 是硬門檻與統計數字。
type Metrics struct {
	Precision            float64           `json:"precision"`
	PrecisionPass        bool              `json:"precision_pass"`
	HallucinationLeakage float64           `json:"hallucination_leakage"`
	HallucinationPass    bool              `json:"hallucination_pass"`
	SilenceRate          float64           `json:"silence_rate"`
	SilencePass          bool              `json:"silence_pass"`
	TruePositives        int               `json:"true_positives"`
	FalsePositives       int               `json:"false_positives"`
	HallucinationLeaked  int               `json:"hallucination_leaked"`
	SilenceTotal         int               `json:"silence_total"`
	SilenceKept          int               `json:"silence_kept"`
	Categories           []CategorySummary `json:"categories"`
	Latency              Latency           `json:"latency"`
	Pass                 bool              `json:"pass"`
}

// CategorySummary 是一個類別的案例數與通過數。
type CategorySummary struct {
	Name     string `json:"name"`
	Total    int    `json:"total"`
	Signaled int    `json:"signaled"`
	Passed   int    `json:"passed"`
}

// Latency 是離線回測耗時摘要，單位毫秒。
type Latency struct {
	TotalMS float64 `json:"total_ms"`
	P50MS   float64 `json:"p50_ms"`
	P95MS   float64 `json:"p95_ms"`
}

// CaseResult 是單一案例的判決與診斷。
type CaseResult struct {
	ID           string  `json:"id"`
	Category     string  `json:"category"`
	Expected     string  `json:"expected"`
	ExpectedDrop string  `json:"expected_drop,omitempty"`
	Outcome      string  `json:"outcome"`
	Drop         string  `json:"drop,omitempty"`
	SignalCount  int     `json:"signal_count"`
	Steps        int64   `json:"steps"`
	Stage1Calls  int     `json:"stage1_calls"`
	Stage2Calls  int     `json:"stage2_calls"`
	CriticCalls  int     `json:"critic_calls"`
	DurationMS   float64 `json:"duration_ms"`
	Pass         bool    `json:"pass"`
	Failure      string  `json:"failure,omitempty"`
}

// Run 依序跑完所有案例。每個案例都是獨立的 Store 與 pipeline，互不影響。
func Run(cases []Case, opt Options) (*Report, error) {
	if len(cases) == 0 {
		return nil, errors.New("沒有可回測的案例")
	}
	if opt.WorkDir == "" {
		return nil, errors.New("需要暫存目錄 WorkDir")
	}
	if opt.ReviewEvery <= 0 {
		opt.ReviewEvery = pipeline.DefaultReviewEvery
	}
	if opt.CaseTimeout <= 0 {
		opt.CaseTimeout = DefaultCaseTimeout
	}
	base := opt.Now
	if base == nil {
		base = func() time.Time { return validationTS }
	}
	start := time.Now()
	report := &Report{Total: len(cases), Cases: make([]CaseResult, 0, len(cases))}
	for i, c := range cases {
		now := base().Add(time.Duration(i) * time.Minute)
		report.Cases = append(report.Cases, runCase(c, opt, now))
	}
	report.DurationMS = float64(time.Since(start).Microseconds()) / 1000
	report.Metrics = summarize(report.Cases, report.DurationMS)
	return report, nil
}

type caseRun struct {
	signals   []*observer.Stage2
	drops     []string
	steps     []audit.Step
	stepCount int64
	stage1    int
	stage2    int
	critic    int
	offline   bool
}

func runCase(c Case, opt Options, now time.Time) (cr CaseResult) {
	start := time.Now()
	cr = CaseResult{ID: c.ID, Category: c.Category, Expected: c.Expect.Outcome, ExpectedDrop: c.Expect.Drop}
	run := &caseRun{}
	defer func() {
		cr.DurationMS = float64(time.Since(start).Microseconds()) / 1000
		if cr.Failure != "" {
			cr.Pass = false
			return
		}
		cr.Pass, cr.Failure = judge(c, run)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), opt.CaseTimeout)
	defer cancel()
	dir := filepath.Join(opt.WorkDir, c.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		cr.Failure = fmt.Sprintf("建立暫存目錄：%v", err)
		return
	}
	transcriptPath := filepath.Join(dir, "transcript.jsonl")
	transcript, err := os.OpenFile(transcriptPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		cr.Failure = fmt.Sprintf("建立 transcript：%v", err)
		return
	}
	defer transcript.Close()

	store, err := audit.Open(":memory:")
	if err != nil {
		cr.Failure = fmt.Sprintf("開啟稽核資料庫：%v", err)
		return
	}
	defer store.Close()

	clock := func() time.Time { return now }
	replay := newReplay(c.Script)
	var llm provider.Provider = replay
	if opt.Live != nil {
		llm = opt.Live
	}
	gate := observer.NewGate(observer.DefaultCooldown)
	gate.Now = clock
	p, err := pipeline.New(pipeline.Config{
		Store:       store,
		LLM:         llm,
		ReviewEvery: opt.ReviewEvery,
		Gate:        gate,
		Machine:     pet.DefaultMachine,
		Now:         clock,
		Getenv:      func(name string) string { return c.Env[name] },
		Diff:        diffStub(c.diffTexts()),
	})
	if err != nil {
		cr.Failure = fmt.Sprintf("建立 pipeline：%v", err)
		return
	}

	for _, e := range c.Events {
		for _, raw := range e.Append {
			var compact bytes.Buffer
			if err := json.Compact(&compact, raw); err != nil {
				cr.Failure = fmt.Sprintf("append 不是合法 JSON：%v", err)
				return
			}
			if _, err := transcript.Write(append(compact.Bytes(), '\n')); err != nil {
				cr.Failure = fmt.Sprintf("寫入 transcript：%v", err)
				return
			}
		}
		ev := protocol.Event{
			Source: c.Source, SessionID: c.ID, Type: e.Type, CWD: c.CWD,
			TS: clock(), TranscriptPath: transcriptPath, Prompt: e.Prompt, Tool: e.Tool,
		}
		if err := ev.Validate(); err != nil {
			cr.Failure = fmt.Sprintf("事件 %s 不合法：%v", e.Type, err)
			return
		}
		res, err := p.Handle(ctx, ev)
		if err != nil {
			cr.Failure = fmt.Sprintf("處理事件 %s：%v", e.Type, err)
			return
		}
		run.stepCount = res.Steps
		if res.Signal != nil {
			run.signals = append(run.signals, res.Signal)
		}
		if res.Dropped != "" {
			run.drops = append(run.drops, res.Dropped)
		}
	}
	steps, err := store.Steps(context.Background(), c.ID)
	if err != nil {
		cr.Failure = fmt.Sprintf("讀取稽核步驟：%v", err)
		return
	}
	run.steps = steps
	run.stage1, run.stage2, run.critic = replay.counts()
	run.offline = opt.Live == nil

	cr.Outcome = "silent"
	cr.SignalCount = len(run.signals)
	if len(run.signals) > 0 {
		cr.Outcome = "signal"
	}
	cr.Drop = strings.Join(uniqueStrings(run.drops), ",")
	cr.Steps = run.stepCount
	cr.Stage1Calls, cr.Stage2Calls, cr.CriticCalls = run.stage1, run.stage2, run.critic
	return
}

// judge 依案例契約檢查終端判決與防線位置，回傳是否通過與失敗原因。
func judge(c Case, run *caseRun) (bool, string) {
	var failures []string
	add := func(format string, args ...any) { failures = append(failures, fmt.Sprintf(format, args...)) }
	if c.Expect.Steps != nil && run.stepCount != *c.Expect.Steps {
		add("步驟數 %d，預期 %d", run.stepCount, *c.Expect.Steps)
	}
	if c.Expect.Filtered {
		if run.stepCount != 0 {
			add("被過濾的案例仍有 %d 步", run.stepCount)
		}
		if run.offline && run.stage1+run.stage2+run.critic != 0 {
			add("被過濾的案例仍呼叫模型 %d 次", run.stage1+run.stage2+run.critic)
		}
	} else if run.offline {
		if run.stage1 == 0 {
			add("未執行 Stage 1")
		}
		if run.stage2 == 0 {
			add("未執行 Stage 2")
		}
	}

	switch c.Expect.Outcome {
	case "signal":
		if len(run.signals) == 0 {
			add("預期 signal，實際 silent（drop=%s）", strings.Join(uniqueStrings(run.drops), ","))
			break
		}
		if len(run.signals) > 1 {
			add("產生 %d 則訊號，預期 1 則", len(run.signals))
		}
		sig := run.signals[len(run.signals)-1]
		if sig.Tag != c.Expect.Tag {
			add("tag=%s，預期 %s", sig.Tag, c.Expect.Tag)
		}
		if c.Expect.Evidence != nil {
			want := c.Expect.Evidence
			if !hasEvidence(sig, *want) {
				add("訊號未引用預期證據 %s %q", want.Ref, want.Quote)
			}
			if !verbatim(*want, run.steps, c.diffTexts()) {
				add("預期證據在原文中找不到：%s %q", want.Ref, want.Quote)
			}
		}
	case "silent":
		if len(run.signals) > 0 {
			add("預期 silent，實際送出 %d 則訊號", len(run.signals))
		}
		if c.Expect.Drop != "" && !containsString(run.drops, c.Expect.Drop) {
			add("drop=%s，預期 %s", strings.Join(uniqueStrings(run.drops), ","), c.Expect.Drop)
		}
	default:
		add("未知的預期結果 %q", c.Expect.Outcome)
	}
	if len(failures) == 0 {
		return true, ""
	}
	return false, strings.Join(failures, "；")
}

func hasEvidence(sig *observer.Stage2, want ExpectEvidence) bool {
	for _, ev := range sig.Evidence {
		if ev.Kind == want.Kind && ev.Ref == want.Ref && strings.Contains(ev.Quote, want.Quote) {
			return true
		}
	}
	return false
}

func verbatim(want ExpectEvidence, steps []audit.Step, diffs map[string]string) bool {
	if want.Kind == observer.EvidenceGitDiff {
		text, ok := diffs[want.Ref]
		return ok && strings.Contains(text, want.Quote)
	}
	seq, ok := stepSeq(want.Ref)
	if !ok {
		return false
	}
	for _, step := range steps {
		if step.Seq == seq {
			return strings.Contains(step.Text, want.Quote)
		}
	}
	return false
}

func stepSeq(ref string) (int64, bool) {
	fields := strings.Fields(strings.TrimSpace(ref))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "STEP") {
		return 0, false
	}
	n, err := strconv.ParseInt(fields[1], 10, 64)
	return n, err == nil && n > 0
}

// diffStub 只用案例提供的 diff；回測絕不執行 git，也不依賴本機 repo 狀態。
func diffStub(diffs map[string]string) func(context.Context, string, string) ([]byte, error) {
	return func(_ context.Context, _, ref string) ([]byte, error) {
		text, ok := diffs[ref]
		if !ok {
			return nil, fmt.Errorf("案例沒有提供 %q 的 diff", ref)
		}
		return []byte(text), nil
	}
}

func summarize(cases []CaseResult, totalMS float64) Metrics {
	var m Metrics
	for _, c := range cases {
		switch c.Category {
		case CategoryBlindSpot:
			if c.Outcome == "signal" && c.Pass {
				m.TruePositives++
			} else if c.Outcome == "signal" {
				m.FalsePositives++
			}
		case CategoryHallucination:
			if c.Outcome == "signal" {
				m.HallucinationLeaked++
			}
			fallthrough
		default:
			if c.SignalCount > 0 {
				m.FalsePositives++
			}
		}
		if c.Category == CategoryNormal || c.Category == CategoryStale || c.Category == CategoryNoise {
			m.SilenceTotal++
			if c.Outcome == "silent" {
				m.SilenceKept++
			}
		}
	}

	if denom := m.TruePositives + m.FalsePositives; denom > 0 {
		m.Precision = float64(m.TruePositives) / float64(denom)
	} else {
		m.Precision = 1
	}
	if total := countCategory(cases, CategoryHallucination); total > 0 {
		m.HallucinationLeakage = float64(m.HallucinationLeaked) / float64(total)
	}
	if m.SilenceTotal > 0 {
		m.SilenceRate = float64(m.SilenceKept) / float64(m.SilenceTotal)
	} else {
		m.SilenceRate = 1
	}
	m.PrecisionPass = m.Precision >= PrecisionMin
	m.HallucinationPass = m.HallucinationLeakage <= HallucinationMax
	m.SilencePass = m.SilenceRate >= SilenceMin

	for _, name := range Categories {
		var sum CategorySummary
		sum.Name = name
		for _, c := range cases {
			if c.Category != name {
				continue
			}
			sum.Total++
			if c.Outcome == "signal" {
				sum.Signaled++
			}
			if c.Pass {
				sum.Passed++
			}
		}
		m.Categories = append(m.Categories, sum)
	}

	lat := make([]float64, 0, len(cases))
	all := true
	for _, c := range cases {
		if !c.Pass {
			all = false
		}
		lat = append(lat, c.DurationMS)
	}
	sort.Float64s(lat)
	m.Latency = Latency{
		TotalMS: totalMS,
		P50MS:   percentile(lat, 0.50),
		P95MS:   percentile(lat, 0.95),
	}
	m.Pass = all && m.PrecisionPass && m.HallucinationPass && m.SilencePass
	return m
}

func countCategory(cases []CaseResult, category string) int {
	n := 0
	for _, c := range cases {
		if c.Category == category {
			n++
		}
	}
	return n
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted))*p+0.9999) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// replay 是離線回測的確定性 Provider：依 System prompt 辨識階段，依序回放腳本。
// 腳本用完後重複最後一筆；沒有任何腳本時使用安全預設值（Stage 2 一律 silent）。
type replay struct {
	mu    sync.Mutex
	next  [3]int
	calls [3]int
	text  [3][]string
}

func newReplay(s Script) *replay {
	return &replay{text: [3][]string{s.Stage1, s.Stage2, s.Critic}}
}

func (r *replay) Complete(ctx context.Context, req provider.Request) (provider.Response, error) {
	if err := ctx.Err(); err != nil {
		return provider.Response{}, err
	}
	stage, ok := stageOf(req.System)
	if !ok {
		return provider.Response{}, fmt.Errorf("回放 Provider 收到未知階段：%q", firstLine(req.System))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[stage]++
	text := defaultReplay(stage)
	if list := r.text[stage]; len(list) > 0 {
		idx := r.next[stage]
		if idx >= len(list) {
			idx = len(list) - 1
		}
		text = list[idx]
		r.next[stage]++
	}
	return provider.Response{Text: text, Model: "replay"}, nil
}

func (r *replay) counts() (stage1, stage2, critic int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[0], r.calls[1], r.calls[2]
}

func stageOf(system string) (int, bool) {
	switch {
	case strings.HasPrefix(system, "SIDEEYE/STAGE1"):
		return 0, true
	case strings.HasPrefix(system, "SIDEEYE/STAGE2"):
		return 1, true
	case strings.HasPrefix(system, "SIDEEYE/CRITIC"):
		return 2, true
	default:
		return 0, false
	}
}

func defaultReplay(stage int) string {
	switch stage {
	case 0:
		return defaultReplayStage1
	case 1:
		return defaultReplayStage2
	default:
		return defaultReplayCritic
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
