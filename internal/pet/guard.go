package pet

import "sync"

// FocusGuard 是桌寵鍵盤守衛的狀態機，邏輯移植自 internal/spike/windowprobe（macOS 實測見
// MYGO_SPIKE_NOTES.md 7.5）：桌寵取得鍵盤後，等滑鼠放開且卡片沒有開啟，才把鍵盤還給原 app。
//
// 每次取得鍵盤產生新的代數（gen），計時器只對自己那一代有效；失去鍵盤、開卡都讓舊代數作廢。
// 按住狀態：PointerDown 在按下事件送達的當下（下一次建置之前）就設為按著；
// 只有 view 建置時讀到的 PressedButton() 為 false（Observe）才清回去。放開事件不清除，
// 否則計時器區塊可能插在「放開事件」與「處理點擊的建置」之間而隱藏桌寵。
// 觸發前還要求登記之後至少又建置過一次，確保 pressed 不是登記之前的舊值。
// 除了計時器 goroutine，所有方法都在 UI 主執行緒呼叫；mu 只保護計時器 goroutine 與主執行緒的交會。
type FocusGuard struct {
	mu      sync.Mutex
	gen     uint64
	armed   bool
	pressed bool
	builds  uint64 // view 建置次數
	sampled uint64 // 取得鍵盤或登記檢查時的 builds
}

// GuardAction 是 Fire 的判斷結果。
type GuardAction int

const (
	GuardSkip GuardAction = iota // 這一代已作廢或已處理，什麼都不做
	GuardWait                    // 還按著，或登記後尚未重建，稍後再檢查同一代
	GuardHide                    // 條件成立，Hide 再 ShowInactive
)

// Focus 在桌寵取得鍵盤時呼叫，回傳這一代的編號。
func (g *FocusGuard) Focus() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gen++
	g.armed = true
	g.sampled = g.builds
	return g.gen
}

// Cancel 在桌寵失去鍵盤或卡片開啟時呼叫，讓進行中的計時器作廢。
func (g *FocusGuard) Cancel() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gen++
	g.armed = false
}

// Observe 在每次 view 建置時呼叫，pressed 為 PressedButton() 的結果。
func (g *FocusGuard) Observe(pressed bool) {
	g.mu.Lock()
	g.pressed = pressed
	g.builds++
	g.mu.Unlock()
}

// PointerDown 在按下事件送達時呼叫，早於下一次建置，補上「事件已到、建置未到」的空隙。
func (g *FocusGuard) PointerDown() {
	g.mu.Lock()
	g.pressed = true
	g.mu.Unlock()
}

// Request 登記一次檢查：之後 Fire 要看到比現在更新的 Observe 才算數。
func (g *FocusGuard) Request(gen uint64) {
	g.mu.Lock()
	if gen == g.gen && g.armed {
		g.sampled = g.builds
	}
	g.mu.Unlock()
}

// Fire 判斷這一代能否觸發。成立後這一代立即作廢，同一代不會觸發第二次。
func (g *FocusGuard) Fire(gen uint64) GuardAction {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case gen != g.gen || !g.armed:
		return GuardSkip
	case g.builds <= g.sampled || g.pressed:
		return GuardWait
	}
	g.gen++
	g.armed = false
	return GuardHide
}

// guardTarget 是 RunGuard 需要的最小視窗介面。
type guardTarget interface {
	IsFocused() bool
	Hide()
	ShowInactive()
}

// RunGuard 把代數比對、按住檢查與 Hide、ShowInactive 放在同一次呼叫裡。
// 必須在主執行緒呼叫：焦點、失焦、開卡與 view 建置都在主執行緒，這段執行期間它們不會插進來，
// 所以不會有「比對通過之後才開卡、才按下」的空隙。呼叫者不得持有 g.mu：Hide 會同步觸發
// OnBlur，OnBlur 會呼叫 Cancel。
func RunGuard(g *FocusGuard, gen uint64, pet guardTarget, cardVisible func() bool) GuardAction {
	act := g.Fire(gen)
	if act == GuardHide && pet.IsFocused() && !cardVisible() {
		pet.Hide()
		pet.ShowInactive()
	}
	return act
}
