// Package pipeline 依 session_id 串接 Layer 1 稽核日誌、雙階段審查、Layer 2 確定性閘門與 Layer 3 Critic。
// 模型邊界只在 provider，狀態只存在各自 session。
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/adapter/claude"
	"github.com/TinyYana/SideEye/internal/adapter/codex"
	"github.com/TinyYana/SideEye/internal/adapter/omp"
	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/jsonl"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

const (
	// DefaultReviewEvery 是 Stage 2 的預設步數間隔，見 docs/SPEC.md 3.1。
	DefaultReviewEvery = 6
	// DefaultStage1Timeout 限制 prompt_submit 的低強度呼叫。
	DefaultStage1Timeout = 30 * time.Second
	// DefaultStage2Timeout 限制增量審查；turn_stop 也不得無限等待。
	DefaultStage2Timeout = 90 * time.Second
	// ProviderRetryBackoff 是模型呼叫失敗後暫停步數審查的時間：同一個壞掉的後端不會每一步都再卡一次逾時。
	ProviderRetryBackoff = 60 * time.Second
	// DefaultCriticTimeout 限制三題是非審核。
	DefaultCriticTimeout = 60 * time.Second
)

// Store 是 pipeline 需要的持久化邊界；正式實作是 audit.Store。
type Store interface {
	Commit(ctx context.Context, sessionID, path string, cp *jsonl.Checkpoint, pending []audit.PendingStep) ([]audit.Step, error)
	Steps(ctx context.Context, sessionID string) ([]audit.Step, error)
	Checkpoint(ctx context.Context, sessionID, path string) (jsonl.Checkpoint, bool, error)
}

// Critic 是 Layer 3 邊界；正式實作是 observer.Critic。
type Critic interface {
	Review(ctx context.Context, steps []observer.LockedStep, sig *observer.Stage2) (*observer.CriticVerdict, error)
}

// Config 是 pipeline 的依賴與時間預算。
type Config struct {
	Store       Store
	LLM         provider.Provider
	Critic      Critic
	ReviewEvery int64
	Gate        *observer.Gate
	Filter      protocol.BackgroundFilter
	Machine     func() *pet.Machine

	Stage1Timeout time.Duration
	Stage2Timeout time.Duration
	CriticTimeout time.Duration
	Now           func() time.Time
	Getenv        func(string) string
	Diff          func(context.Context, string, string) ([]byte, error)
}

// ErrStage1Parse 表示 Stage 1 的回覆不符合輸出契約。訊息是固定的診斷類別，不帶模型輸出的任何內容。
var ErrStage1Parse = errors.New("stage1_parse_failed")

// Result 是單次事件處理後的可觀察狀態。Signal 只在通過全部防線且 mood 達 Lv.2 以上時非空。
// Murmur 只在 turn_stop 無真風險、靈敏度允許且目前沒有未讀提醒時非空，屬於第 1 層輕量存在感，不進風險帳本。
type Result struct {
	SessionID    string
	CWD          string
	Steps        int64
	Mood         pet.Mood
	AlertGen     uint64
	UnreadAlerts int
	Signal       *observer.Stage2
	Murmur       string
	MurmurMood   pet.Mood
	Downgraded   bool
	Dropped      string
	// Cause 是模型呼叫失敗或回覆無法解析的原因（Dropped 為 provider、parse、critic 時才有）。
	// 常駐實例把它寫進 stderr；沒有它，逾時與登入失效都只會表現成「桌寵從來不說話」。
	Cause error
	// Ignored 為 true 代表這個 session 被背景 worker 過濾排除：桌寵不該為它有任何反應。
	Ignored bool
}

// Pipeline 是常駐實例內的審查管線。
type Pipeline struct {
	cfg Config

	// nextAlertGen 跨所有 session 與同 sessionID 重開嚴格單調遞增（1, 2, 3, ...），
	// 確保舊會話未消費告警遲到的 AckAlert 絕不會與重開後的新告警撞號。
	nextAlertGen atomic.Uint64

	llmMu  sync.RWMutex
	llm    provider.Provider
	critic Critic

	mu           sync.Mutex
	defaultPrefs observer.Preferences
	sessions     map[string]*session
}

