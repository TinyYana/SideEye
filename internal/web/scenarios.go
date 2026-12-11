package web

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// ValidVoices 是角色包支援的三種語氣，與 internal/pet 一致。
var ValidVoices = map[string]bool{
	"gremlin": true,
	"dry_wit": true,
	"mentor":  true,
}

// ScenarioMeta 是前端任務清單需要的資訊。公開欄位只有任務本身，不洩漏任何提示。
type ScenarioMeta struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt"`
}

// ReplayEntry 是對話串流裡的一段：使用者訊息、主代理的話或一個工具區塊。
type ReplayEntry struct {
	StepSeq      int64    `json:"step_seq"`
	StepSeqStart int64    `json:"step_seq_start,omitempty"`
	StepLabel    string   `json:"step_label,omitempty"`
	EventType    string   `json:"event_type"`
	Actor        string   `json:"actor"` // developer / main_agent
	Kind         string   `json:"kind"`  // prompt / message / diff / terminal
	Tool         string   `json:"tool,omitempty"`
	Narration    string   `json:"narration,omitempty"`
	Title        string   `json:"title,omitempty"`
	Detail       string   `json:"detail,omitempty"`
	MoodAfter    pet.Mood `json:"mood_after"`
	IsEvidenced  bool     `json:"is_evidenced,omitempty"`
}

// PipelineTelemetry 讓觀察者紀錄顯示核心防線的真實執行結果。
type PipelineTelemetry struct {
	StepsLocked int64  `json:"steps_locked"`
	Stage1Calls int    `json:"stage1_calls"`
	Stage2Calls int    `json:"stage2_calls"`
	CriticCalls int    `json:"critic_calls"`
	GateStatus  string `json:"gate_status"`   // passed / skipped / dropped
	CriticState string `json:"critic_status"` // passed / skipped / dropped / downgraded
	DropReason  string `json:"drop_reason,omitempty"`
}

// SignalPayload 是傳給前端氣泡與 Evidence Popover 的結構化訊號。
type SignalPayload struct {
	Tag          string              `json:"tag"`
	Attribution  string              `json:"attribution"`
	Severity     string              `json:"severity"`
	Mood         pet.Mood            `json:"mood"`
	TopicKey     string              `json:"topic_key"`
	HookLine     string              `json:"hook_line"`
	HookLines    map[string]string   `json:"hook_lines,omitempty"`
	Title        string              `json:"title"`
	WhatHappened string              `json:"what_happened"`
	WhyItMatters string              `json:"why_it_matters"`
	ExplainMD    string              `json:"explain_md"`
	VerifyAction string              `json:"verify_action"`
	Evidence     []observer.Evidence `json:"evidence"`
}

// Retro 是沒有旁觀者時事後揭示的代價，只有真的有坑的任務才有。
type Retro struct {
	WhatHappened string `json:"what_happened"`
	WhyItMatters string `json:"why_it_matters"`
	VerifyAction string `json:"verify_action"`
}

// Remediation 是主代理補修回合的結果。
type Remediation struct {
	Converged bool   `json:"converged"`
	Summary   string `json:"summary"`
}

// ReplayResult 是一次預錄任務經過真實核心管線後的完整輸出。
type ReplayResult struct {
	Mode         string            `json:"mode"` // demo_replay
	ModeLabel    string            `json:"mode_label"`
	SessionToken string            `json:"session_token,omitempty"`
	Scenario     ScenarioMeta      `json:"scenario"`
	Voice        string            `json:"voice"`
	FinalMood    pet.Mood          `json:"final_mood"`
	HoldMS       map[string]int    `json:"hold_ms"`
	Entries      []ReplayEntry     `json:"entries"`
	Signal       *SignalPayload    `json:"signal,omitempty"`
	Murmur       string            `json:"murmur,omitempty"`
	Murmurs      map[string]string `json:"murmurs,omitempty"`
	Retro        *Retro            `json:"retro,omitempty"`
	Remediation  *Remediation      `json:"remediation,omitempty"`
	Telemetry    PipelineTelemetry `json:"telemetry"`
	AuditSteps   []string          `json:"audit_steps,omitempty"`
}

// RunOptions 控制一次劇本執行。
type RunOptions struct {
	ScenarioID   string
	Voice        string
	Sensitivity  string // conservative / balanced / proactive；空值視為 balanced
	Now          func() time.Time
	Suppressed   []string // 訪客按過「我原本就知道」的 topic_key
	ReviewEvery  int64    // 訪客目前退避步距（6、10、16）；0 表示預設
	PriorSteps   int64    // 同一會話自上次審查以來已累積但尚未審查的步數
	SkipObserver bool     // SideEye 關閉時不啟動旁觀者管線，也不寫入判定軌跡
	Remediate    bool     // 回放完整任務後再跑補修回合，只回傳補修的條目
}

