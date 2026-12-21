package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/server"
)

const (
	DefaultOmpMaxConcurrent = 2
	DefaultOmpTurnTimeout   = 90 * time.Second
	DefaultOmpTurnMaxCost   = 0.20
	maxStepOutputRunes      = 1500
	maxStepInputRunes       = 160
)

// AgentStep 是真實 omp 的一個工具步驟（read/edit/write/grep/glob/run_tests）。
type AgentStep struct {
	ID      string `json:"id,omitempty"`
	Tool    string `json:"tool"`
	Input   string `json:"input,omitempty"`
	Output  string `json:"output,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
	Path    string `json:"path,omitempty"`
	Diff    string `json:"diff,omitempty"`
}

// streamEvent 是 NDJSON 串流的一行：text、step、mood、files、done。
type streamEvent struct {
	Event  string            `json:"event"`
	Delta  string            `json:"delta,omitempty"`
	Step   *AgentStep        `json:"step,omitempty"`
	Mood   pet.Mood          `json:"mood,omitempty"`
	Files  []FileDiff        `json:"files,omitempty"`
	Result *ChatTurnResponse `json:"result,omitempty"`
}

// turnRunner 是單一回合的執行器。正式實作是 ompRuntime（真實 omp 子程序）；
// 測試以替身取代，其餘 session、token、配額與預算骨架共用。
type turnRunner interface {
	runTurn(ctx context.Context, sess *sandboxSession, userMsg, voice string, observe, remediation bool, emit func(streamEvent)) (ChatTurnResponse, error)
}

// turnCostUpperBound 讓 runLiveTurn 以真實 omp 回合的上界預留預算。
func (rt *ompRuntime) turnCostUpperBound(observe bool) float64 {
	return OmpTurnCostUpperBoundUSD(rt.turnMaxCost, observe)
}

// OmpTurnCostUpperBoundUSD 是單輪真實 omp 回合（含觀察者三階段）的成本上界，供事前原子預留。
// 組成：omp 自己的 --max-cost、最後一個進行中請求可能的超支，以及觀察者 Stage 1/2 與 Critic 的最壞情況。
func OmpTurnCostUpperBoundUSD(agentMaxCost float64, observe bool) float64 {
	if agentMaxCost <= 0 {
		agentMaxCost = DefaultOmpTurnMaxCost
	}
	total := agentMaxCost + stageUpperBoundUSD(262144, 4096)
	if observe {
		total += stageUpperBoundUSD(65536, 512) + stageUpperBoundUSD(65536, 1024) + stageUpperBoundUSD(65536, 256)
	}
	return roundUSD(total)
}

// ompRuntime 持有整個伺服器共用的 omp 設定、loopback 模型代理與併發上限。
type ompRuntime struct {
	m            *sandboxManager
	bin          string
	root         string
	goBin        string
	goPath       string
	bwrapBin     string
	requireBwrap bool
	boxesMu      sync.Mutex
	owned        map[string]bool
	proxy        *ompProxy
	sem          chan struct{}
	queue        chan struct{}
	queueWait    time.Duration
	logger       *slog.Logger

	turnTimeout time.Duration
	turnMaxCost float64
	extraEnv    []string // 僅測試：附加到子程序環境（替身行程用）

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// prewarmDone 在 GOCACHE 預熱結束（成功、失敗或被 Close 取消）或根本不預熱時關閉。
	// 回合在啟動 omp 前等它，避免首位回合的 run_tests 與冷預熱併發編譯同一個空快取而撞到 15s 上限。
	prewarmDone chan struct{}
}

// newOmpRuntime 在 omp 與上游都已設定時建立執行環境；回傳 (nil, nil) 代表沒有設定，應走回放降級。
func newOmpRuntime(cfg Config, m *sandboxManager, logger *slog.Logger) (*ompRuntime, error) {
	if cfg.OmpBin == "" || cfg.Upstream == nil {
		return nil, nil
	}
	if err := ompBinUsable(cfg.OmpBin); err != nil {
		return nil, fmt.Errorf("SIDEEYE_WEB_OMP_BIN %s", err)
	}
	// 真實金鑰只存在這個行程裡：先讓同 uid 的其他行程讀不到 /proc/<pid>/environ 與記憶體。
	hardenProcess()
	root, err := resolveOmpWorkRoot(cfg.OmpWorkDir)
	if err != nil {
		return nil, err
	}
	if err := prepareOmpWorkRoot(root); err != nil {
		return nil, err
	}
	// 啟動時掃除上一個行程留下的 session 目錄：目前行程尚未建立任何 session，殘留的一律無人擁有。
	if n, err := sweepOmpWorkRoot(root, cfg.Now(), 0); err != nil {
		logger.Warn("omp_sweep_failed", slog.Int("removed", n))
	}
	proxy, err := newOmpProxy(cfg.Upstream)
	if err != nil {
		return nil, err
	}
	goBin := cfg.OmpGoBin
	if goBin == "" {
		if p, err := exec.LookPath("go"); err == nil {
			goBin = p
		}
	}
	goPath := "/usr/bin:/bin"
	if goBin != "" {
		goPath = filepath.Dir(goBin) + ":" + goPath
	}
	maxConc := cfg.OmpMaxConcurrent
	if maxConc <= 0 {
		maxConc = DefaultOmpMaxConcurrent
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt := &ompRuntime{
		m: m, bin: cfg.OmpBin, root: root, goBin: goBin, goPath: goPath, proxy: proxy,
		bwrapBin: cfg.BwrapBin, requireBwrap: cfg.RequireBwrap, owned: make(map[string]bool),
		queue: make(chan struct{}, max(8, 2*maxConc)), queueWait: cfg.OmpQueueWait,
		sem: make(chan struct{}, maxConc), logger: logger,
		turnTimeout: cfg.OmpTurnTimeout, turnMaxCost: cfg.OmpTurnMaxCostUSD,
		ctx: ctx, cancel: cancel,
	}
	if rt.turnTimeout <= 0 {
		rt.turnTimeout = DefaultOmpTurnTimeout
	}
	if rt.turnMaxCost <= 0 {
		rt.turnMaxCost = DefaultOmpTurnMaxCost
	}
	rt.prewarmDone = make(chan struct{})
	if cfg.ompNoPrewarm {
		close(rt.prewarmDone)
	} else {
		rt.wg.Add(1)
		go func() {
			defer rt.wg.Done()
			defer close(rt.prewarmDone)
			rt.prewarm()
		}()
	}
	rt.wg.Add(1)
	go func() { defer rt.wg.Done(); rt.sweepLoop(5 * time.Minute) }()
	return rt, nil
}

func (rt *ompRuntime) Close() {
	rt.cancel()
	rt.wg.Wait()
	rt.proxy.Close()
	if !rt.m.cfg.ompNoPrewarm {
		_ = os.RemoveAll(filepath.Join(rt.root, ".warm"))
	}
}

// tryAcquire 只在沒有空位時占用排隊名額，等待期間不預扣配額。
func (rt *ompRuntime) tryAcquire(ctx context.Context) (func(), bool) {
	select {
	case rt.sem <- struct{}{}:
	default:
		if rt.queueWait <= 0 {
			return nil, false
		}
		select {
		case rt.queue <- struct{}{}:
			defer func() { <-rt.queue }()
		default:
			return nil, false
		}
		timer := time.NewTimer(rt.queueWait)
		defer timer.Stop()
		select {
		case rt.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, false
		case <-rt.ctx.Done():
			return nil, false
		case <-timer.C:
			return nil, false
		}
	}
	release := func() { <-rt.sem }
	if ctx.Err() != nil || rt.ctx.Err() != nil {
		release()
		return nil, false
	}
	return release, true
}

// waitPrewarm 等預熱結束才放行回合。受請求 ctx、伺服器關閉與單回合時限約束，不會無限卡住；
// 回傳錯誤時呼叫端尚未啟動任何子程序，也沒有任何模型花費，預留額度會以零花費結算。
func (rt *ompRuntime) waitPrewarm(ctx context.Context) error {
	select {
	case <-rt.prewarmDone:
		return nil
	default:
	}
	timer := time.NewTimer(rt.turnTimeout)
	defer timer.Stop()
	select {
	case <-rt.prewarmDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-rt.ctx.Done():
		return errors.New("伺服器關閉中")
	case <-timer.C:
		return errors.New("快取預熱逾時")
	}
}

// ompGoTestEnv 是預熱與 omp_guard.js 的 run_tests 共用的 go 環境。
// 影響編譯快取命中的變數（PATH 內的工具鏈、GOFLAGS、CGO_ENABLED、GOTOOLCHAIN、GO111MODULE、GOPROXY、GOSUMDB）
// 必須與 omp_guard.js 的 testEnv 完全一致，否則預熱的快取在 run_tests 時會整批失效；
// TestOmpPrewarmEnvMatchesGuardTestEnv 逐項比對。HOME、GOPATH 不進快取鍵，GOMAXPROCS 與 LANG 只影響執行。
func ompGoTestEnv(goPath, home, cache, gopath string) []string {
	return []string{"PATH=" + goPath, "HOME=" + home, "GOCACHE=" + cache, "GOPATH=" + gopath,
		"GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly", "GO111MODULE=on", "CGO_ENABLED=0"}
}

// prewarm 只用內嵌範本建立快取種子，各 session 首次測試時獨立複製。預先編譯範例專案的測試，避免第一位訪客在小核心主機上 go test 冷啟動逾時。
func (rt *ompRuntime) prewarm() {
	if rt.goBin == "" {
		return
	}
	warm := filepath.Join(rt.root, ".warm")
	if err := os.RemoveAll(warm); err != nil {
		return
	}
	if err := os.Mkdir(warm, 0o700); err != nil {
		return
	}

	if err := copyOmpTemplate(warm); err != nil {
		return
	}
	cache := filepath.Join(warm, ".cache")
	_ = os.MkdirAll(cache, 0o700)
	ctx, cancel := context.WithTimeout(rt.ctx, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, rt.goBin, "test", "-count=1", "-timeout=60s", "./...")
	cmd.Dir = warm
	cmd.Env = ompGoTestEnv(rt.goPath, warm, cache, filepath.Join(warm, "gopath"))
	setProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			killProcessGroup(cmd.Process.Pid)
		}
		return nil
	}
	_ = cmd.Run() // 範例專案有一個刻意失敗的測試：結果不重要，目的是填滿快取。
}

// ompSession 是單一訪客 session 的 omp 狀態：隔離目錄、模型憑證，以及（觀察者開啟時）本機的真實 SideEye 核心。
type ompSession struct {
	rt    *ompRuntime
	sess  *sandboxSession
	box   *ompBox
	key   string
	calls *atomic.Int64

	coreMu   sync.Mutex
	core     *server.Server
	loopStop chan struct{}
	loopDone chan struct{}
	cur      atomic.Pointer[ompTurn]
	ompSID   string
}

func (rt *ompRuntime) newSession(sess *sandboxSession) (*ompSession, error) {
	rt.boxesMu.Lock()
	defer rt.boxesMu.Unlock()
	box, err := newOmpBox(rt.root, sess.id)
	if err != nil {
		return nil, err
	}
	key, calls := rt.proxy.register()
	if err := box.writeModelsConfig(rt.proxy.baseURL(), key); err != nil {
		rt.proxy.revoke(key)
		_ = box.remove()
		return nil, err
	}
	rt.owned[sess.id] = true
	return &ompSession{rt: rt, sess: sess, box: box, key: key, calls: calls}, nil
}

// redact 把宿主路徑換成穩定的虛擬路徑，避免任何本機目錄結構出現在前端、稽核渲染或觀察者紀錄。
func (o *ompSession) redact(s string) string {
	if s == "" {
		return s
	}
	s = strings.ReplaceAll(s, o.box.workspace(), "/workspace")
	if real, err := filepath.EvalSymlinks(o.box.workspace()); err == nil && real != o.box.workspace() {
		s = strings.ReplaceAll(s, real, "/workspace")
	}
	s = strings.ReplaceAll(s, o.box.dir, "/sandbox")
	return s
}

// close 終止核心、撤銷模型憑證並完整清理 session 目錄。可重複呼叫。
func (o *ompSession) close() {
	o.coreMu.Lock()
	core, stop, done := o.core, o.loopStop, o.loopDone
	o.core, o.loopStop, o.loopDone = nil, nil, nil
	o.coreMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
	if core != nil {
		_ = core.Close()
	}
	o.rt.proxy.revoke(o.key)
	o.rt.boxesMu.Lock()
	defer o.rt.boxesMu.Unlock()
	delete(o.rt.owned, o.sess.id)
	if err := o.box.remove(); err != nil {
		o.rt.logger.Warn("omp_box_remove_failed", slog.String("reason", "remove"))
	}
}

// ensureCore 啟動這個 session 專屬的真實 SideEye 事件伺服器（loopback、Bearer Token、runtime.json 0600），
// 並開始把官方 omp 擴充送來的事件交給真實的 pipeline。
func (o *ompSession) ensureCore() error {
	o.coreMu.Lock()
	defer o.coreMu.Unlock()
	if o.core != nil {
		return nil
	}
	core, err := server.Start(server.Options{RuntimePath: o.box.runtimePath()})
	if err != nil {
		return err
	}
	o.core = core
	o.loopStop = make(chan struct{})
	o.loopDone = make(chan struct{})
	go o.loop(core, o.loopStop, o.loopDone)
	return nil
}

func (o *ompSession) loop(core *server.Server, stop, done chan struct{}) {
	defer close(done)
	for {
		select {
		case <-stop:
			return
		case ev := <-core.Events():
			o.dispatch(ev)
		}
	}
}

// ompTurn 是進行中回合的共享狀態：事件迴圈與子程序讀取執行緒都會寫入。
type ompTurn struct {
	ctx      context.Context
	emitFn   func(streamEvent)
	emitMu   sync.Mutex
	stopOnce sync.Once
	stopSeen chan struct{}

	mu       sync.Mutex
	lastMood pet.Mood
	mid      *observer.Stage2
	stop     pipeline.Result
	events   int
	args     map[string]json.RawMessage // tool_start 的參數；tool_end 事件本身不帶 args
}

func (t *ompTurn) setArgs(id string, a json.RawMessage) {
	t.mu.Lock()
	t.args[id] = a
	t.mu.Unlock()
}

func (t *ompTurn) getArgs(id string) json.RawMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.args[id]
}

func (t *ompTurn) emit(ev streamEvent) {
	if t.emitFn == nil {
		return
	}
	t.emitMu.Lock()
	defer t.emitMu.Unlock()
	t.emitFn(ev)
}

// dispatch 把官方擴充送來的真實事件交給 pipeline。pipeline 以 SideEye 的 session id 為鍵，
// 這樣訪客的回饋退避與抑噪（以 session id 套用）對真實事件同樣生效。
func (o *ompSession) dispatch(ev protocol.Event) {
	ev.SessionID = o.sess.id
	t := o.cur.Load()
	ctx := context.Background()
	if t != nil {
		ctx = t.ctx
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*o.rt.m.cfg.LLMTimeout)
		defer cancel()
	}
	if ev.Type == protocol.EventTurnStop && t != nil {
		t.stopOnce.Do(func() {
			res, _ := o.sess.pipe.Handle(ctx, ev)
			t.mu.Lock()
			t.stop = res
			t.mu.Unlock()
			t.noteMood(res.Mood)
			close(t.stopSeen)
		})
		return
	}
	res, _ := o.sess.pipe.Handle(ctx, ev)
	if t != nil {
		t.mu.Lock()
		t.events++
		if res.Signal != nil {
			t.mid = res.Signal
		}
		t.mu.Unlock()
		t.noteMood(res.Mood)
	}
}

func (t *ompTurn) noteMood(m pet.Mood) {
	if m == "" {
		return
	}
	t.mu.Lock()
	changed := m != t.lastMood
	t.lastMood = m
	t.mu.Unlock()
	if changed {
		t.emit(streamEvent{Event: "mood", Mood: m})
	}
}

func stepInput(tool string, args json.RawMessage) (input, path string) {
	var a map[string]any
	_ = json.Unmarshal(args, &a)
	str := func(k string) string { s, _ := a[k].(string); return s }
	switch tool {
	case "run_tests":
		return "go test ./...", ""
	case "grep":
		return strings.TrimSpace(str("pattern") + " " + str("path")), str("path")
	default:
		p := str("path")
		return p, p
	}
}

// runTurn 以真實 omp 子程序執行一輪：先預留預算（由呼叫端完成），再隔離啟動、串流事件、
// 把官方擴充的事件交給真實核心，最後依實際 usage 回報並清理子程序。
func (rt *ompRuntime) runTurn(ctx context.Context, sess *sandboxSession, userMsg, voice string, observe, remediation bool, emit func(streamEvent)) (ChatTurnResponse, error) {
	m := rt.m
	sess.mu.Lock()
	defer sess.mu.Unlock()

	base := ChatTurnResponse{SessionID: sess.id, TurnsUsed: sess.turns, TurnsMax: m.cfg.SessionMaxTurns}
	if sess.turns >= m.cfg.SessionMaxTurns {
		base.Mode, base.Degraded, base.DegradedReason, base.SuggestReplay = "degraded", true, "session_limit_exceeded", true
		base.Message = fmt.Sprintf("這段對話用完 %d 輪了，可以改試體驗任務，或重新整理開一段新的", m.cfg.SessionMaxTurns)
		return base, nil
	}
	if err := rt.waitPrewarm(ctx); err != nil {
		return ChatTurnResponse{}, err
	}
	o := sess.omp.Load()
	if o == nil {
		created, err := rt.newSession(sess)
		if err != nil {
			return ChatTurnResponse{}, err
		}
		sess.omp.Store(created)
		o = created
	}
	if observe {
		if err := o.ensureCore(); err != nil {
			return ChatTurnResponse{}, err
		}
	}
	now := m.cfg.Now().UTC()
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	sess.setAbort(cancel)
	defer sess.setAbort(nil)

	t := &ompTurn{ctx: turnCtx, emitFn: emit, stopSeen: make(chan struct{}), args: map[string]json.RawMessage{}}
	if observe {
		o.cur.Store(t)
		defer o.cur.Store(nil)
	}
	if remediation {
		prev := sess.pipe.ReviewEvery(sess.id)
		sess.pipe.SetReviewEvery(sess.id, 0)
		defer sess.pipe.SetReviewEvery(sess.id, prev)
	}

	before := snapshotWorkspace(o.box.workspace())
	known := before
	callsBefore := o.calls.Load()
	meter := turnMeterFromContext(ctx)
	var (
		replyBuf   strings.Builder
		steps      []AgentStep
		usageCount int64
	)
	onEvent := func(ev ompEvent) {
		switch ev.Kind {
		case "session":
			o.ompSID = ev.SessionID
		case "text":
			replyBuf.WriteString(ev.Text)
			t.emit(streamEvent{Event: "text", Delta: o.redact(ev.Text)})
		case "tool_start":
			t.setArgs(ev.ToolID, ev.Args)
		case "tool_end":
			input, path := stepInput(ev.Tool, t.getArgs(ev.ToolID))
			step := AgentStep{ID: ev.ToolID, Tool: ev.Tool, IsError: ev.IsError, Path: path,
				Input:  clipRunes(o.redact(input), maxStepInputRunes),
				Output: clipRunes(o.redact(ev.Text), maxStepOutputRunes)}
			if (ev.Tool == "edit" || ev.Tool == "write") && !ev.IsError {
				after := snapshotWorkspace(o.box.workspace())
				var diffs []string
				for _, d := range diffSnapshots(known, after) {
					diffs = append(diffs, d.Diff)
				}
				step.Diff = strings.Join(diffs, "\n")
				known = after
			}
			steps = append(steps, step)
			t.emit(streamEvent{Event: "step", Step: &step})
		case "usage":
			usageCount++
			if meter != nil {
				meter.record((float64(ev.Prompt)*safePromptUSDPerMillionTokens+float64(ev.Completion)*safeCompletionUSDPerMillionTokens)/1_000_000.0, false)
			}
		}
	}
	res := runOmpTurn(turnCtx, ompRunParams{
		Bin: rt.bin, Box: o.box, Prompt: userMsg, Observe: observe,
		MaxCost: rt.turnMaxCost, MaxTime: rt.turnTimeout,
		GoBin: rt.goBin, GoPath: rt.goPath, BwrapBin: rt.bwrapBin, RequireBwrap: rt.requireBwrap, StubEnv: rt.extraEnv,
	}, onEvent)

	// 帳務：子程序有發出但沒回報 usage 的模型請求（逾時、被殺、上游錯誤）一律保守保留預扣。
	if meter != nil {
		if o.calls.Load()-callsBefore > usageCount || res.TimedOut || res.Canceled {
			meter.record(0, true)
		}
	}
	if !res.Started {
		rt.logger.Warn("omp_start_failed")
		return ChatTurnResponse{}, errors.New("omp 無法啟動")
	}

	var pipeRes pipeline.Result
	var sig *observer.Stage2
	if observe {
		o.settleStop(t, sess)
		t.mu.Lock()
		pipeRes = t.stop
		sig = pipeRes.Signal
		if sig == nil && pipeRes.Dropped != "silent" {
			sig = t.mid
		}
		t.mu.Unlock()
	}

	after := snapshotWorkspace(o.box.workspace())
	files := diffSnapshots(before, after)
	if len(files) > 0 {
		t.emit(streamEvent{Event: "files", Files: files})
	}

	sess.turns++
	sess.turnsCount.Store(int64(sess.turns))
	sess.turnSeq++

	reply := clipRunes(strings.TrimSpace(o.redact(replyBuf.String())), 4000)
	resp := ChatTurnResponse{
		Mode: "live_omp", SessionID: sess.id, TurnsUsed: sess.turns, TurnsMax: m.cfg.SessionMaxTurns,
		Reply: reply, Steps: steps, Files: files, Mood: pet.Calm,
	}
	if res.TimedOut || (res.ExitErr != nil && reply == "" && len(steps) == 0) {
		reason := "upstream_unavailable"
		if res.TimedOut {
			reason = "agent_timeout"
		}
		rt.logger.Warn("omp_turn_failed", slog.String("reason", ompCleanError(res)))
		resp.Mode, resp.Degraded, resp.DegradedReason, resp.SuggestReplay = "degraded", true, reason, true
		resp.Message = "主代理這一輪沒在時限內做完，稍後再試，或先看預錄的體驗任務"
		return resp, nil
	}
	if !observe {
		if m.visitors != nil {
			m.visitors.clearTraceIfToken(sess.id, sess.token, now)
		}
		return resp, nil
	}

	var sigPayload *SignalPayload
	if sig != nil {
		sigPayload = o.redactSignal(buildSignalPayload(sig, voice, nil, "", ""))
		sess.lastSignal.Store(sigPayload)
	}
	m.recordTrace(ctx, sess, sigPayload, pipeRes)
	resp.Mood = pipeRes.Mood
	if sig != nil && resp.Mood == "" {
		resp.Mood = sig.Mood
	}
	resp.Signal = sigPayload
	if sigPayload == nil && pipeRes.Murmur != "" {
		resp.Murmur = o.redact(pipeRes.Murmur)
		resp.MurmurMood = pipeRes.MurmurMood
	}
	resp.Dropped = pipeRes.Dropped
	resp.StepsLocked = pipeRes.Steps
	return resp, nil
}

// settleStop 在子程序結束後確保這一輪的 turn_stop 被真實核心處理恰好一次。
// 實測：官方擴充的事件是 150ms 上限的 fire-and-forget（為了絕不拖慢宿主），行程在 agent_end 後立刻結束時，
// turn_stop 與 session_end 會來不及送出。此時由橋接層依 omp 串流的真實 agent_end 補送一次 turn_stop，
// 與擴充送來的共用同一個 sync.Once，絕不重複審查或重複計費。
func (o *ompSession) settleStop(t *ompTurn, sess *sandboxSession) {
	deadline := time.Now().Add(3 * time.Second)
	// 給擴充送出的最後幾個事件一點抵達時間，再確認佇列已清空。
	time.Sleep(150 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case <-t.stopSeen:
			return
		default:
		}
		o.coreMu.Lock()
		core := o.core
		o.coreMu.Unlock()
		if core == nil || len(core.Events()) == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	select {
	case <-t.stopSeen:
		return
	default:
	}
	o.dispatchSynthetic(t)
}

func (o *ompSession) dispatchSynthetic(t *ompTurn) {
	ev := protocol.Event{
		Source: "omp", SessionID: o.sess.id, Type: protocol.EventTurnStop,
		CWD: o.box.workspace(), TS: o.rt.m.cfg.Now().UTC(), TranscriptPath: o.box.sessionFile(),
	}
	t.stopOnce.Do(func() {
		res, _ := o.sess.pipe.Handle(t.ctx, ev)
		t.mu.Lock()
		t.stop = res
		t.mu.Unlock()
		t.noteMood(res.Mood)
		close(t.stopSeen)
	})
}

func (o *ompSession) redactSignal(p *SignalPayload) *SignalPayload {
	if p == nil {
		return nil
	}
	r := o.redact
	out := *p
	out.HookLine, out.Title = r(p.HookLine), r(p.Title)
	out.WhatHappened, out.WhyItMatters = r(p.WhatHappened), r(p.WhyItMatters)
	out.ExplainMD, out.VerifyAction = r(p.ExplainMD), r(p.VerifyAction)
	out.Evidence = make([]observer.Evidence, len(p.Evidence))
	for i, e := range p.Evidence {
		e.Quote = r(e.Quote)
		out.Evidence[i] = e
	}
	if len(p.HookLines) > 0 {
		out.HookLines = make(map[string]string, len(p.HookLines))
		for k, v := range p.HookLines {
			out.HookLines[k] = r(v)
		}
	}
	return &out
}

// Keep a box registered through finalization: an evicted turn may still be draining.
func (rt *ompRuntime) sweepLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	m := rt.m
	for {
		select {
		case <-rt.ctx.Done():
			return
		case <-ticker.C:
			now := m.cfg.Now()
			if v := m.visitors; v != nil {
				v.mu.Lock()
				_, expired := v.lookupLocked("", now, false)
				v.mu.Unlock()
				v.notifyEvicted(expired)
			}
			m.mu.Lock()
			evicted := m.evictExpiredLocked(now)
			m.mu.Unlock()
			closeEvicted(evicted)
			rt.boxesMu.Lock()
			n, err := sweepUnusedBoxes(rt.root, now, m.cfg.SessionTTL, rt.owned)
			rt.boxesMu.Unlock()
			if err != nil {
				rt.logger.Warn("omp_sweep_failed", slog.Int("removed", n))
			}
		}
	}
}