type session struct {
	id     string
	source string
	cwd    string
	path   string

	// handleMu 序列化單一 session 的事件與模型審查；I/O 與 LLM 呼叫期間只持有這把鎖。
	handleMu     sync.Mutex
	loaded       bool
	steps        []audit.Step
	lastReview   int64
	stopFailedAt int64     // 回合結束補審失敗時的步數；同一段步數上重送的 Stop 不再補審，有新步數才重試。
	retryAt      time.Time // 模型呼叫失敗後，這個時間點之前不再以步數觸發審查（回合結束的最後一次審查不受限）

	// stateMu 只保護記憶體內快速狀態（mood、未讀告警世代、退避步距、偏好、忽略旗標、watchlist），絕不跨 I/O 持有，
	// 讓 /v1/feedback 的 Ack 與 SetReviewEvery 在慢速 LLM 呼叫期間也能毫秒級完成。
	stateMu      sync.Mutex
	machine      *pet.Machine
	unreadAlerts map[uint64]unreadAlert
	ignored      bool
	watchlist    []observer.WatchItem
	every        int64 // 使用者按「忽略」後的動態退避間隔；0 表示用 Config.ReviewEvery
	prefs        observer.Preferences
}

type unreadAlert struct {
	mood      pet.Mood
	expiresAt time.Time
}

func (s *session) isIgnored() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.ignored
}

func (s *session) setIgnored(v bool) {
	s.stateMu.Lock()
	s.ignored = v
	s.stateMu.Unlock()
}

func (s *session) getPrefs() observer.Preferences {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.prefs
}

func (s *session) getEvery() int64 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.every
}

func (s *session) getWatchlist() []observer.WatchItem {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return append([]observer.WatchItem(nil), s.watchlist...)
}

func (s *session) setWatchlist(wl []observer.WatchItem) {
	s.stateMu.Lock()
	s.watchlist = append([]observer.WatchItem(nil), wl...)
	s.stateMu.Unlock()
}

func (s *session) pruneUnreadLocked(now time.Time, mood pet.Mood) {
	if len(s.unreadAlerts) == 0 {
		return
	}
	if mood.Level() < pet.Curious.Level() {
		clear(s.unreadAlerts)
		return
	}
	for gen, entry := range s.unreadAlerts {
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			delete(s.unreadAlerts, gen)
		}
	}
}

func (s *session) moodAt(now time.Time) pet.Mood {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	mood := s.machine.Tick(now)
	s.pruneUnreadLocked(now, mood)
	return mood
}

func (s *session) moodAndUnread(now time.Time) (pet.Mood, int) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	mood := s.machine.Tick(now)
	s.pruneUnreadLocked(now, mood)
	return mood, len(s.unreadAlerts)
}

func (s *session) setMood(next pet.Mood, now time.Time) (bool, pet.Mood) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	shown := s.machine.Set(next, now)
	mood := s.machine.Tick(now)
	s.pruneUnreadLocked(now, mood)
	return shown, mood
}

func (p *Pipeline) recordSignal(s *session, next pet.Mood, now time.Time) (bool, pet.Mood, uint64, int) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	shown := s.machine.Set(next, now)
	mood := s.machine.Tick(now)
	var gen uint64
	if shown && next.Level() >= pet.Curious.Level() {
		gen = p.nextAlertGen.Add(1)
		if s.unreadAlerts == nil {
			s.unreadAlerts = map[uint64]unreadAlert{}
		}
		var exp time.Time
		if next == pet.Curious {
			if at, ok := s.machine.NextChange(); ok {
				exp = at
			}
		}
		s.unreadAlerts[gen] = unreadAlert{mood: next, expiresAt: exp}
	}
	s.pruneUnreadLocked(now, mood)
	return shown, mood, gen, len(s.unreadAlerts)
}

