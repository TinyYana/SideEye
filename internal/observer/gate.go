package observer

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// DefaultCooldown 是同一根因或同一 Ref 的最短重複間隔，對應 DESIGN_SYSTEM.md 的 90 秒氣泡節流。
const DefaultCooldown = 90 * time.Second

// Layer 2 的三類攔截原因。呼叫端用 errors.Is 分流統計，不解析字串。
var (
	ErrEvidence = errors.New("逐字證據核對失敗")
	ErrStale    = errors.New("引用狀態已過期")
	ErrCooldown = errors.New("重複提醒仍在冷卻期")
	// ErrSuppressed 代表使用者已對這個 topic_key 按過「我原本就知道」。
	ErrSuppressed = errors.New("使用者已標記知情")
)

// EvidenceSource 提供 Layer 2 的確定性輸入：Ref 指到的原文，以及引用狀態是否已失效。
type EvidenceSource interface {
	// Text 回傳 ref 指到的稽核日誌 payload 或 git diff；第二個回傳值為 false 代表 ref 不存在。
	// transcript 只回傳實質內容，不回傳 [STEP k] 與角色樣板，避免引用只落在樣板上。
	Text(kind, ref string) (string, bool)
	// Stale 回報該證據引用的狀態是否已被後續步驟改變。錯誤一律視為攔截。
	Stale(ev Evidence) (bool, error)
}

// Gate 是 Layer 2 的 Go 確定性驗證閘門，不經過模型。
type Gate struct {
	Cooldown time.Duration
	Now      func() time.Time

	mu         sync.Mutex
	seen       map[string]time.Time
	suppressed map[string]bool // 正規化後的 topic_key；跨 session、永久有效
}

// NewGate 建立閘門；cooldown 小於等於 0 時使用 DefaultCooldown。
func NewGate(cooldown time.Duration) *Gate {
	if cooldown <= 0 {
		cooldown = DefaultCooldown
	}
	return &Gate{Cooldown: cooldown, Now: time.Now, seen: map[string]time.Time{}, suppressed: map[string]bool{}}
}

// Check 依序做逐字證據與過期檢查，再確認同一 session 沒有仍在冷卻期的重複。
// 通過後由呼叫端在實際送出提醒時 Mark。
func (g *Gate) Check(sessionID string, sig *Stage2, src EvidenceSource) error {
	return g.CheckWithCooldown(sessionID, sig, src, g.Cooldown)
}

// CheckWithCooldown 與 Check 相同，但這次檢查用呼叫端指定的冷卻（積極提醒縮短）。
// 逐字證據與過期檢查完全不受影響。
func (g *Gate) CheckWithCooldown(sessionID string, sig *Stage2, src EvidenceSource, cooldown time.Duration) error {
	if sig == nil || sig.Status != StatusSignal {
		return nil
	}
	if src == nil {
		return fmt.Errorf("%w：沒有證據來源", ErrEvidence)
	}
	for i, ev := range sig.Evidence {
		quote, ok := quoteForMatch(ev)
		if !ok {
			return fmt.Errorf("%w：evidence[%d] quote 過短或只有稽核樣板", ErrEvidence, i)
		}
		text, ok := src.Text(ev.Kind, ev.Ref)
		if !ok || !strings.Contains(text, quote) {
			return fmt.Errorf("%w：evidence[%d] %q 不在 %s %q", ErrEvidence, i, quote, ev.Kind, ev.Ref)
		}
		stale, err := src.Stale(ev)
		if err != nil {
			return fmt.Errorf("%w：evidence[%d]：%v", ErrStale, i, err)
		}
		if stale {
			return fmt.Errorf("%w：evidence[%d] %s %q", ErrStale, i, ev.Kind, ev.Ref)
		}
	}
	if g.Suppressed(sig.TopicKey) {
		return fmt.Errorf("%w：%s", ErrSuppressed, NormalizeKey(sig.TopicKey))
	}
	return g.cooldown(sessionID, sig, cooldown)
}

// Suppress 把 topic_key 加入抑噪名單：使用者按「我原本就知道」之後，該主題不再出聲。
// 名單由呼叫端在啟動時從帳本載回，不依賴行程存活。
func (g *Gate) Suppress(topicKey string) {
	key := NormalizeKey(topicKey)
	if key == "" {
		return
	}
	g.mu.Lock()
	g.suppressed[key] = true
	g.mu.Unlock()
}

// Suppressed 回報 topic_key 是否在抑噪名單。
func (g *Gate) Suppressed(topicKey string) bool {
	key := NormalizeKey(topicKey)
	g.mu.Lock()
	defer g.mu.Unlock()
	return key != "" && g.suppressed[key]
}

// Mark 記錄一次已實際送出的提醒。Critic 吞掉的候選不佔用冷卻期。
func (g *Gate) Mark(sessionID string, sig *Stage2) {
	if sig == nil || sig.Status != StatusSignal {
		return
	}
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prune(now)
	for _, key := range cooldownKeys(sessionID, sig) {
		g.seen[key] = now
	}
}

// cooldown 只檢查，不記錄。
func (g *Gate) cooldown(sessionID string, sig *Stage2, window time.Duration) error {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prune(now)
	for _, key := range cooldownKeys(sessionID, sig) {
		if at, ok := g.seen[key]; ok && now.Sub(at) < window {
			return fmt.Errorf("%w：%s", ErrCooldown, key)
		}
	}
	return nil
}

func (g *Gate) prune(now time.Time) {
	for key, at := range g.seen {
		if now.Sub(at) >= g.Cooldown {
			delete(g.seen, key)
		}
	}
}

func (g *Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func cooldownKeys(sessionID string, sig *Stage2) []string {
	session := strings.TrimSpace(sessionID)
	keys := make([]string, 0, 1+len(sig.Evidence))
	if sig.TopicKey != "" {
		keys = append(keys, "session:"+session+":topic:"+normalizeKey(sig.TopicKey))
	}
	for _, ev := range sig.Evidence {
		keys = append(keys, "session:"+session+":ref:"+normalizeKey(ev.Kind)+":"+normalizeKey(ev.Ref))
	}
	return keys
}

// NormalizeKey 讓大小寫與多餘空白的變體命中同一個鍵；帳本用同一個函式存抑噪名單。
func NormalizeKey(s string) string { return normalizeKey(s) }

// normalizeKey 讓同一 session 內的大小寫與多餘空白變體命中同一個冷卻鍵。
func normalizeKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}
