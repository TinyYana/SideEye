package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TinyYana/SideEye/assets"
	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/pet"
	"github.com/TinyYana/SideEye/internal/protocol"
	"github.com/TinyYana/SideEye/internal/tui"
)

// multiPresenter 把事件與狀態同步廣播給本機 liveState 與實際輸出（桌面 GUI 或日誌記錄器）。
type multiPresenter struct {
	live  *liveState
	items []presenter
}

func (m multiPresenter) Present(c ledger.Card) {
	if c.FindingID == "" && m.live != nil {
		c.FindingID = m.live.NextFindingID()
	}
	for _, p := range m.items {
		p.Present(c)
	}
}
func (m multiPresenter) Observe(s string, mood pet.Mood) {
	for _, p := range m.items {
		p.Observe(s, mood)
	}
}
func (m multiPresenter) Activity(s string, act pet.Activity) {
	for _, p := range m.items {
		p.Activity(s, act)
	}
}
func (m multiPresenter) Notice(text string, glance bool) {
	for _, p := range m.items {
		p.Notice(text, glance)
	}
}
func (m multiPresenter) Murmur(text string) {
	for _, p := range m.items {
		p.Murmur(text)
	}
}

const (
	maxClaimableFindings = 64
	maxConsumedFindings  = 256
)

type claimableEntry struct {
	card ledger.Card
	seq  uint64
}

type inFlightClaim struct {
	done chan struct{}
	err  error
}

// liveState 是桌面 GUI、無頭 serve、OMP Widget 與 sideeye tui 共用的單一即時桌寵狀態源。
// 所有讀寫都受 mu 保護，確保 go test -race 零資料競態。
type liveState struct {
	mu             sync.Mutex
	now            func() time.Time
	pack           *tui.Pack
	m              *pet.Machine
	bootID         string
	rev            uint64
	findingSeq     uint64
	lastMood       pet.Mood
	session        string
	busy           map[string]time.Time
	working        bool
	bubbleKind     string
	bubbleText     string
	bubbleTag      string
	bubbleSeverity string
	bubbleExpires  time.Time
	noteGlance     bool
	talkUntil      time.Time
	findingID      string
	findingCard    *ledger.Card
	claimableSeq   uint64
	claimable      map[string]claimableEntry
	claiming       map[string]*inFlightClaim
	consumedSeq    uint64
	consumed       map[string]uint64
}

func newBootID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
}

func newLiveState(charDir string) *liveState {
	var pack *tui.Pack
	if charDir != "" {
		if loaded, err := tui.LoadDir(charDir); err == nil {
			pack = loaded
		}
	}
	if pack == nil {
		pack, _ = tui.Parse(assets.DefaultTUI)
	}
	return &liveState{
		now:       time.Now,
		pack:      pack,
		m:         pet.DefaultMachine(),
		bootID:    newBootID(),
		lastMood:  pet.Calm,
		busy:      map[string]time.Time{},
		claimable: map[string]claimableEntry{},
		claiming:  map[string]*inFlightClaim{},
		consumed:  map[string]uint64{},
		rev:       1,
	}
}

// NextFindingID 產生帶 boot 前綴的唯一 FindingID，確保 liveState 與桌面 GUI 持有同一張卡片世代識別。
func (l *liveState) NextFindingID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nextFindingIDLocked()
}

func (l *liveState) nextFindingIDLocked() string {
	l.findingSeq++
	return fmt.Sprintf("%s-%d", l.bootID, l.findingSeq)
}

func (l *liveState) Observe(session string, mood pet.Mood) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cur, _ := l.pruneLocked(now)
	if session != l.session && mood.Level() < cur.Level() {
		return
	}
	changed := l.session != session || cur != mood
	l.session = session
	if cur != mood {
		l.m.Ack(now)
		l.m.Set(mood, now)
		l.lastMood = l.m.Tick(now)
		if l.findingCard != nil && l.lastMood.Level() < pet.Curious.Level() {
			l.clearFindingFieldsLocked()
		}
	}
	if changed {
		l.rev++
	}
}

func (l *liveState) Activity(session string, act pet.Activity) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	prev := l.workingLocked(now)
	switch act {
	case pet.ActWorking:
		l.busy[session] = now.Add(pet.WorkingTTL)
	case pet.ActFinished:
		if until, ok := l.busy[session]; ok && until.After(now.Add(pet.FinishGrace)) {
			l.busy[session] = now.Add(pet.FinishGrace)
		}
	case pet.ActLeft:
		delete(l.busy, session)
	}
	next := l.workingLocked(now)
	l.working = next
	if prev != next {
		l.rev++
	}
}

