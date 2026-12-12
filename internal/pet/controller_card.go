package pet

import "time"

// 守衛計時：與 windowprobe 相同，取得鍵盤 300 毫秒後登記檢查，再過 60 毫秒判斷。
const (
	guardDelay = 300 * time.Millisecond
	guardCheck = 60 * time.Millisecond
)

// Click 處理使用者點擊角色。氣泡可見時開啟 Detail Card 並視為「看過」：本地與管線一起回到 Lv.0。
// 沒有可點的提示時回傳 false，什麼都不做。
func (c *Controller) Click(now time.Time) bool {
	c.mu.Lock()
	if c.bubble == nil || c.hiding || c.cardOpen {
		c.mu.Unlock()
		return false
	}
	b := *c.bubble
	c.cardOpen = true
	c.m.Ack(now)
	c.lastActive = now
	c.mu.Unlock()

	c.guard.Cancel() // 先作廢計時器，再開卡：卡片接手鍵盤時桌寵不該被守衛隱藏
	h := CardH
	if c.cfg.Hooks.OpenCard != nil {
		if got := c.cfg.Hooks.OpenCard(b); got > 0 {
			h = ClampCardH(got)
		}
	}
	c.placeCard(h)
	if c.cfg.Hooks.AckAlert != nil && b.AlertGen > 0 {
		c.cfg.Hooks.AckAlert(b.SessionID, b.AlertGen)
	} else if c.cfg.Hooks.Ack != nil {
		c.cfg.Hooks.Ack(b.SessionID)
	}
	c.cfg.Card.Show()
	c.wake()
	return true
}

// placeCard 把卡片放到高 h 的位置與大小，開卡與展開收合共用。
func (c *Controller) placeCard(h int) {
	x, y := c.cfg.Pet.Position()
	b := CardBounds(x, y, h, c.cfg.Work)
	c.cfg.Card.SetBounds(b.X, b.Y, b.W, b.H)
}

// ResizeCard 在卡片內容高度改變（展開或收合查證與證據）時重新定位：底緣不動，向上延展或收回。
// 卡片沒開著就什麼都不做。
func (c *Controller) ResizeCard(h int) {
	c.mu.Lock()
	open := c.cardOpen
	c.mu.Unlock()
	if open {
		c.placeCard(ClampCardH(h))
	}
}

// CardOpen 回報 Detail Card 是否在開啟狀態。
func (c *Controller) CardOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cardOpen
}

// CardClosed 在 Esc、關閉鈕、點外部失焦與回饋按鈕之後呼叫，四條路徑都把鍵盤還給原本的 app。
// 可重複呼叫：卡片已隱藏時只做焦點歸還檢查。
func (c *Controller) CardClosed(CloseReason) {
	c.mu.Lock()
	c.cardOpen = false
	c.mu.Unlock()
	if c.cfg.Card.IsVisible() {
		c.cfg.Card.Hide()
	}
	// 卡片隱藏後桌寵偶爾會短暫取得鍵盤（實測 pet.focus）；立即歸還一次，之後的取得由守衛處理。
	if c.cfg.Pet.IsFocused() {
		c.cfg.Pet.Hide()
		c.cfg.Pet.ShowInactive()
	}
	c.wake()
}

// PetFocused 在桌寵視窗取得鍵盤時呼叫。
func (c *Controller) PetFocused() { c.armGuard(c.guard.Focus()) }

// PetBlurred 在桌寵視窗失去鍵盤時呼叫。
func (c *Controller) PetBlurred() { c.guard.Cancel() }

// PointerDown 在角色元素收到按下事件時呼叫。
func (c *Controller) PointerDown() { c.guard.PointerDown() }

// PetBuilt 在桌寵 view 每次建置時呼叫，pressed 為角色元素的 PressedButton()。
func (c *Controller) PetBuilt(pressed bool) { c.guard.Observe(pressed) }

// armGuard 300 毫秒後在桌寵視窗的 UI 執行緒登記檢查（Update 之後會重建，view 的 PetBuilt 取得最新按鍵狀態），
// 再過 60 毫秒於同一個主執行緒區塊內完成判斷與 Hide、ShowInactive；還要等就重排同一代。
func (c *Controller) armGuard(gen uint64) {
	c.cfg.Env.After(guardDelay, func() {
		c.cfg.Pet.Update(func() { c.guard.Request(gen) })
		c.cfg.Env.After(guardCheck, func() {
			c.cfg.Env.Main(func() {
				if RunGuard(&c.guard, gen, c.cfg.Pet, c.cfg.Card.IsVisible) == GuardWait {
					c.armGuard(gen)
				}
			})
		})
	})
}
