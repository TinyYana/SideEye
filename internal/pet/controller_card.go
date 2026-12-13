package pet

import "time"

// 守衛計時：與 windowprobe 相同，取得鍵盤 300 毫秒後登記檢查，再過 60 毫秒判斷。
const (
	guardDelay = 300 * time.Millisecond
	guardCheck = 60 * time.Millisecond
)

// 狀態小卡剛失焦時忽略同一次點擊桌寵造成的重開，避免「點桌寵收合」被誤判成「關了又開」。
const controlToggleDebounce = 300 * time.Millisecond

// Click 處理使用者點擊角色或可互動氣泡。
// 有未讀風險氣泡時開啟 Detail Card 並視為「看過」；沒有未讀風險氣泡時切換狀態與引導小卡。
func (c *Controller) Click(now time.Time) bool {
	c.mu.Lock()
	if c.bubble != nil && !c.hiding {
		if c.mode == cardDetail {
			c.mu.Unlock()
			return false
		}
		wasControl := c.mode == cardControl
		b := *c.bubble
		c.mode = cardDetail
		c.cardOpen = true
		c.m.Ack(now)
		c.lastActive = now
		c.mu.Unlock()

		if wasControl && c.cfg.Hooks.ControlClosed != nil {
			c.cfg.Hooks.ControlClosed()
		}
		c.guard.Cancel() // 先作廢計時器，再開卡：卡片接手鍵盤時桌寵不該被守衛隱藏
		h := CardH
		if c.cfg.Hooks.OpenCard != nil {
			if got := c.cfg.Hooks.OpenCard(b); got > 0 {
				h = ClampCardH(got)
			}
		}
		c.placeCard(h, CardH)
		if c.cfg.Hooks.AckAlert != nil && b.AlertGen > 0 {
			c.cfg.Hooks.AckAlert(b.SessionID, b.AlertGen)
		} else if c.cfg.Hooks.Ack != nil {
			c.cfg.Hooks.Ack(b.SessionID)
		}
		c.cfg.Card.Show()
		c.wake()
		return true
	}

	// 無未讀風險提醒：若狀態小卡開著則收合；剛因點擊桌寵而失焦收合則不再立刻重開；否則開啟狀態小卡。
	if c.mode == cardControl {
		c.mu.Unlock()
		c.CardClosed(CloseButton)
		return true
	}
	if c.mode == cardDetail || c.cfg.Hooks.OpenControl == nil {
		c.mu.Unlock()
		return false
	}
	if !c.controlBlurAt.IsZero() && now.Sub(c.controlBlurAt) < controlToggleDebounce {
		c.controlBlurAt = time.Time{}
		c.mu.Unlock()
		return true
	}
	c.mu.Unlock()
	return c.OpenControl(now)
}

// OpenControl 開啟狀態與引導小卡；有未讀風險氣泡或 Detail Card 開著時讓位不開啟。
func (c *Controller) OpenControl(now time.Time) bool {
	c.mu.Lock()
	if c.cfg.Hooks.OpenControl == nil || (c.bubble != nil && !c.hiding) || c.mode == cardDetail {
		c.mu.Unlock()
		return false
	}
	c.mode = cardControl
	c.cardOpen = true
	c.controlBlurAt = time.Time{}
	c.lastActive = now
	c.mu.Unlock()

	c.guard.Cancel()
	h := ControlCardMaxH
	if got := c.cfg.Hooks.OpenControl(); got > 0 {
		h = ClampCardHMax(got, ControlCardMaxH)
	}
	c.placeControlCard(h)
	c.cfg.Card.Show()
	c.wake()
	return true
}

// placeCard 把 Detail Card 放到高 h 的位置與大小，開卡與展開收合共用。
func (c *Controller) placeCard(h, maxH int) {
	x, y := c.cfg.Pet.Position()
	b := CardBoundsWithMax(x, y, h, maxH, c.cfg.Work)
	c.cfg.Card.SetBounds(b.X, b.Y, b.W, b.H)
}

// placeControlCard 把狀態與引導小卡放在桌寵與氣泡正上方（極矮工作區退回側邊），避免與氣泡重疊。
func (c *Controller) placeControlCard(h int) {
	x, y := c.cfg.Pet.Position()
	b := ControlCardBounds(x, y, h, c.cfg.Work)
	c.cfg.Card.SetBounds(b.X, b.Y, b.W, b.H)
}

// ResizeCard 在卡片內容高度改變（展開或收合查證與證據、狀態小卡更新）時重新定位：底緣不動，向上延展或收回。
// 卡片沒開著就什麼都不做。
func (c *Controller) ResizeCard(h int) {
	c.mu.Lock()
	mode := c.mode
	c.mu.Unlock()
	switch mode {
	case cardDetail:
		c.placeCard(ClampCardH(h), CardH)
	case cardControl:
		c.placeControlCard(ClampCardHMax(h, ControlCardMaxH))
	}
}

// CardOpen 回報目前是否有任何卡片（Detail Card 或狀態小卡）處於開啟狀態。
func (c *Controller) CardOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cardOpen
}

// ControlOpen 回報狀態與引導小卡是否處於開啟狀態。
func (c *Controller) ControlOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mode == cardControl
}

// CardClosed 在 Esc、關閉鈕、點外部失焦與回饋按鈕之後呼叫，四條路徑都把鍵盤還給原本的 app。
// 可重複呼叫：卡片已隱藏時只做焦點歸還檢查。
func (c *Controller) CardClosed(reason CloseReason) {
	c.mu.Lock()
	wasControl := c.mode == cardControl
	c.cardOpen = false
	c.mode = cardNone
	if wasControl && reason == CloseBlur {
		c.controlBlurAt = time.Now()
	}
	c.mu.Unlock()
	if c.cfg.Card.IsVisible() {
		c.cfg.Card.Hide()
	}
	if wasControl && c.cfg.Hooks.ControlClosed != nil {
		c.cfg.Hooks.ControlClosed()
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