// New 建立 pipeline，補上預設值。store 為必填。
func New(cfg Config) (*Pipeline, error) {
	if cfg.Store == nil {
		return nil, errors.New("pipeline 需要 Store")
	}
	if cfg.ReviewEvery <= 0 {
		cfg.ReviewEvery = DefaultReviewEvery
	}
	if cfg.Stage1Timeout <= 0 {
		cfg.Stage1Timeout = DefaultStage1Timeout
	}
	if cfg.Stage2Timeout <= 0 {
		cfg.Stage2Timeout = DefaultStage2Timeout
	}
	if cfg.CriticTimeout <= 0 {
		cfg.CriticTimeout = DefaultCriticTimeout
	}
	if cfg.Gate == nil {
		cfg.Gate = observer.NewGate(observer.DefaultCooldown)
	}
	if cfg.Machine == nil {
		cfg.Machine = pet.DefaultMachine
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Critic == nil && cfg.LLM != nil {
		cfg.Critic = &observer.Critic{LLM: cfg.LLM}
	}
	return &Pipeline{cfg: cfg, llm: cfg.LLM, critic: cfg.Critic, sessions: map[string]*session{}}, nil
}

// SetLLM 熱切換審查管線使用的 LLM 與 Critic（執行緒安全，不中斷既有的會話狀態）。
// 切換後也會清除各會話的失敗退避時間，讓新金鑰或本機 CLI 立刻生效。
func (p *Pipeline) SetLLM(llm provider.Provider) {
	var critic Critic
	if llm != nil {
		critic = &observer.Critic{LLM: llm}
	}
	p.llmMu.Lock()
	p.llm = llm
	p.critic = critic
	p.llmMu.Unlock()

	p.mu.Lock()
	sessions := make([]*session, 0, len(p.sessions))
	for _, s := range p.sessions {
		sessions = append(sessions, s)
	}
	p.mu.Unlock()
	for _, s := range sessions {
		s.handleMu.Lock()
		s.retryAt = time.Time{}
		s.stopFailedAt = 0
		s.handleMu.Unlock()
	}
}

func (p *Pipeline) getProviders() (provider.Provider, Critic) {
	p.llmMu.RLock()
	defer p.llmMu.RUnlock()
	return p.llm, p.critic
}

// SetDefaultPreferences 更新預設偏好並立即同步到所有進行中的會話。
func (p *Pipeline) SetDefaultPreferences(prefs observer.Preferences) {
	p.mu.Lock()
	p.defaultPrefs = prefs
	sessions := make([]*session, 0, len(p.sessions))
	for _, s := range p.sessions {
		sessions = append(sessions, s)
	}
	p.mu.Unlock()
	for _, s := range sessions {
		s.stateMu.Lock()
		s.prefs = prefs
		s.stateMu.Unlock()
	}
}

// Handle 處理一個已通過 protocol 驗證的事件。模型失敗只吞掉訊號，不影響服務。
func (p *Pipeline) Handle(ctx context.Context, ev protocol.Event) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ev.SessionID == "" {
		return Result{}, errors.New("session_id 不可為空")
	}
	if ev.Type == protocol.EventSessionEnd {
		return p.endSession(ctx, ev)
	}
	s := p.session(ev.SessionID)
	s.handleMu.Lock()
	defer s.handleMu.Unlock()
	if err := p.prepare(ctx, s); err != nil {
		return p.result(s), err
	}
	if ev.Source != "" {
		s.source = ev.Source
	}
	if ev.CWD != "" {
		s.cwd = ev.CWD
	}
	if ev.TranscriptPath != "" {
		s.path = ev.TranscriptPath
	}
	if s.isIgnored() {
		return p.result(s), nil
	}
	if p.cfg.Filter.SkipSource(p.cfg.Getenv, protocol.SourceForeground) {
		s.setIgnored(true)
		return p.result(s), nil
	}
	if err := p.sync(ctx, s); err != nil {
		return p.result(s), err
	}
	if s.isIgnored() {
		return p.result(s), nil
	}
	switch ev.Type {
	case protocol.EventSessionStart:
		return p.result(s), nil
	case protocol.EventPromptSubmit:
		err := p.stage1(ctx, s, ev.Prompt)
		res := p.result(s)
		switch {
		case errors.Is(err, ErrStage1Parse):
			res.Dropped, res.Cause = "parse", err
		case err != nil:
			res.Dropped, res.Cause = "provider", err
		}
		return res, nil
	case protocol.EventToolStep:
		if int64(len(s.steps))-s.lastReview >= p.interval(s) && !p.cfg.Now().Before(s.retryAt) {
			return p.stage2(ctx, s, "step_threshold")
		}
		return p.result(s), nil
	case protocol.EventTurnStop:
		if !p.shouldReviewOnStop(s) {
			res := p.result(s)
			res.Dropped = "backoff"
			return res, nil
		}
		if n := int64(len(s.steps)); n > 0 && n == s.stopFailedAt {
			res := p.result(s)
			res.Dropped = "backoff"
			return res, nil
		}
		res, err := p.stage2(ctx, s, "turn_stop")
		if res.Cause != nil {
			s.stopFailedAt = int64(len(s.steps))
		}
		return res, err
	}
	return p.result(s), nil
}

