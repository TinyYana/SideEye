package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TinyYana/SideEye/internal/observer"
)

// 動態退避步距，與決策帳本一致：忽略一次 6 到 10，再忽略一次到 16，之後停在 16。
// 預設沒有忽略時為 6（pipeline.DefaultReviewEvery）。
var backoffSteps = [3]int64{6, 10, 16}

const (
	maxSuppressedTopics = 16
	maxTraceSteps       = 40
	maxExcerptRunes     = 240
)

// TraceEvidence 是一筆已通過逐字核對的證據，附上稽核日誌裡對應的那一行。
type TraceEvidence struct {
	Ref      string `json:"ref"`
	Quote    string `json:"quote"`
	Verbatim bool   `json:"verbatim"`
	Excerpt  string `json:"excerpt,omitempty"`
}

// TraceSignal 是通過全部防線的訊號摘要。
type TraceSignal struct {
	Tag      string `json:"tag"`
	TopicKey string `json:"topic_key"`
	Severity string `json:"severity"`
	Mood     string `json:"mood"`
	HookLine string `json:"hook_line"`
}

// SessionTrace 是觀察者紀錄抽屜顯示的判定軌跡，由真實稽核日誌與管線結果組成。
type SessionTrace struct {
	Source     string            `json:"source"` // task / chat
	ScenarioID string            `json:"scenario_id,omitempty"`
	AuditSteps []string          `json:"audit_steps"`
	Evidence   []TraceEvidence   `json:"evidence"`
	Signal     *TraceSignal      `json:"signal,omitempty"`
	Telemetry  PipelineTelemetry `json:"telemetry"`
}

// VisitorSnapshot 是某個訪客會話目前的回饋與退避狀態。
type VisitorSnapshot struct {
	SessionID    string           `json:"session_id"`
	Suppressed   []string         `json:"suppressed_topics"`
	BackoffLevel int              `json:"backoff_level"`
	ReviewEvery  int64            `json:"review_every"`
	BackoffSteps [3]int64         `json:"backoff_steps"`
	Feedback     map[string]int64 `json:"feedback"`
	Trace        *SessionTrace    `json:"trace,omitempty"`
}

type visitorState struct {
	token              string
	suppressed         map[string]bool
	dismissLevel       int
	replayPendingSteps int64
	feedback           map[string]int64
	trace              *SessionTrace // 寫入後不可再修改，只整個替換
	lastSeen           time.Time
}

type sessionAuthStatus int

const (
	authCreated sessionAuthStatus = iota
	authOK
	authMissingToken
	authInvalidToken
)

const sessionTokenBytes = 32

var dummyTokenBytes = make([]byte, sessionTokenBytes*2)

