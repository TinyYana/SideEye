package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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
)

var errSessionTokenMismatch = errors.New("會話憑證與沙盒不相符")

var sessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,64}$`)

// ChatTurnResponse 是自由對話端點的統一回應（正常與降級皆回傳結構化 JSON，絕不回傳 500 錯誤頁）。
type ChatTurnResponse struct {
	Mode           string         `json:"mode"` // live_omp / degraded
	Degraded       bool           `json:"degraded"`
	DegradedReason string         `json:"degraded_reason,omitempty"`
	Message        string         `json:"message,omitempty"`
	SuggestReplay  bool           `json:"suggest_replay,omitempty"`
	SessionID      string         `json:"session_id,omitempty"`
	SessionToken   string         `json:"session_token,omitempty"`
	TurnsUsed      int            `json:"turns_used,omitempty"`
	TurnsMax       int            `json:"turns_max,omitempty"`
	Reply          string         `json:"reply,omitempty"`
	Steps          []AgentStep    `json:"steps,omitempty"`
	Files          []FileDiff     `json:"files,omitempty"`
	Mood           pet.Mood       `json:"mood,omitempty"`
	Signal         *SignalPayload `json:"signal,omitempty"`
	Murmur         string         `json:"murmur,omitempty"`
	MurmurMood     pet.Mood       `json:"murmur_mood,omitempty"`
	Dropped        string         `json:"dropped,omitempty"`
	StepsLocked    int64          `json:"steps_locked,omitempty"`
	Remediation    bool           `json:"remediation,omitempty"`
	Converged      bool           `json:"converged,omitempty"`
	Quota          QuotaSnapshot  `json:"quota"`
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
	omp        atomic.Pointer[ompSession] // 真實 omp 的隔離目錄與本機核心；沒有啟用時為 nil

	stateMu sync.Mutex
	inUse   int
	evicted bool
	closed  bool
	abort   context.CancelFunc // 進行中回合的取消函式；驅逐與伺服器關閉時用來終止子程序
	onClose func()             // 完整釋放後通知管理員（供 Server.Close 等待零殘留）
}

// setAbort 登記或清除進行中回合的取消函式。
func (s *sandboxSession) setAbort(fn context.CancelFunc) {
	s.stateMu.Lock()
	s.abort = fn
	s.stateMu.Unlock()
}

// finalize 釋放這個會話的全部資源：SQLite、真實 omp 子程序殘留、本機核心與整個隔離目錄。
// 只在最後一個進行中請求離開後、且已被驅逐時執行恰好一次。
func (s *sandboxSession) finalize() {
	_ = s.store.Close()
	if o := s.omp.Load(); o != nil {
		o.close()
	}
	if s.onClose != nil {
		s.onClose()
	}
}

func (s *sandboxSession) acquire() {
	s.stateMu.Lock()
	s.inUse++
	s.stateMu.Unlock()
}

func (s *sandboxSession) release() {
	s.stateMu.Lock()
	s.inUse--
	fin := s.inUse == 0 && s.evicted && !s.closed
	if fin {
		s.closed = true
	}
	s.stateMu.Unlock()
	if fin {
		s.finalize()
	}
}

func (s *sandboxSession) markEvicted() {
	s.stateMu.Lock()
	s.evicted = true
	abort := s.abort
	fin := s.inUse == 0 && !s.closed
	if fin {
		s.closed = true
	}
	s.stateMu.Unlock()
	if abort != nil {
		abort() // 終止進行中的 omp 子程序；請求離開後由 release 完成清理
	}
	if fin {
		s.finalize()
	}
}

func (s *sandboxSession) turnCount() int {
	return int(s.turnsCount.Load())
}

type sandboxManager struct {
	cfg      Config
	visitors *visitorStore
	runner   turnRunner // nil 代表即時對話未啟用（沒有 omp），一律降級到回放

	live sync.WaitGroup // 尚未完整釋放的會話數，Close 用來確認零殘留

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
	// 等所有會話完整釋放（子程序已終止、隔離目錄已刪除）；進行中的回合已被取消，通常很快。
	done := make(chan struct{})
	go func() { m.live.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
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
	m.live.Add(1)
	return &sandboxSession{
		id:         id,
		token:      token,
		store:      store,
		pipe:       p,
		lastActive: now,
		onClose:    m.live.Done,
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
	redact := func(s string) string { return s }
	if o := sess.omp.Load(); o != nil {
		redact = o.redact
	}
	for _, st := range locked {
		rendered = append(rendered, redact(strings.TrimRight(st.Rendered, "\n")))
	}
	tele := PipelineTelemetry{StepsLocked: int64(len(locked))}
	applyTelemetryVerdict(&tele, sig != nil, res.Downgraded, res.Dropped)
	m.visitors.setTraceIfToken(sess.id, sess.token, m.cfg.Now().UTC(), buildTrace("chat", "", rendered, sig, tele))
}