// ErrNothingToFix 代表該任務沒有需要補修的問題。
var ErrNothingToFix = errors.New("這個任務沒有需要補修的問題")

// ScenarioCatalog 回傳所有內建任務。
func ScenarioCatalog() []ScenarioMeta {
	defs := defaultScenarios()
	out := make([]ScenarioMeta, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Meta)
	}
	return out
}

func findScenario(id string) (scenarioDef, bool) {
	for _, s := range defaultScenarios() {
		if s.Meta.ID == id {
			return s, true
		}
	}
	return scenarioDef{}, false
}

// RunScenario 把劇本真實送進 audit.Store、replay Provider、pipeline、Gate 與 Critic，
// 不需要外部金鑰，暫存檔結束即清除。
func RunScenario(ctx context.Context, scenarioID, voice string, now func() time.Time) (*ReplayResult, error) {
	return RunScenarioWith(ctx, RunOptions{ScenarioID: scenarioID, Voice: voice, Now: now})
}

// RunScenarioWith 是 RunScenario 的完整版本，支援抑噪名單與補修回合。
func RunScenarioWith(ctx context.Context, opt RunOptions) (*ReplayResult, error) {
	voice := opt.Voice
	if voice == "" {
		voice = "dry_wit"
	}
	if !ValidVoices[voice] {
		return nil, fmt.Errorf("不支援的語氣 %q", voice)
	}
	def, ok := findScenario(opt.ScenarioID)
	if !ok {
		return nil, fmt.Errorf("找不到劇本 %q", opt.ScenarioID)
	}
	if opt.Remediate && len(def.FixEvents) == 0 {
		return nil, ErrNothingToFix
	}
	if opt.SkipObserver && !opt.Remediate {
		entries := make([]ReplayEntry, 0, len(def.Events))
		for _, ev := range def.Events {
			actor := "main_agent"
			if ev.EventType == protocol.EventPromptSubmit {
				actor = "developer"
			}
			entries = append(entries, ReplayEntry{
				EventType: ev.EventType,
				Actor:     actor,
				Kind:      ev.kind(),
				Tool:      ev.Tool,
				Narration: firstNonEmpty(ev.Narration, ev.Final, ev.Prompt),
				Title:     ev.Title,
				Detail:    ev.detail(),
				MoodAfter: pet.Calm,
			})
		}
		out := &ReplayResult{
			Mode:      "demo_replay",
			ModeLabel: "預錄任務",
			Scenario:  def.Meta,
			Voice:     voice,
			FinalMood: pet.Calm,
			HoldMS:    map[string]int{"side_eye": 1500, "curious": 4000},
			Entries:   entries,
		}
		if def.Risky {
			out.Retro = &Retro{WhatHappened: def.WhatHappened, WhyItMatters: def.WhyItMatters, VerifyAction: def.Verify}
		}
		return out, nil
	}
	now := opt.Now
	if now == nil {
		now = time.Now
	}

	tmpDir, err := os.MkdirTemp("", "sideeye-web-replay-")
	if err != nil {
		return nil, fmt.Errorf("建立暫存回放目錄失敗：%w", err)
	}
	defer os.RemoveAll(tmpDir)
	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	transcript, err := os.OpenFile(transcriptPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("建立回放記錄失敗：%w", err)
	}
	defer transcript.Close()

	store, err := audit.Open(":memory:")
	if err != nil {
		return nil, fmt.Errorf("開啟記憶體稽核資料庫失敗：%w", err)
	}
	defer store.Close()

	baseNow := now().UTC()
	clock := func() time.Time { return baseNow }
	stage1, stage2 := def.Stage1, def.Stage2
	if !opt.Remediate && len(stage1) > 1 {
		stage1, stage2 = stage1[:1], stage2[:1]
	}
	replayLLM := &scriptReplayProvider{stage1: stage1, stage2: stage2, critic: def.Critic}
	gate := observer.NewGate(observer.DefaultCooldown)
	gate.Now = clock
	for _, topic := range opt.Suppressed {
		gate.Suppress(topic)
	}
	p, err := pipeline.New(pipeline.Config{
		Store:   store,
		LLM:     replayLLM,
		Gate:    gate,
		Machine: pet.DefaultMachine,
		Now:     clock,
		Getenv:  func(string) string { return "" },
		Diff:    sandboxNoDiff,
		// 預錄劇本只在回合結束時審查，避免步數門檻讓審查提早落在證據出現之前。
		ReviewEvery:   1 << 20,
		Stage1Timeout: 5 * time.Second,
		Stage2Timeout: 5 * time.Second,
		CriticTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("建立審查管線失敗：%w", err)
	}

	sessionID := "replay-" + def.Meta.ID
	if opt.Sensitivity != "" {
		prefs, err := observer.ParsePreferences(opt.Sensitivity, "", "")
		if err != nil {
			return nil, err
		}
		p.SetPreferences(sessionID, prefs)
	}
	events := def.Events
	baseCount := len(events)
	if opt.Remediate {
		events = append(append([]scenarioEvent(nil), events...), def.FixEvents...)
	}
	var (
		entries        []ReplayEntry
		baseSignal     *observer.Stage2
		fixSignal      *observer.Stage2
		baseMurmur     string
		fixMurmur      string
		baseDowngraded bool
		fixDowngraded  bool
		finalMood      = pet.Calm
		baseDropped    string
		fixDropped     string
		prevSteps      int64
		baseS1         int
		baseS2         int
		baseCr         int
	)
	for i, ev := range events {
		isFix := i >= baseCount
		if i == baseCount {
			baseS1, baseS2, baseCr = replayLLM.counts()
		}
		at := baseNow.Add(time.Duration(i) * 10 * time.Second)
		for _, line := range ev.lines(at, i == 0) {
			if _, err := transcript.WriteString(line + "\n"); err != nil {
				return nil, fmt.Errorf("寫入暫存回放記錄失敗：%w", err)
			}
		}
		pev := protocol.Event{
			Source:         "codex",
			SessionID:      sessionID,
			Type:           ev.EventType,
			CWD:            "/workspace/app",
			TS:             clock(),
			TranscriptPath: transcriptPath,
			Prompt:         ev.Prompt,
			Tool:           ev.Tool,
		}
		if err := pev.Validate(); err != nil {
			return nil, fmt.Errorf("劇本事件驗證失敗：%w", err)
		}
		var res pipeline.Result
		if ev.EventType == protocol.EventTurnStop && !opt.Remediate && opt.ReviewEvery > pipeline.DefaultReviewEvery {
			// 先同步最終回覆步驟以取得真實鎖定步數；搭配同會話既有未審查步數一併計算退避步距。
			syncEv := pev
			syncEv.Type = protocol.EventToolStep
			res, err = p.Handle(ctx, syncEv)
			if err != nil {
				return nil, fmt.Errorf("核心審查管線失敗：%w", err)
			}
			if opt.PriorSteps+res.Steps < opt.ReviewEvery {
				res.Dropped = "backoff"
			} else {
				res, err = p.Handle(ctx, pev)
				if err != nil {
					return nil, fmt.Errorf("核心審查管線失敗：%w", err)
				}
			}
		} else {
			res, err = p.Handle(ctx, pev)
			if err != nil {
				return nil, fmt.Errorf("核心審查管線失敗：%w", err)
			}
		}
		finalMood = res.Mood
		if res.Signal != nil {
			if isFix {
				fixSignal = res.Signal
			} else {
				baseSignal = res.Signal
			}
		}
		if res.Murmur != "" {
			if isFix {
				fixMurmur = res.Murmur
			} else {
				baseMurmur = res.Murmur
			}
		}
		if res.Downgraded {
			if isFix {
				fixDowngraded = true
			} else {
				baseDowngraded = true
			}
		}
		if res.Dropped != "" {
			if isFix {
				fixDropped = res.Dropped
			} else {
				baseDropped = res.Dropped
			}
		}
		stepStart := res.Steps
		if res.Steps > prevSteps {
			stepStart = prevSteps + 1
		}
		prevSteps = res.Steps
		if opt.Remediate && !isFix {
			continue
		}
		actor := "main_agent"
		if ev.EventType == protocol.EventPromptSubmit {
			actor = "developer"
		}
		entries = append(entries, ReplayEntry{
			StepSeq:      res.Steps,
			StepSeqStart: stepStart,
			StepLabel:    formatReplayStepLabel(stepStart, res.Steps),
			EventType:    ev.EventType,
			Actor:        actor,
			Kind:         ev.kind(),
			Tool:         ev.Tool,
			Narration:    firstNonEmpty(ev.Narration, ev.Final, ev.Prompt),
			Title:        ev.Title,
			Detail:       ev.detail(),
			MoodAfter:    res.Mood,
		})
	}

	lockedSteps, err := store.Steps(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("讀取稽核步驟失敗：%w", err)
	}
	rendered := make([]string, 0, len(lockedSteps))
	for _, st := range lockedSteps {
		rendered = append(rendered, strings.TrimRight(st.Rendered, "\n"))
	}

	s1, s2, cr := replayLLM.counts()
	if opt.Remediate {
		// 補修回合只統計本次補修實際執行的模型呼叫，避免與前一回合的計數和判決互相矛盾。
		s1 -= baseS1
		s2 -= baseS2
		cr -= baseCr
	}
	telemetry := PipelineTelemetry{
		StepsLocked: int64(len(lockedSteps)),
		Stage1Calls: s1,
		Stage2Calls: s2,
		CriticCalls: cr,
	}
	out := &ReplayResult{
		Mode:      "demo_replay",
		ModeLabel: "預錄任務",
		Scenario:  def.Meta,
		Voice:     voice,
		FinalMood: finalMood,
		HoldMS:    map[string]int{"side_eye": 1500, "curious": 4000},
		Entries:   entries,
		Telemetry: telemetry,
	}
	out.AuditSteps = rendered
	if def.Risky {
		out.Retro = &Retro{WhatHappened: def.WhatHappened, WhyItMatters: def.WhyItMatters, VerifyAction: def.Verify}
	}
	if opt.Remediate {
		applyTelemetryVerdict(&out.Telemetry, fixSignal != nil, fixDowngraded, fixDropped)
		// 補修回合結束後不該再有提醒；仍有提醒代表沒有收斂。
		converged := fixSignal == nil && !fixDowngraded && fixDropped == "silent"
		out.Remediation = &Remediation{Converged: converged, Summary: def.FixSummary}
		if fixSignal != nil {
			out.Signal = buildSignalPayload(fixSignal, voice, def.VoiceHooks, def.WhatHappened, def.WhyItMatters)
			markEvidencedEntries(out.Entries, fixSignal.Evidence)
			out.FinalMood = fixSignal.Mood
		} else {
			out.FinalMood = pet.Calm
			if fixMurmur != "" {
				out.Murmur, out.Murmurs = selectVoiceMurmur(fixMurmur, voice, def.FixMurmurs)
			}
		}
		return out, nil
	}
	applyTelemetryVerdict(&out.Telemetry, baseSignal != nil, baseDowngraded, baseDropped)
	if baseSignal != nil {
		out.Signal = buildSignalPayload(baseSignal, voice, def.VoiceHooks, def.WhatHappened, def.WhyItMatters)
		markEvidencedEntries(out.Entries, baseSignal.Evidence)
	} else if baseMurmur != "" {
		out.Murmur, out.Murmurs = selectVoiceMurmur(baseMurmur, voice, def.VoiceMurmurs)
	}
	return out, nil
}

func selectVoiceMurmur(fallback, voice string, byVoice map[string]string) (string, map[string]string) {
	chosen := fallback
	if len(byVoice) == 0 {
		return chosen, nil
	}
	cp := make(map[string]string, len(byVoice))
	for k, v := range byVoice {
		cp[k] = v
	}
	if v, ok := byVoice[voice]; ok && v != "" {
		chosen = v
	}
	return chosen, cp
}

// applyTelemetryVerdict 依當回合真實的防線結果統一填寫 Gate 與 Critic 狀態，避免呼叫次數與判決矛盾。
func applyTelemetryVerdict(tele *PipelineTelemetry, hasSignal, downgraded bool, dropped string) {
	tele.GateStatus = "skipped"
	tele.CriticState = "skipped"
	tele.DropReason = dropped
	switch {
	case hasSignal:
		tele.GateStatus, tele.CriticState = "passed", "passed"
	case downgraded:
		tele.GateStatus, tele.CriticState = "passed", "downgraded"
	case dropped == "critic":
		tele.GateStatus, tele.CriticState = "passed", "dropped"
	case dropped == "evidence" || dropped == "stale" || dropped == "cooldown" || dropped == "suppressed" || dropped == "gate":
		tele.GateStatus = "dropped"
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func buildSignalPayload(sig *observer.Stage2, voice string, voiceHooks map[string]string, whatHappened, whyItMatters string) *SignalPayload {
	hook := sig.HookLine
	var hooks map[string]string
	if len(voiceHooks) > 0 {
		hooks = make(map[string]string, len(voiceHooks))
		for k, v := range voiceHooks {
			hooks[k] = v
		}
		if v, ok := voiceHooks[voice]; ok && v != "" {
			hook = v
		}
	}
	what, why := whatHappened, whyItMatters
	if what == "" && why == "" {
		what, why = splitExplainMD(sig.ExplainMD)
	}
	return &SignalPayload{
		Tag:          sig.Tag,
		Attribution:  sig.Attribution,
		Severity:     sig.Severity,
		Mood:         sig.Mood,
		TopicKey:     sig.TopicKey,
		HookLine:     hook,
		HookLines:    hooks,
		Title:        sig.Title,
		WhatHappened: what,
		WhyItMatters: why,
		ExplainMD:    sig.ExplainMD,
		VerifyAction: sig.VerifyAction,
		Evidence:     append([]observer.Evidence(nil), sig.Evidence...),
	}
}

func splitExplainMD(explain string) (string, string) {
	raw := strings.TrimSpace(explain)
	if raw == "" {
		return "", ""
	}
	lines := strings.Split(raw, "\n")
	var whatParts, whyParts []string
	target := &whatParts
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		switch {
		case strings.HasPrefix(l, "發生什麼："):
			target = &whatParts
			l = strings.TrimSpace(strings.TrimPrefix(l, "發生什麼："))
		case strings.HasPrefix(l, "為什麼重要："):
			target = &whyParts
			l = strings.TrimSpace(strings.TrimPrefix(l, "為什麼重要："))
		}
		if l != "" {
			*target = append(*target, l)
		}
	}
	return strings.Join(whatParts, "\n"), strings.Join(whyParts, "\n")
}

func formatReplayStepLabel(start, end int64) string {
	if end <= 0 {
		return ""
	}
	if start > 0 && start < end {
		return fmt.Sprintf("STEP %d–%d", start, end)
	}
	return fmt.Sprintf("STEP %d", end)
}

func markEvidencedEntries(entries []ReplayEntry, evidence []observer.Evidence) {
	refs := make(map[int64]bool, len(evidence))
	for _, ev := range evidence {
		if seq, ok := parseReplayStepSeq(ev.Ref); ok {
			refs[seq] = true
		}
	}
	for i := range entries {
		start := entries[i].StepSeqStart
		end := entries[i].StepSeq
		if start <= 0 || start > end {
			start = end
		}
		for seq := start; seq <= end; seq++ {
			if refs[seq] {
				entries[i].IsEvidenced = true
				break
			}
		}
	}
}

func parseReplayStepSeq(ref string) (int64, bool) {
	fields := strings.Fields(strings.TrimSpace(ref))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "STEP") {
		return 0, false
	}
	var seq int64
	for _, r := range fields[1] {
		if r < '0' || r > '9' {
			return 0, false
		}
		seq = seq*10 + int64(r-'0')
	}
	return seq, seq > 0
}

// sandboxNoDiff 確保 Web 體驗殼永遠不會執行本機 git 指令或存取伺服器檔案系統。
func sandboxNoDiff(_ context.Context, _, _ string) ([]byte, error) {
	return nil, errors.New("web sandbox does not expose git diff")
}

type scriptReplayProvider struct {
	mu     sync.Mutex
	stage1 []string
	stage2 []string
	critic []string
	next   [3]int
	calls  [3]int
}

func (r *scriptReplayProvider) Complete(ctx context.Context, req provider.Request) (provider.Response, error) {
	if err := ctx.Err(); err != nil {
		return provider.Response{}, err
	}
	stage := 2
	var list []string
	switch {
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE1"):
		stage = 0
		list = r.stage1
	case strings.HasPrefix(req.System, "SIDEEYE/STAGE2"):
		stage = 1
		list = r.stage2
	case strings.HasPrefix(req.System, "SIDEEYE/CRITIC"):
		stage = 2
		list = r.critic
	default:
		return provider.Response{}, errors.New("未知的回放階段")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[stage]++
	text := `{"status":"silent"}`
	if stage == 0 {
		text = `{"watchlist":[],"high_risk":false}`
	} else if stage == 2 {
		text = `{"evidence_supports":true,"user_unaware":true,"insight_valuable":true}`
	}
	if len(list) > 0 {
		idx := r.next[stage]
		if idx >= len(list) {
			idx = len(list) - 1
		}
		text = list[idx]
		r.next[stage]++
	}
	return provider.Response{Text: text, Model: "replay"}, nil
}

func (r *scriptReplayProvider) counts() (int, int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[0], r.calls[1], r.calls[2]
}