func (p *Pipeline) endSession(ctx context.Context, ev protocol.Event) (Result, error) {
	p.mu.Lock()
	s := p.sessions[ev.SessionID]
	delete(p.sessions, ev.SessionID)
	p.mu.Unlock()
	if s == nil {
		return Result{SessionID: ev.SessionID, Mood: pet.Calm}, nil
	}
	s.handleMu.Lock()
	defer s.handleMu.Unlock()
	if ev.TranscriptPath != "" {
		s.path = ev.TranscriptPath
	}
	if err := p.sync(ctx, s); err != nil {
		return p.result(s), err
	}
	return p.result(s), nil
}

func (p *Pipeline) session(id string) *session {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil {
		s = &session{id: id, machine: p.cfg.Machine(), prefs: p.defaultPrefs}
		p.sessions[id] = s
	}
	return s
}

func (p *Pipeline) prepare(ctx context.Context, s *session) error {
	if s.loaded {
		return nil
	}
	steps, err := p.cfg.Store.Steps(ctx, s.id)
	if err != nil {
		return err
	}
	s.steps = steps
	s.lastReview = int64(len(steps))
	s.loaded = true
	return nil
}

func (p *Pipeline) sync(ctx context.Context, s *session) error {
	if s.path == "" {
		return nil
	}
	// 背景工作預設排除；SIDEEYE_IGNORE=0 等使用者覆寫與 emit 端的 BackgroundFilter 一致。
	skipBackground := p.cfg.Filter.SkipSource(p.cfg.Getenv, protocol.SourceBackground)
	normalize, ok := normalizeFor(s.source, !skipBackground)
	if !ok {
		return nil
	}
	cp, found, err := p.cfg.Store.Checkpoint(ctx, s.id, s.path)
	if err != nil {
		return err
	}
	if !found {
		cp = jsonl.Checkpoint{}
	}
	pending := make([]audit.PendingStep, 0, 8)
	ignored := false
	res, err := (jsonl.Reader{}).Sync(s.path, cp, func(line jsonl.Line) error {
		step, keep, err := normalize(line.Text)
		if err != nil || !keep {
			return nil // 壞列與雜訊不推進步數，也不卡住後續列
		}
		if step.Kind == adapter.KindSessionMeta && step.Source == protocol.SourceBackground && skipBackground {
			ignored = true
		}
		pending = append(pending, audit.PendingStep{Step: step, Fingerprint: audit.Fingerprint(line.Text)})
		return nil
	})
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("讀取 transcript %s：%w", s.path, err)
	}
	if res.Modified {
		// 掃描期間檔案被改寫，這批步驟與 checkpoint 都不可信；下一輪從頭重掃並用指紋去重。
		return nil
	}
	if ignored {
		s.setIgnored(true)
		return nil
	}
	added, err := p.cfg.Store.Commit(ctx, s.id, s.path, &res.Checkpoint, pending)
	if err != nil {
		return err
	}
	s.steps = append(s.steps, added...)
	return nil
}