func (l *liveState) Notice(text string, glance bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.pruneLocked(now)
	if l.findingCard != nil {
		return // 有未處理正式告警時便箋讓路
	}
	l.bubbleKind = "notice"
	l.bubbleText = text
	l.bubbleTag = ""
	l.bubbleSeverity = ""
	l.bubbleExpires = now.Add(pet.NoteHold)
	l.noteGlance = glance
	l.talkUntil = now.Add(1200 * time.Millisecond)
	l.rev++
}

func (l *liveState) Murmur(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	mood, _ := l.pruneLocked(now)
	if l.findingCard != nil || mood.Level() >= pet.Curious.Level() {
		return
	}
	l.bubbleKind = "murmur"
	l.bubbleText = text
	l.bubbleTag = ""
	l.bubbleSeverity = ""
	l.bubbleExpires = now.Add(pet.MurmurHold)
	l.noteGlance = false
	talk := time.Duration(utf8.RuneCountInString(text)) * 75 * time.Millisecond
	l.talkUntil = now.Add(min(max(talk, 600*time.Millisecond), 1800*time.Millisecond))
	l.rev++
}

func (l *liveState) Present(c ledger.Card) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cur, _ := l.pruneLocked(now)
	if c.FindingID == "" {
		c.FindingID = l.nextFindingIDLocked()
	}
	cp := c
	l.rememberClaimableLocked(cp)
	if c.SessionID != l.session && c.Signal.Mood.Level() < cur.Level() {
		return
	}
	l.session = c.SessionID
	l.m.Ack(now)
	l.m.Set(c.Signal.Mood, now)
	l.lastMood = l.m.Tick(now)
	l.findingID = cp.FindingID
	l.findingCard = &cp
	l.bubbleKind = "alert"
	l.bubbleText = strings.TrimSpace(c.Signal.HookLine)
	if l.bubbleText == "" {
		l.bubbleText = strings.TrimSpace(c.Signal.Title)
	}
	l.bubbleTag = c.Signal.Tag
	l.bubbleSeverity = c.Signal.Severity
	if exp, ok := l.m.NextChange(); ok {
		l.bubbleExpires = exp
	} else {
		l.bubbleExpires = time.Time{}
	}
	l.noteGlance = false
	talk := time.Duration(utf8.RuneCountInString(l.bubbleText)) * 80 * time.Millisecond
	l.talkUntil = now.Add(min(max(talk, 800*time.Millisecond), 2400*time.Millisecond))
	l.rev++
}

// DismissFinding 僅當對應 FindingID 仍待認領或為目前顯示告警時才標記消費，絕不依 session_id 誤殺新卡。
func (l *liveState) DismissFinding(findingID string) {
	if findingID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, busy := l.claiming[findingID]; busy {
		return
	}
	_, inClaimable := l.claimable[findingID]
	isActive := l.findingCard != nil && l.findingID == findingID
	if !inClaimable && !isActive {
		return
	}
	delete(l.claimable, findingID)
	l.markConsumedLocked(findingID)
	if isActive {
		l.clearFindingLocked(l.now())
	}
}

func (l *liveState) rememberClaimableLocked(c ledger.Card) {
	if c.FindingID == "" {
		return
	}
	l.claimableSeq++
	l.claimable[c.FindingID] = claimableEntry{card: c, seq: l.claimableSeq}
	for len(l.claimable) > maxClaimableFindings {
		var oldestID string
		var oldestSeq uint64
		for id, entry := range l.claimable {
			if _, busy := l.claiming[id]; busy {
				continue
			}
			if id == l.findingID && len(l.claimable) > 1 {
				continue
			}
			if oldestID == "" || entry.seq < oldestSeq {
				oldestID = id
				oldestSeq = entry.seq
			}
		}
		if oldestID == "" {
			break
		}
		delete(l.claimable, oldestID)
	}
}