func generateSessionToken() string {
	b := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// visitorStore 保存每個訪客會話的抑噪、退避與最近一次軌跡。只在記憶體，數量與存活時間都有上限。
type visitorStore struct {
	mu  sync.Mutex
	m   map[string]*visitorState
	max int
	ttl time.Duration
}

func newVisitorStore(max int, ttl time.Duration) *visitorStore {
	return &visitorStore{m: make(map[string]*visitorState), max: max, ttl: ttl}
}

func reviewEveryFor(level int) int64 {
	if level < 0 {
		level = 0
	}
	if level >= len(backoffSteps) {
		level = len(backoffSteps) - 1
	}
	return backoffSteps[level]
}

// update 取得或建立狀態並在持鎖下執行 fn。會先清掉過期項目，超過上限時驅逐最久沒用的。
func (v *visitorStore) update(id string, now time.Time, fn func(*visitorState)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.lookupLocked(id, now, true)
	st.lastSeen = now
	fn(st)
}

func (v *visitorStore) lookupLocked(id string, now time.Time, create bool) *visitorState {
	for k, s := range v.m {
		if now.Sub(s.lastSeen) >= v.ttl {
			delete(v.m, k)
		}
	}
	if st, ok := v.m[id]; ok {
		return st
	}
	if !create {
		return nil
	}
	if len(v.m) >= v.max {
		var oldest string
		var oldestAt time.Time
		for k, s := range v.m {
			if oldest == "" || s.lastSeen.Before(oldestAt) {
				oldest, oldestAt = k, s.lastSeen
			}
		}
		delete(v.m, oldest)
	}
	st := &visitorState{token: generateSessionToken(), suppressed: map[string]bool{}, feedback: map[string]int64{}}
	v.m[id] = st
	return st
}

func (v *visitorStore) snapshot(id string, now time.Time) (VisitorSnapshot, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.lookupLocked(id, now, false)
	if st == nil {
		return VisitorSnapshot{}, false
	}
	return snapshotOf(id, st), true
}

func snapshotOf(id string, st *visitorState) VisitorSnapshot {
	topics := make([]string, 0, len(st.suppressed))
	for k := range st.suppressed {
		topics = append(topics, k)
	}
	sort.Strings(topics)
	fb := make(map[string]int64, len(st.feedback))
	for k, n := range st.feedback {
		fb[k] = n
	}
	return VisitorSnapshot{
		SessionID:    id,
		Suppressed:   topics,
		BackoffLevel: st.dismissLevel,
		ReviewEvery:  reviewEveryFor(st.dismissLevel),
		BackoffSteps: backoffSteps,
		Feedback:     fb,
		Trace:        st.trace,
	}
}

func (v *visitorStore) setTrace(id string, now time.Time, tr *SessionTrace) {
	v.update(id, now, func(st *visitorState) { st.trace = tr })
}

// clearTrace 在 SideEye 關閉時清除既有軌跡，且不為不存在的會話建立新項目。
func (v *visitorStore) clearTrace(id string, now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if st := v.lookupLocked(id, now, false); st != nil {
		st.trace = nil
		st.lastSeen = now
	}
}

// verifyIfExists 在不建立新會話的前提下，若 id 已存在則以常數時間驗證 X-SideEye-Token。
// 供所有會話端點在扣配額或變更狀態之前先行阻擋未授權存取。
func (v *visitorStore) verifyIfExists(id, presented string, now time.Time) (bool, string, sessionAuthStatus) {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.lookupLocked(id, now, false)
	if st == nil {
		return false, "", authOK
	}
	if presented == "" {
		_ = subtle.ConstantTimeCompare(dummyTokenBytes, []byte(presented))
		return true, "", authMissingToken
	}
	if !constantTimeTokenEqual(st.token, presented) {
		return true, "", authInvalidToken
	}
	st.lastSeen = now
	return true, st.token, authOK
}

// authorizeOrCreate 對既有會話強制常數時間憑證驗證；若會話尚未建立，則簽發一把全新 256-bit 憑證。
// 每個 session_id 在記憶體生命週期內永遠綁定同一把憑證，絕不對未帶正確憑證的請求重發。
func (v *visitorStore) authorizeOrCreate(id, presented string, now time.Time) (string, sessionAuthStatus) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if st := v.lookupLocked(id, now, false); st != nil {
		if presented == "" {
			_ = subtle.ConstantTimeCompare(dummyTokenBytes, []byte(presented))
			return "", authMissingToken
		}
		if !constantTimeTokenEqual(st.token, presented) {
			return "", authInvalidToken
		}
		st.lastSeen = now
		return st.token, authOK
	}
	st := v.lookupLocked(id, now, true)
	st.lastSeen = now
	return st.token, authCreated
}

// pendingReplaySteps 回傳該會話自上次預錄審查後累積的未審查步數。
func (v *visitorStore) pendingReplaySteps(id string, now time.Time) int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.lookupLocked(id, now, false)
	if st == nil {
		return 0
	}
	return st.replayPendingSteps
}

// recordReplaySteps 更新預錄任務的退避累積步數：已執行審查就歸零，因退避暫緩則把本次步數加上去。
func (v *visitorStore) recordReplaySteps(id string, steps int64, reviewed bool, now time.Time) {
	v.update(id, now, func(st *visitorState) {
		if reviewed {
			st.replayPendingSteps = 0
		} else if steps > 0 {
			st.replayPendingSteps += steps
		}
	})
}

