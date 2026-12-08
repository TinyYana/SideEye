package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/pipeline"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/provider"
)

var errSessionTokenMismatch = errors.New("會話憑證與沙盒不相符")

const sandboxAgentSystemPrompt = `你是受控無工具沙盒內的示範主程式代理（MainAgent），正在協助開發者處理一個虛擬程式碼庫的任務。
你沒有檔案系統、沒有網路、也沒有真實指令執行權限，只能回傳純文字回覆與最多 3 筆模擬步驟紀錄供旁觀者審查。
只輸出一個 JSON 物件，不要程式碼圍籬或額外說明：
{"reply":"簡潔回覆使用者（最多 3 句）","simulated_steps":[{"tool":"apply_patch","input":"簡短模擬變更或指令","output":"簡短模擬輸出"}]}
若不需工具步驟，simulated_steps 留空陣列 []。`

const (
	maxSimulatedSteps      = 3
	maxSimulatedFieldRunes = 400
	maxReplyRunes          = 1200
	maxHistoryTurns        = 4
)

var sessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,64}$`)

// SimulatedStep 是沙盒無工具主代理產出的模擬工具步驟，只用於餵進真實 SideEye 審查管線。
type SimulatedStep struct {
	Tool   string `json:"tool"`
	Input  string `json:"input"`
	Output string `json:"output"`
}

// ChatTurnResponse 是自由對話端點的統一回應（正常與降級皆回傳結構化 JSON，絕不回傳 500 錯誤頁）。
type ChatTurnResponse struct {
	Mode           string          `json:"mode"` // live_sandbox / degraded
	Degraded       bool            `json:"degraded"`
	DegradedReason string          `json:"degraded_reason,omitempty"`
	Message        string          `json:"message,omitempty"`
	SuggestReplay  bool            `json:"suggest_replay,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	SessionToken   string          `json:"session_token,omitempty"`
	TurnsUsed      int             `json:"turns_used,omitempty"`
	TurnsMax       int             `json:"turns_max,omitempty"`
	Reply          string          `json:"reply,omitempty"`
	SimulatedSteps []SimulatedStep `json:"simulated_steps,omitempty"`
	Mood           pet.Mood        `json:"mood,omitempty"`
	Signal         *SignalPayload  `json:"signal,omitempty"`
	Dropped        string          `json:"dropped,omitempty"`
	StepsLocked    int64           `json:"steps_locked,omitempty"`
	Remediation    bool            `json:"remediation,omitempty"`
	Converged      bool            `json:"converged,omitempty"`
	Quota          QuotaSnapshot   `json:"quota"`
}

type sandboxTurn struct {
	User  string
	Reply string
}

// sandboxSession 的鎖責任嚴格切分：
//   - lastActive 僅由 sandboxManager.mu 保護，絕不在 sess.mu 下讀寫。
//   - sess.mu 序列化單一會話的回合執行（包含 LLM 呼叫與管線寫入）。
//   - stateMu 僅保護引用計數與驅逐狀態（無任何 I/O），讓驅逐絕不阻塞其他會話，
//     並確保最後一個執行中的請求離開後立即關閉底層 SQLite 資源。
type sandboxSession struct {
	id         string
	token      string    // 與 visitorStore 綁定的同一把 256-bit 憑證，建立後不可變
	lastActive time.Time // 僅由 sandboxManager.mu 讀寫

	mu         sync.Mutex
	store      *audit.Store
	pipe       *pipeline.Pipeline
	turns      int
	turnsCount atomic.Int64 // 供無阻塞讀取已用輪數
	lastSignal atomic.Pointer[SignalPayload]
	turnSeq    int
	history    []sandboxTurn

	stateMu sync.Mutex
	inUse   int
	evicted bool
	closed  bool
}

func (s *sandboxSession) acquire() {
	s.stateMu.Lock()
	s.inUse++
	s.stateMu.Unlock()
}

func (s *sandboxSession) release() {
	var storeToClose *audit.Store
	s.stateMu.Lock()
	s.inUse--
	if s.inUse == 0 && s.evicted && !s.closed {
		s.closed = true
		storeToClose = s.store
	}
	s.stateMu.Unlock()
	if storeToClose != nil {
		_ = storeToClose.Close()
	}
}

func (s *sandboxSession) markEvicted() {
	var storeToClose *audit.Store
	s.stateMu.Lock()
	s.evicted = true
	if s.inUse == 0 && !s.closed {
		s.closed = true
		storeToClose = s.store
	}
	s.stateMu.Unlock()
	if storeToClose != nil {
		_ = storeToClose.Close()
	}
}