// normalizeFor 依來源選正規化函式。includeBackground 只影響 Claude Code 的 isSidechain 列：
// 它們在主 transcript 內逐列丟棄，不會讓整個前景 session 被忽略。
func normalizeFor(source string, includeBackground bool) (func([]byte) (adapter.Step, bool, error), bool) {
	switch source {
	case "codex":
		return codex.Normalize, true
	case "omp":
		return omp.Normalize, true
	case "claude":
		if includeBackground {
			return claude.NormalizeAll, true
		}
		return claude.Normalize, true
	default:
		return nil, false
	}
}

func (p *Pipeline) stage1(ctx context.Context, s *session, prompt string) error {
	llm, _ := p.getProviders()
	if llm == nil {
		return nil
	}
	prefs := s.getPrefs()
	callCtx, cancel := context.WithTimeout(ctx, p.cfg.Stage1Timeout)
	defer cancel()
	resp, err := llm.Complete(callCtx, observer.BuildStage1With(p.locked(s.steps), prompt, prefs))
	if err != nil {
		return err
	}
	out, err := observer.ParseStage1([]byte(resp.Text))
	if err != nil {
		// 解析錯誤會回顯模型輸出的欄位值，不往外傳；只留固定類別。
		return ErrStage1Parse
	}
	s.setWatchlist(out.Watchlist)
	if out.HighRisk {
		s.setMood(pet.SideEye, p.cfg.Now())
	}
	return nil
}

func (p *Pipeline) stage2(ctx context.Context, s *session, reason string) (Result, error) {
	res := p.result(s)
	llm, critic := p.getProviders()
	if llm == nil || critic == nil || len(s.steps) == 0 {
		return res, nil
	}
	count := int64(len(s.steps))
	if count <= s.lastReview {
		return res, nil
	}
	prev := s.lastReview
	s.lastReview = count
	steps := p.locked(s.steps)
	prefs := s.getPrefs()
	watchlist := s.getWatchlist()
	callCtx, cancel := context.WithTimeout(ctx, p.cfg.Stage2Timeout)
	resp, err := llm.Complete(callCtx, observer.BuildStage2With(steps, watchlist, reason, prefs))
	cancel()
	if err != nil {
		// 沒審成就不能算審過：把這一段步數還回去，等退避時間過後或回合結束再審。
		s.lastReview, s.retryAt = prev, p.cfg.Now().Add(ProviderRetryBackoff)
		res.Dropped, res.Cause = "provider", err
		res.Mood, res.UnreadAlerts = s.moodAndUnread(p.cfg.Now())
		return res, nil
	}
	sig, err := observer.ParseStage2([]byte(resp.Text))
	if err != nil {
		s.lastReview, s.retryAt = prev, p.cfg.Now().Add(ProviderRetryBackoff)
		res.Dropped, res.Cause = "parse", err
		res.Mood, res.UnreadAlerts = s.moodAndUnread(p.cfg.Now())
		return res, nil
	}
	if sig.Status == observer.StatusSilent {
		res.Dropped = "silent"
		now := p.cfg.Now()
		curMood, unread := s.moodAndUnread(now)
		res.Mood, res.UnreadAlerts = curMood, unread
		// 第 1 層輕量存在感：只在回合結束、無未讀提醒、且靈敏度非克制時吐出角色點評；
		// 不改變 Dropped（仍為 silent）、不設 Signal、不改 mood，確保 sideeye eval 精準度不退化。
		if reason == "turn_stop" && sig.Murmur != "" && s.getPrefs().AllowsMurmur() && curMood.Level() < pet.Curious.Level() {
			res.Murmur = sig.Murmur
			if sig.Mood == pet.SideEye {
				res.MurmurMood = pet.SideEye
			} else {
				res.MurmurMood = pet.Calm
			}
		}
		return res, nil
	}
	s.setWatchlist(removeResolved(watchlist, sig.ResolvedWatchlistIDs))
	src := newEvidenceSource(ctx, s.steps, s.cwd, p.cfg.Diff)
	prefs = s.getPrefs()
	if err := p.cfg.Gate.CheckWithCooldown(s.id, sig, src, prefs.CooldownFor(p.cfg.Gate.Cooldown)); err != nil {
		res.Dropped = dropReason(err)
		res.Mood, res.UnreadAlerts = s.moodAndUnread(p.cfg.Now())
		return res, nil
	}
	// 靈敏度只在確定性閘門之後收斂，不繞過逐字證據、過期與 Critic
	if !prefs.AllowsSignal(sig) {
		res.Dropped = "sensitivity"
		res.Mood, res.UnreadAlerts = s.moodAndUnread(p.cfg.Now())
		return res, nil
	}
	criticCtx, criticCancel := context.WithTimeout(ctx, p.cfg.CriticTimeout)
	verdict, err := critic.Review(criticCtx, steps, sig)
	criticCancel()
	if err != nil {
		res.Dropped, res.Cause = "critic", err
		res.Mood, res.UnreadAlerts = s.moodAndUnread(p.cfg.Now())
		return res, nil
	}
	now := p.cfg.Now()
	switch verdict.Decide() {
	case observer.CriticDrop:
		res.Dropped = "critic"
		res.Mood, res.UnreadAlerts = s.moodAndUnread(now)
	case observer.CriticDowngrade:
		_, _ = s.setMood(pet.SideEye, now)
		res.Mood, res.UnreadAlerts = s.moodAndUnread(now)
		p.cfg.Gate.Mark(s.id, sig)
		res.Downgraded = true
	case observer.CriticPass:
		shown, mood, gen, unread := p.recordSignal(s, sig.Mood, now)
		res.Mood = mood
		res.UnreadAlerts = unread
		p.cfg.Gate.Mark(s.id, sig)
		if shown && sig.Mood.Level() >= pet.Curious.Level() {
			res.Signal = sig
			res.AlertGen = gen
		}
	}
	return res, nil
}