func (l *liveState) markConsumedLocked(id string) {
	if id == "" {
		return
	}
	l.consumedSeq++
	l.consumed[id] = l.consumedSeq
	for len(l.consumed) > maxConsumedFindings {
		var oldestID string
		var oldestSeq uint64
		for cid, seq := range l.consumed {
			if oldestID == "" || seq < oldestSeq {
				oldestID = cid
				oldestSeq = seq
			}
		}
		if oldestID == "" {
			break
		}
		delete(l.consumed, oldestID)
	}
}

func (l *liveState) clearFindingFieldsLocked() {
	l.findingID = ""
	l.findingCard = nil
	if l.bubbleKind == "alert" {
		l.bubbleKind = ""
		l.bubbleText = ""
		l.bubbleTag = ""
		l.bubbleSeverity = ""
		l.bubbleExpires = time.Time{}
	}
}

func (l *liveState) clearFindingLocked(now time.Time) {
	l.clearFindingFieldsLocked()
	l.m.Ack(now)
	l.lastMood = l.m.Tick(now)
	l.rev++
}

func (l *liveState) workingLocked(now time.Time) bool {
	active := false
	for id, until := range l.busy {
		if now.Before(until) {
			active = true
		} else {
			delete(l.busy, id)
		}
	}
	return active
}

func (l *liveState) pruneLocked(now time.Time) (pet.Mood, bool) {
	mood := l.m.Tick(now)
	bumped := false
	// 對齊 pet.Controller：curious 在 4s 到期降級為 side_eye（1.5s）再降回 calm，
	// 隨之收起短氣泡與暫時卡片；只有 alert 會持續停留直到使用者回饋或明確清除。
	if l.findingCard != nil && mood.Level() < pet.Curious.Level() {
		l.clearFindingFieldsLocked()
		bumped = true
	}
	if mood != l.lastMood {
		l.lastMood = mood
		bumped = true
	}
	if (l.bubbleKind == "notice" || l.bubbleKind == "murmur") && !l.bubbleExpires.IsZero() && !now.Before(l.bubbleExpires) {
		l.bubbleKind = ""
		l.bubbleText = ""
		l.bubbleTag = ""
		l.bubbleSeverity = ""
		l.bubbleExpires = time.Time{}
		l.noteGlance = false
		bumped = true
	}
	working := l.workingLocked(now)
	if working != l.working {
		l.working = working
		bumped = true
	}
	if bumped {
		l.rev++
	}
	return mood, working
}

// Snapshot 產生當下的完整 TUI 狀態與 Go 端統一渲染好的半塊字符 ANSI 行陣列。
func (l *liveState) Snapshot(cols int, compact, blink bool, hintMode string) protocol.TUIState {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	mood, working := l.pruneLocked(now)

	shownMood := mood
	if shownMood == pet.Calm && l.findingCard == nil && (working || l.noteGlance) {
		shownMood = pet.SideEye
	}

	frame := "idle_open"
	switch {
	case l.findingCard != nil && shownMood == pet.Alert:
		frame = "alert"
	case l.findingCard != nil && shownMood == pet.Curious:
		frame = "curious"
	case shownMood == pet.SideEye:
		frame = "side_eye"
	case l.bubbleKind != "" && now.Before(l.talkUntil):
		frame = "talk_open"
	case blink:
		frame = "idle_blink"
	}

	bubble := protocol.BubbleState{
		Kind:     l.bubbleKind,
		Text:     l.bubbleText,
		Tag:      l.bubbleTag,
		Severity: l.bubbleSeverity,
	}
	if !l.bubbleExpires.IsZero() {
		exp := l.bubbleExpires.UTC()
		bubble.ExpiresAt = &exp
	}

	var finding *protocol.FindingSummary
	if l.findingCard != nil {
		s := l.findingCard.Signal
		ev := make([]protocol.FindingEvidence, 0, len(s.Evidence))
		for _, item := range s.Evidence {
			ev = append(ev, protocol.FindingEvidence{Kind: item.Kind, Ref: item.Ref, Quote: item.Quote})
		}
		finding = &protocol.FindingSummary{
			ID:           l.findingID,
			SessionID:    l.findingCard.SessionID,
			TopicKey:     s.TopicKey,
			Tag:          s.Tag,
			Attribution:  s.Attribution,
			Severity:     s.Severity,
			Mood:         string(s.Mood),
			HookLine:     s.HookLine,
			Title:        s.Title,
			ExplainMD:    s.ExplainMD,
			VerifyAction: s.VerifyAction,
			Evidence:     ev,
		}
	}

	alertHint := "輸入 /sideeye 查看證據"
	switch hintMode {
	case "tui":
		alertHint = "Enter 查看證據  1歸檔 2忽略 3已知 4誤報"
	case "none":
		alertHint = ""
	}

	var lines []string
	usedCompact := compact
	if l.pack != nil {
		lines, usedCompact = l.pack.RenderWidget(tui.WidgetOptions{
			Cols:    cols,
			Compact: compact,
			Mood:    string(shownMood),
			Frame:   frame,
			Working: working,
			Bubble: tui.WidgetBubble{
				Kind:     bubble.Kind,
				Text:     bubble.Text,
				Tag:      bubble.Tag,
				Severity: bubble.Severity,
			},
			AlertHint: alertHint,
		})
	}

	return protocol.TUIState{
		Rev:     l.rev,
		Mood:    string(shownMood),
		Frame:   frame,
		Working: working,
		Bubble:  bubble,
		Finding: finding,
		Lines:   lines,
		Compact: usedCompact,
	}
}