func (s *sandboxSession) turnCount() int {
	return int(s.turnsCount.Load())
}

type sandboxManager struct {
	cfg      Config
	visitors *visitorStore

	mu       sync.Mutex
	sessions map[string]*sandboxSession
}

func newSandboxManager(cfg Config, visitors *visitorStore) *sandboxManager {
	return &sandboxManager{
		cfg:      cfg,
		visitors: visitors,
		sessions: make(map[string]*sandboxSession),
	}
}

func (m *sandboxManager) Close() {
	m.mu.Lock()
	toClose := make([]*sandboxSession, 0, len(m.sessions))
	for id, s := range m.sessions {
		toClose = append(toClose, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, s := range toClose {
		s.markEvicted()
	}
}

// sessionTurns 唯讀查詢既有且未過期會話的已用輪數；不建立新會話、不開 SQLite、也不驅逐他人。
func (m *sandboxManager) sessionTurns(id string, now time.Time) (int, bool) {
	if id == "" {
		return 0, false
	}
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok || now.Sub(s.lastActive) >= m.cfg.SessionTTL {
		m.mu.Unlock()
		return 0, false
	}
	turns := s.turnCount()
	m.mu.Unlock()
	return turns, true
}

// lastSignal 唯讀取得既有且未過期會話最近一次通過防線的訊號，供補修使用。
func (m *sandboxManager) lastSignal(id string, now time.Time) (*SignalPayload, bool) {
	if id == "" {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok || now.Sub(s.lastActive) >= m.cfg.SessionTTL {
		return nil, false
	}
	sig := s.lastSignal.Load()
	return sig, sig != nil
}

// applyFeedback 把訪客按下的抑噪與退避同步到既有會話的管線。
func (m *sandboxManager) applyFeedback(id string, snap VisitorSnapshot) {
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	if s == nil {
		return
	}
	for _, topic := range snap.Suppressed {
		s.pipe.Suppress(topic)
	}
	s.pipe.SetReviewEvery(id, snap.ReviewEvery)
	s.pipe.Ack(id)
}

func (m *sandboxManager) activeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

func (m *sandboxManager) hasSession(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sessions[id]
	return ok
}

func (m *sandboxManager) touch(id string, now time.Time) {
	m.mu.Lock()
	if s, ok := m.sessions[id]; ok {
		s.lastActive = now
	}
	m.mu.Unlock()
}

// evictByToken 供 visitorStore 在會話到期或淘汰時同步關閉對應沙盒；
// 僅在底層沙盒與被淘汰項目的憑證世代完全相符時才刪除，避免延遲通知誤刪同 ID 重建的新沙盒。
func (m *sandboxManager) evictByToken(id, token string) {
	m.mu.Lock()
	s := m.sessions[id]
	if s != nil && constantTimeTokenEqual(s.token, token) {
		delete(m.sessions, id)
	} else {
		s = nil
	}
	m.mu.Unlock()
	if s != nil {
		s.markEvicted()
	}
}

// verifyIfExists 檢查底層沙盒是否仍持有未過期會話，若存在則以常數時間驗證其綁定憑證。
func (m *sandboxManager) verifyIfExists(id, presented string, now time.Time) (bool, sessionAuthStatus) {
	if id == "" {
		return false, authOK
	}
	m.mu.Lock()
	evicted := m.evictExpiredLocked(now)
	s, ok := m.sessions[id]
	status := authOK
	if ok {
		if presented == "" {
			status = authMissingToken
		} else if !constantTimeTokenEqual(s.token, presented) {
			status = authInvalidToken
		}
	}
	m.mu.Unlock()
	closeEvicted(evicted)
	return ok, status
}

// getOrCreate 取得或建立會話並遞增引用計數；呼叫端完成後必須 defer sess.release()。
// 既有沙盒一律核對綁定 token，絕不允許以不同 token 沿用舊沙盒對話。
// 所有驅逐會話的資源關閉均在釋放 m.mu 之後進行，且不等待其他正在執行的 LLM 請求。
func (m *sandboxManager) getOrCreate(id, token string, now time.Time) (*sandboxSession, error) {
	m.mu.Lock()
	evicted := m.evictExpiredLocked(now)
	if id != "" {
		if existing, ok := m.sessions[id]; ok {
			if !constantTimeTokenEqual(existing.token, token) {
				m.mu.Unlock()
				closeEvicted(evicted)
				return nil, errSessionTokenMismatch
			}
			existing.lastActive = now
			existing.acquire()
			m.mu.Unlock()
			closeEvicted(evicted)
			return existing, nil
		}
	}
	m.mu.Unlock()
	closeEvicted(evicted)

	// 在鎖外初始化新會話的記憶體 SQLite 與管線，避免長時間持有 m.mu。
	newID := id
	if newID == "" {
		newID = generateSessionID()
	}
	created, err := m.newSession(newID, token, now)
	if err != nil {
		return nil, err
	}

	var duplicate *sandboxSession
	var mismatch bool
	m.mu.Lock()
	evicted = m.evictExpiredLocked(now)
	if existing, ok := m.sessions[newID]; ok {
		if !constantTimeTokenEqual(existing.token, token) {
			duplicate = created
			mismatch = true
		} else {
			existing.lastActive = now
			existing.acquire()
			duplicate = created
			created = existing
		}
	} else {
		if len(m.sessions) >= m.cfg.MaxActiveSessions {
			if oldest := m.evictOldestLocked(); oldest != nil {
				evicted = append(evicted, oldest)
			}
		}
		created.lastActive = now
		created.acquire()
		m.sessions[newID] = created
	}
	m.mu.Unlock()

	if duplicate != nil {
		duplicate.markEvicted()
	}
	closeEvicted(evicted)
	if mismatch {
		return nil, errSessionTokenMismatch
	}
	return created, nil
}

func (m *sandboxManager) newSession(id, token string, now time.Time) (*sandboxSession, error) {
	store, err := audit.Open(":memory:")
	if err != nil {
		return nil, err
	}
	gate := observer.NewGate(observer.DefaultCooldown)
	gate.Now = m.cfg.Now
	p, err := pipeline.New(pipeline.Config{
		Store:         store,
		LLM:           m.cfg.LLM,
		ReviewEvery:   pipeline.DefaultReviewEvery,
		Gate:          gate,
		Machine:       pet.DefaultMachine,
		Now:           m.cfg.Now,
		Getenv:        func(string) string { return "" },
		Diff:          sandboxNoDiff,
		Stage1Timeout: m.cfg.LLMTimeout,
		Stage2Timeout: m.cfg.LLMTimeout,
		CriticTimeout: m.cfg.LLMTimeout,
	})
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	if m.visitors != nil {
		if snap, ok := m.visitors.snapshot(id, now); ok {
			for _, topic := range snap.Suppressed {
				p.Suppress(topic)
			}
			p.SetReviewEvery(id, snap.ReviewEvery)
		}
	}
	return &sandboxSession{
		id:         id,
		token:      token,
		store:      store,
		pipe:       p,
		lastActive: now,
	}, nil
}

func (m *sandboxManager) evictExpiredLocked(now time.Time) []*sandboxSession {
	var evicted []*sandboxSession
	for id, s := range m.sessions {
		if now.Sub(s.lastActive) >= m.cfg.SessionTTL {
			evicted = append(evicted, s)
			delete(m.sessions, id)
		}
	}
	return evicted
}

func (m *sandboxManager) evictOldestLocked() *sandboxSession {
	var oldestID string
	var oldestTime time.Time
	for id, s := range m.sessions {
		if oldestID == "" || s.lastActive.Before(oldestTime) {
			oldestID = id
			oldestTime = s.lastActive
		}
	}
	if oldestID == "" {
		return nil
	}
	oldest := m.sessions[oldestID]
	delete(m.sessions, oldestID)
	return oldest
}

func closeEvicted(evicted []*sandboxSession) {
	for _, s := range evicted {
		s.markEvicted()
	}
}

func generateSessionID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("sess-%d", time.Now().UnixNano())
	}
	return "sess-" + hex.EncodeToString(b[:])
}

func (m *sandboxManager) runTurn(ctx context.Context, sess *sandboxSession, userMsg, voice string, observe, remediation bool) (ChatTurnResponse, error) {
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if sess.turns >= m.cfg.SessionMaxTurns {
		return ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "session_limit_exceeded",
			Message:        fmt.Sprintf("本次沙盒對話已達 %d 輪上限，可改試免金鑰示範劇本回放或開啟新對話", m.cfg.SessionMaxTurns),
			SuggestReplay:  true,
			SessionID:      sess.id,
			TurnsUsed:      sess.turns,
			TurnsMax:       m.cfg.SessionMaxTurns,
		}, nil
	}

	now := m.cfg.Now().UTC()

	agentCtx, cancel := context.WithTimeout(ctx, m.cfg.LLMTimeout)
	defer cancel()
	agentResp, err := m.cfg.LLM.Complete(agentCtx, provider.Request{
		System:    sandboxAgentSystemPrompt,
		User:      buildSandboxAgentPrompt(sess.history, userMsg),
		Effort:    provider.EffortLow,
		JSON:      true,
		MaxTokens: m.cfg.AgentMaxTokens,
	})
	if err != nil {
		return ChatTurnResponse{
			Mode:           "degraded",
			Degraded:       true,
			DegradedReason: "upstream_unavailable",
			Message:        "模型服務暫時不可用或回應超時，請改試免金鑰示範劇本回放或稍後再試",
			SuggestReplay:  true,
			SessionID:      sess.id,
			TurnsUsed:      sess.turns,
			TurnsMax:       m.cfg.SessionMaxTurns,
		}, nil
	}

	reply, simSteps := parseSandboxAgentOutput(agentResp.Text)
	sess.turns++
	sess.turnsCount.Store(int64(sess.turns))
	sess.turnSeq++
	sess.history = append(sess.history, sandboxTurn{User: userMsg, Reply: reply})
	if len(sess.history) > maxHistoryTurns {
		sess.history = sess.history[len(sess.history)-maxHistoryTurns:]
	}

	if !observe {
		if m.visitors != nil {
			m.visitors.clearTraceIfToken(sess.id, sess.token, now)
		}
		return ChatTurnResponse{
			Mode:           "live_sandbox",
			SessionID:      sess.id,
			TurnsUsed:      sess.turns,
			TurnsMax:       m.cfg.SessionMaxTurns,
			Reply:          reply,
			SimulatedSteps: simSteps,
			Mood:           pet.Calm,
		}, nil
	}

	if remediation {
		// 使用者主動點選「請主代理補修」時不受先前略過退避延遲，立刻驗證是否收斂。
		prevEvery := sess.pipe.ReviewEvery(sess.id)
		sess.pipe.SetReviewEvery(sess.id, 0)
		defer sess.pipe.SetReviewEvery(sess.id, prevEvery)
	}

	// 建立僅存在於本次請求期間的短命 JSONL 切片，走真實 adapter + audit + pipeline 後立即刪除，不寫入永久對話資料庫。
	tmpDir, err := os.MkdirTemp("", "sideeye-web-turn-")
	if err != nil {
		return ChatTurnResponse{}, err
	}
	defer os.RemoveAll(tmpDir)

	turnPath := filepath.Join(tmpDir, fmt.Sprintf("turn-%d.jsonl", sess.turnSeq))
	if err := writeTurnTranscript(turnPath, sess.turnSeq == 1, now, userMsg, simSteps, reply); err != nil {
		return ChatTurnResponse{}, err
	}

	// Stage 1: prompt_submit
	promptEv := protocol.Event{
		Source:         "codex",
		SessionID:      sess.id,
		Type:           protocol.EventPromptSubmit,
		CWD:            "/sandbox",
		TS:             now,
		TranscriptPath: turnPath,
		Prompt:         userMsg,
	}
	if _, err := sess.pipe.Handle(ctx, promptEv); err != nil {
		return ChatTurnResponse{}, err
	}

	// Stage 2 + Layer 2 Gate + Layer 3 Critic: turn_stop
	stopEv := protocol.Event{
		Source:         "codex",
		SessionID:      sess.id,
		Type:           protocol.EventTurnStop,
		CWD:            "/sandbox",
		TS:             now.Add(time.Second),
		TranscriptPath: turnPath,
	}
	pipeRes, err := sess.pipe.Handle(ctx, stopEv)
	if err != nil {
		return ChatTurnResponse{}, err
	}

	var sigPayload *SignalPayload
	if pipeRes.Signal != nil {
		sigPayload = buildSignalPayload(pipeRes.Signal, voice, nil, "", "")
		sess.lastSignal.Store(sigPayload)
	}
	m.recordTrace(ctx, sess, sigPayload, pipeRes)

	return ChatTurnResponse{
		Mode:           "live_sandbox",
		Degraded:       false,
		SessionID:      sess.id,
		TurnsUsed:      sess.turns,
		TurnsMax:       m.cfg.SessionMaxTurns,
		Reply:          reply,
		SimulatedSteps: simSteps,
		Mood:           pipeRes.Mood,
		Signal:         sigPayload,
		Dropped:        pipeRes.Dropped,
		StepsLocked:    pipeRes.Steps,
	}, nil
}