func dropReason(err error) string {
	switch {
	case errors.Is(err, observer.ErrEvidence):
		return "evidence"
	case errors.Is(err, observer.ErrStale):
		return "stale"
	case errors.Is(err, observer.ErrCooldown):
		return "cooldown"
	case errors.Is(err, observer.ErrSuppressed):
		return "suppressed"
	default:
		return "gate"
	}
}

func (p *Pipeline) locked(steps []audit.Step) []observer.LockedStep {
	out := make([]observer.LockedStep, len(steps))
	for i, step := range steps {
		out[i] = observer.LockedStep{Seq: step.Seq, Rendered: step.Rendered}
	}
	return out
}

func (p *Pipeline) interval(s *session) int64 {
	if every := s.getEvery(); every > 0 {
		return every
	}
	return p.cfg.ReviewEvery
}

// shouldReviewOnStop 在 session 處於「忽略」動態退避（s.every 大於預設步距）時，
// 回合結束也必須等累積步數達到退避間隔才呼叫 Stage 2，避免短回合每輪重複打擾。
func (p *Pipeline) shouldReviewOnStop(s *session) bool {
	if every := s.getEvery(); every > p.cfg.ReviewEvery {
		return int64(len(s.steps))-s.lastReview >= every
	}
	return true
}

func (p *Pipeline) result(s *session) Result {
	now := p.cfg.Now()
	s.stateMu.Lock()
	mood := s.machine.Tick(now)
	s.pruneUnreadLocked(now, mood)
	unread := len(s.unreadAlerts)
	ignored := s.ignored
	s.stateMu.Unlock()
	return Result{
		SessionID:    s.id,
		CWD:          s.cwd,
		Steps:        int64(len(s.steps)),
		Mood:         mood,
		UnreadAlerts: unread,
		Ignored:      ignored,
	}
}

// Ignored 回報某個 session 是否已確認為背景 worker；還沒見過的 session 為 false。
func (p *Pipeline) Ignored(sessionID string) bool {
	p.mu.Lock()
	s := p.sessions[sessionID]
	p.mu.Unlock()
	if s == nil {
		return false
	}
	return s.isIgnored()
}

// Mood 回傳某個 session 目前的 mood；session 不存在時為 calm。
func (p *Pipeline) Mood(sessionID string) pet.Mood {
	p.mu.Lock()
	s := p.sessions[sessionID]
	p.mu.Unlock()
	if s == nil {
		return pet.Calm
	}
	return s.moodAt(p.cfg.Now())
}

