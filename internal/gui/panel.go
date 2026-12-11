package gui

// macOS 的 NSPanel 只要帶 NSWindowStyleMaskTitled，AppKit 就會在 setFrame 與排上螢幕時把它夾回
// NSScreen.visibleFrame（Dock 之上）；mygo v0.11.1 的 Panel 一律帶 Titled，無框也一樣，
// 所以桌寵會懸在 Dock 上緣。這裡把「剝掉 Titled、提高 window level」做成純運算，原生呼叫由各平台實作。
const (
	styleTitled = 1 << 0 // NSWindowStyleMaskTitled

	levelDock   = 20 // NSDockWindowLevel
	levelStatus = 25 // NSStatusWindowLevel：桌寵，高於 Dock，Dock 延伸到右下角也不蓋住半身像
	// 卡片嚴格高於桌寵：桌寵 Hide 後 ShowInactive 重新排到最前時，也不會壓住卡片。
	levelCard = levelStatus + 1
)

// panelOps 是桌寵視窗要用到的原生操作，全部是整數、BOOL 或物件指標，沒有 struct 傳值。
type panelOps interface {
	StyleMask() uint
	SetStyleMask(uint)
	SetLevel(int)
	// MakeClear 重設透明背景與無陰影：樣式改變後視窗外框會重建，不假設原屬性保留。
	MakeClear()
}

// withoutTitled 回傳拿掉 Titled、其餘位元（NonactivatingPanel 等）原樣保留的樣式；重複套用結果不變。
func withoutTitled(mask uint) uint { return mask &^ styleTitled }

// overlayPetPanel 讓桌寵視窗可以零縫隙貼齊螢幕最底緣並蓋過 Dock。p 為 nil（沒有原生視窗）時什麼都不做。
// 必須在視窗第一次排上螢幕之前呼叫；樣式沒變時不重設，避免多餘的原生呼叫。
func overlayPetPanel(p panelOps) {
	if p == nil {
		return
	}
	if m := p.StyleMask(); withoutTitled(m) != m {
		p.SetStyleMask(withoutTitled(m))
		p.MakeClear()
	}
	p.SetLevel(levelStatus)
}

// raiseCardPanel 把卡片放在桌寵之上。卡片仍帶 Titled：它定位在工作區內，被夾回 visibleFrame 也不會移位。
func raiseCardPanel(p panelOps) {
	if p != nil {
		p.SetLevel(levelCard)
	}
}