var (
	errFindingNotFound       = errors.New("找不到對應的待處理訊號")
	errFindingAlreadyHandled = errors.New("訊號已處理")
)

// ClaimFeedback 在鎖內原子認領 finding_id、執行帳本回饋，成功後消費該 ID 並條件式收起當前告警氣泡。
// 待認領卡片（claimable）與視覺氣泡的 4 秒自動淡出解耦，即使 curious 視覺氣泡已降回 calm 或被新卡覆蓋，
// 只要該 finding_id 尚未被消費且仍在有界佇列內，第一次回饋仍可成功寫入帳本。
// 若同一個 finding_id 正在寫入中，併發呼叫會在鎖外等待單次寫入完成並同步結果：
// 寫入成功才回傳 errFindingAlreadyHandled（不重複寫帳本），失敗則退回可認領並將錯誤回傳給雙方，
// 避免桌面 GUI 在另一側帳本失敗回滾前誤把卡片當成已完成而無聲關閉。
func (l *liveState) ClaimFeedback(ctx context.Context, findingID string, act ledger.Action, apply func(context.Context, ledger.Card, ledger.Action) error) error {
	if findingID == "" {
		return errFindingNotFound
	}
	l.mu.Lock()
	l.pruneLocked(l.now())
	if inflight, busy := l.claiming[findingID]; busy {
		l.mu.Unlock()
		select {
		case <-inflight.done:
			if inflight.err != nil {
				return inflight.err
			}
			return errFindingAlreadyHandled
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if _, done := l.consumed[findingID]; done {
		l.mu.Unlock()
		return errFindingAlreadyHandled
	}
	entry, ok := l.claimable[findingID]
	if !ok {
		l.mu.Unlock()
		return errFindingNotFound
	}
	flight := &inFlightClaim{done: make(chan struct{})}
	l.claiming[findingID] = flight
	card := entry.card
	l.mu.Unlock()

	err := apply(ctx, card, act)

	l.mu.Lock()
	delete(l.claiming, findingID)
	flight.err = err
	if err != nil {
		close(flight.done)
		l.mu.Unlock()
		return err
	}
	delete(l.claimable, findingID)
	l.markConsumedLocked(findingID)
	if l.findingID == findingID {
		l.clearFindingLocked(l.now())
	}
	close(flight.done)
	l.mu.Unlock()
	return nil
}

func (l *liveState) handleTUIState(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cols := 80
	if raw := q.Get("cols"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			cols = min(max(n, 20), 240)
		}
	}
	compact := q.Get("compact") == "1" || q.Get("compact") == "true"
	blink := q.Get("blink") == "1" || q.Get("blink") == "true"
	hint := q.Get("hint")
	state := l.Snapshot(cols, compact, blink, hint)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(state)
}

func (l *liveState) handleFeedback(submit func(context.Context, string, ledger.Action) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := protocol.ParseFeedback(r.Body)
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "回饋請求過大", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "回饋請求不合法", http.StatusBadRequest)
			return
		}
		err = submit(r.Context(), req.FindingID, ledger.Action(req.Action))
		if errors.Is(err, errFindingAlreadyHandled) {
			http.Error(w, "訊號已處理", http.StatusConflict)
			return
		}
		if errors.Is(err, errFindingNotFound) {
			http.Error(w, "訊號已處理或不存在", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "寫入帳本失敗", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "action": req.Action})
	}
}