// verifySnapshot 以常數時間比對會話憑證，通過才回傳該會話的觀察者紀錄快照。
func (v *visitorStore) verifySnapshot(id, presented string, now time.Time) (VisitorSnapshot, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.lookupLocked(id, now, false)
	if st == nil {
		_ = subtle.ConstantTimeCompare(dummyTokenBytes, []byte(presented))
		return VisitorSnapshot{}, false
	}
	if !constantTimeTokenEqual(st.token, presented) {
		return VisitorSnapshot{}, false
	}
	st.lastSeen = now
	return snapshotOf(id, st), true
}

func constantTimeTokenEqual(expected, presented string) bool {
	if len(expected) == 0 || len(expected) != len(presented) {
		_ = subtle.ConstantTimeCompare(dummyTokenBytes, []byte(presented))
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(presented)) == 1
}

// reviewEvery 回傳該會話目前生效的審查步距；不存在時回傳預設步距。
func (v *visitorStore) reviewEvery(id string, now time.Time) int64 {
	snap, ok := v.snapshot(id, now)
	if !ok {
		return reviewEveryFor(0)
	}
	return snap.ReviewEvery
}

// suppressedTopics 回傳該會話已抑噪的 topic_key，供新建管線時載入閘門。
func (v *visitorStore) suppressedTopics(id string, now time.Time) []string {
	snap, ok := v.snapshot(id, now)
	if !ok {
		return nil
	}
	return snap.Suppressed
}

// applyFeedback 記錄一次回饋動作並回傳更新後的狀態；錯誤碼非空代表被拒絕。
func (v *visitorStore) applyFeedback(id, action, topic string, now time.Time) (VisitorSnapshot, string) {
	var snap VisitorSnapshot
	var reject string
	v.update(id, now, func(st *visitorState) {
		if action == "knew_this" {
			key := observer.NormalizeKey(topic)
			last := ""
			if st.trace != nil && st.trace.Signal != nil {
				last = observer.NormalizeKey(st.trace.Signal.TopicKey)
			}
			if key == "" || key != last {
				reject = "unknown_topic"
				return
			}
			if !st.suppressed[key] && len(st.suppressed) >= maxSuppressedTopics {
				reject = "too_many_topics"
				return
			}
			st.suppressed[key] = true
		}
		if action == "dismiss" && st.dismissLevel < len(backoffSteps)-1 {
			st.dismissLevel++
		}
		st.feedback[action]++
		snap = snapshotOf(id, st)
	})
	return snap, reject
}

// buildTrace 把真實稽核日誌與管線結果整理成抽屜顯示的軌跡。
func buildTrace(source, scenarioID string, steps []string, sig *SignalPayload, tele PipelineTelemetry) *SessionTrace {
	if len(steps) > maxTraceSteps {
		steps = steps[len(steps)-maxTraceSteps:]
	}
	tr := &SessionTrace{Source: source, ScenarioID: scenarioID, AuditSteps: append([]string(nil), steps...), Telemetry: tele, Evidence: []TraceEvidence{}}
	if sig == nil {
		return tr
	}
	tr.Signal = &TraceSignal{Tag: sig.Tag, TopicKey: sig.TopicKey, Severity: sig.Severity, Mood: string(sig.Mood), HookLine: sig.HookLine}
	for _, ev := range sig.Evidence {
		te := TraceEvidence{Ref: ev.Ref, Quote: ev.Quote, Verbatim: true} // 能走到這裡代表閘門已逐字核對通過
		if seq, ok := parseReplayStepSeq(ev.Ref); ok {
			prefix := "[STEP " + strconv.FormatInt(seq, 10) + "]"
			for _, line := range steps {
				if strings.HasPrefix(line, prefix) {
					te.Excerpt = clipRunes(line, maxExcerptRunes)
					break
				}
			}
		}
		tr.Evidence = append(tr.Evidence, te)
	}
	return tr
}