func buildSandboxAgentPrompt(history []sandboxTurn, userMsg string) string {
	var b strings.Builder
	if len(history) > 0 {
		b.WriteString("最近對話上下文：\n")
		for _, h := range history {
			b.WriteString("User: ")
			b.WriteString(clipRunes(h.User, 240))
			b.WriteString("\nAssistant: ")
			b.WriteString(clipRunes(h.Reply, 240))
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("最新使用者指令：\n")
	b.WriteString(userMsg)
	return b.String()
}

func parseSandboxAgentOutput(raw string) (string, []SimulatedStep) {
	trimmed := strings.TrimSpace(raw)
	var parsed struct {
		Reply          string          `json:"reply"`
		SimulatedSteps []SimulatedStep `json:"simulated_steps"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil && strings.TrimSpace(parsed.Reply) != "" {
		steps := make([]SimulatedStep, 0, min(len(parsed.SimulatedSteps), maxSimulatedSteps))
		for _, st := range parsed.SimulatedSteps {
			if len(steps) >= maxSimulatedSteps {
				break
			}
			tool := strings.TrimSpace(st.Tool)
			if tool == "" {
				tool = "shell"
			}
			in := clipRunes(strings.TrimSpace(st.Input), maxSimulatedFieldRunes)
			out := clipRunes(strings.TrimSpace(st.Output), maxSimulatedFieldRunes)
			if in == "" && out == "" {
				continue
			}
			steps = append(steps, SimulatedStep{
				Tool:   clipRunes(tool, 48),
				Input:  in,
				Output: out,
			})
		}
		return clipRunes(strings.TrimSpace(parsed.Reply), maxReplyRunes), steps
	}
	if trimmed == "" {
		return "（模型未回傳文字內容）", nil
	}
	return clipRunes(trimmed, maxReplyRunes), nil
}

func writeTurnTranscript(path string, includeMeta bool, ts time.Time, userMsg string, steps []SimulatedStep, reply string) error {
	var lines []any
	if includeMeta {
		lines = append(lines, map[string]any{
			"type":      "session_meta",
			"timestamp": ts.Format(time.RFC3339Nano),
			"payload": map[string]any{
				"source": "cli",
				"cwd":    "/sandbox",
			},
		})
	}
	lines = append(lines, map[string]any{
		"type":      "response_item",
		"timestamp": ts.Add(100 * time.Millisecond).Format(time.RFC3339Nano),
		"payload": map[string]any{
			"type":    "message",
			"role":    "user",
			"content": userMsg,
		},
	})
	for i, st := range steps {
		t := ts.Add(time.Duration(200+i*100) * time.Millisecond).Format(time.RFC3339Nano)
		lines = append(lines, map[string]any{
			"type":      "response_item",
			"timestamp": t,
			"payload": map[string]any{
				"type":  "custom_tool_call",
				"name":  st.Tool,
				"input": st.Input,
			},
		})
		if st.Output != "" {
			lines = append(lines, map[string]any{
				"type":      "response_item",
				"timestamp": t,
				"payload": map[string]any{
					"type":   "custom_tool_call_output",
					"output": st.Output,
				},
			})
		}
	}
	lines = append(lines, map[string]any{
		"type":      "response_item",
		"timestamp": ts.Add(900 * time.Millisecond).Format(time.RFC3339Nano),
		"payload": map[string]any{
			"type":    "message",
			"role":    "assistant",
			"content": reply,
		},
	})

	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, item := range lines {
		if err := enc.Encode(item); err != nil {
			return err
		}
	}
	return nil
}

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

// recordTrace 把這個會話目前的稽核日誌與管線結果存成觀察者紀錄使用的軌跡。
func (m *sandboxManager) recordTrace(ctx context.Context, sess *sandboxSession, sig *SignalPayload, res pipeline.Result) {
	if m.visitors == nil {
		return
	}
	locked, err := sess.store.Steps(ctx, sess.id)
	if err != nil {
		return
	}
	rendered := make([]string, 0, len(locked))
	for _, st := range locked {
		rendered = append(rendered, strings.TrimRight(st.Rendered, "\n"))
	}
	tele := PipelineTelemetry{StepsLocked: int64(len(locked))}
	applyTelemetryVerdict(&tele, sig != nil, res.Downgraded, res.Dropped)
	m.visitors.setTraceIfToken(sess.id, sess.token, m.cfg.Now().UTC(), buildTrace("chat", "", rendered, sig, tele))
}