// Watchlist 回傳某個 session 目前的內部關注點副本。
func (p *Pipeline) Watchlist(sessionID string) []observer.WatchItem {
	p.mu.Lock()
	s := p.sessions[sessionID]
	p.mu.Unlock()
	if s == nil {
		return nil
	}
	return s.getWatchlist()
}

func removeResolved(watchlist []observer.WatchItem, ids []string) []observer.WatchItem {
	if len(ids) == 0 {
		return watchlist
	}
	drop := make(map[string]bool, len(ids))
	for _, id := range ids {
		drop[id] = true
	}
	out := make([]observer.WatchItem, 0, len(watchlist))
	for _, item := range watchlist {
		if !drop[item.ID] {
			out = append(out, item)
		}
	}
	return out
}

// UnreadAlerts 回傳某個 session 目前尚未被確認且仍活躍的告警數；session 不存在時為 0。
func (p *Pipeline) UnreadAlerts(sessionID string) int {
	p.mu.Lock()
	s := p.sessions[sessionID]
	p.mu.Unlock()
	if s == nil {
		return 0
	}
	_, unread := s.moodAndUnread(p.cfg.Now())
	return unread
}

// Ack 表示使用者看過這個 session 的提示（點開卡片或按任一回饋），mood 回到 Lv.0。
// 只取得輕量 stateMu，在慢速 LLM 審查進行中也能立即完成，不造成 /v1/feedback 逾時。
func (p *Pipeline) Ack(sessionID string) {
	p.mu.Lock()
	s := p.sessions[sessionID]
	p.mu.Unlock()
	if s == nil {
		return
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	clear(s.unreadAlerts)
	s.machine.Ack(p.cfg.Now())
}

// AckAlert 依 Pipeline 級嚴格單調遞增的告警世代確認已讀：只清除世代 <= gen 的未讀告警，
// 若同 session（或結束後重開的同 sessionID）已有更新世代的未讀告警，保持目前 mood 與 UnreadAlerts > 0，
// 絕不讓舊卡遲到的回饋透過後續 tool_step 誤清剛冒出的新告警。
func (p *Pipeline) AckAlert(sessionID string, gen uint64) {
	if gen == 0 {
		p.Ack(sessionID)
		return
	}
	p.mu.Lock()
	s := p.sessions[sessionID]
	p.mu.Unlock()
	if s == nil {
		return
	}
	now := p.cfg.Now()
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	mood := s.machine.Tick(now)
	s.pruneUnreadLocked(now, mood)
	for g := range s.unreadAlerts {
		if g <= gen {
			delete(s.unreadAlerts, g)
		}
	}
	if len(s.unreadAlerts) == 0 {
		s.machine.Ack(now)
	}
}

// SetReviewEvery 設定某個 session 的 Stage 2 步數間隔（使用者按「忽略」後的 6、10、16 步退避）。
// n 小於等於 0 恢復預設。session 尚未建立時先建立，讓退避在該 session 的第一個事件前就生效。
func (p *Pipeline) SetReviewEvery(sessionID string, n int64) {
	s := p.session(sessionID)
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.every = max(n, 0)
}

// SetPreferences 設定某個 session 的訪客偏好；之後的 Stage 1／Stage 2 都會帶上。
func (p *Pipeline) SetPreferences(sessionID string, prefs observer.Preferences) {
	s := p.session(sessionID)
	s.stateMu.Lock()
	s.prefs = prefs
	s.stateMu.Unlock()
}

// Suppress 把 topic_key 加入 Layer 2 的抑噪名單（使用者按「我原本就知道」）。
func (p *Pipeline) Suppress(topicKey string) { p.cfg.Gate.Suppress(topicKey) }

// ReviewEvery 回傳某個 session 目前生效的 Stage 2 步數間隔。
func (p *Pipeline) ReviewEvery(sessionID string) int64 {
	p.mu.Lock()
	s := p.sessions[sessionID]
	p.mu.Unlock()
	if s == nil {
		return p.cfg.ReviewEvery
	}
	return p.interval(s)
}
