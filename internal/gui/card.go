package gui

import (
	"github.com/Cyenoch/mygoui"
	"github.com/Cyenoch/mygoui/theme"
	"github.com/egoist/mygo/ui"

	"github.com/TinyYana/SideEye/internal/pet"
)

// 三種字級：16 semibold、14 regular、12 regular（docs/DESIGN_SYSTEM.md 第 3 節）。
const (
	sizeTitle = 16
	sizeBody  = 14
	sizeSmall = 12
)

// cardRadius 是卡片視窗的圓角，與視窗的 CornerRadius 同值，邊框才會貼著視窗輪廓。
const cardRadius = 14

// cardView 畫 Detail Card：無框懸浮的一個面。預設只有狀態列、標題、說明與一條折疊列，
// 查證與證據點開才出現；回饋列固定在底部，主要動作在左，校準動作是右側的文字連結。
// 沒有訊號就不開視窗，所以沒有空狀態。
func (a *App) cardView(c *ui.Context) {
	theme.Apply(c)
	dark := c.Theme().Dark
	tok := func(t pet.Token) ui.Color { return uiColor(t, dark, 1) }

	a.mu.Lock()
	card, has, busy, errMsg, expanded, gen, controlOpen := a.cur, a.hasCur, a.busy, a.errMsg, a.expanded, a.cardGen, a.controlOpen
	a.mu.Unlock()
	c.Root().Background(tok(pet.TokSlate2))
	if controlOpen && !has {
		a.controlView(c)
		return
	}
	if !has {
		return
	}
	if c.Shortcut(0, ui.KeyEscape) {
		a.closeAsync(gen, pet.CloseEsc)
	}
	m := NewCardModel(card)

	// 行高固定成 model.go 的 line* 常數，視窗高度估算與實際排版才會一致。
	text := func(s string, size float32, t pet.Token) ui.Element {
		return ui.Text(c, s).FontSize(size).TextColor(tok(t)).LineHeight(lineHeightFor(size))
	}
	// hoverText 是無框文字按鈕：平常 slate 11，指標移上去亮到 slate 12。disabled 時不收點擊、不取鍵盤焦點，也不顯示手形游標。
	hoverText := func(label string, size float32, onClick func(), disabled bool) {
		b := ui.ButtonBase(c).Label(label).Radius(6).MinHeight(cardFoldH).Disabled(disabled)
		if !disabled {
			b.Cursor(ui.CursorPointer)
		}
		t := pet.TokSlate11
		if b.Hovered() && !disabled {
			t = pet.TokSlate12
		}
		b.Children(func() { text(label, size, t) })
		if !disabled && b.Clicked() {
			onClick()
		}
	}

	ui.Column(c).Fill().Radius(cardRadius).Border(1, tok(pet.TokSlate6)).
		Padding(cardPadTop, cardPadX, cardPadBot, cardPadX).Gap(cardHeadGap).Children(func() {
		// 狀態列：標記點與標籤、歸屬，右側關閉鈕。取代系統標題列與整塊歸屬段落。
		ui.Row(c).FillWidth().Height(cardHeadH).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				dot := ui.Box(c).Size(8, 8).Background(tok(m.Marker.Token)).Radius(4)
				if m.Marker.Square {
					dot.Radius(1)
				}
				text(m.TagLabel, sizeSmall, m.TagTextToken)
			})
			text(m.Attribution, sizeSmall, pet.TokSlate11).Grow(1)
			closeBtn := ui.ButtonBase(c).Label("關閉").Size(cardHeadH, cardHeadH).Radius(6).Cursor(ui.CursorPointer)
			ink := pet.TokSlate11
			if closeBtn.Hovered() {
				closeBtn.Background(uiColor(pet.TokSlate6, dark, 0.7))
				ink = pet.TokSlate12
			}
			closeBtn.Children(func() { text("×", sizeTitle, ink) })
			if closeBtn.Clicked() {
				a.closeAsync(gen, pet.CloseButton)
			}
		})

		// 內容區：超過視窗上限時在這裡捲動，狀態列與回饋列不動。以卡片世代當身分，每開新卡捲動位置都從頂端開始。
		ui.Scroll(c).Key(gen).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				text(m.Title, sizeTitle, pet.TokSlate12).FontWeight(600).Selectable()
				text(m.Explain, sizeBody, pet.TokSlate12).Selectable().MarginTop(cardGapY)
				if !m.HasDetails() {
					return
				}
				label := detailsCollapsed
				if expanded {
					label = detailsExpanded
				}
				ui.Row(c).MarginTop(cardFoldGap).Children(func() {
					hoverText(label, sizeSmall, func() { a.toggleDetails(gen, m) }, false)
				})
				if !expanded {
					return
				}
				if m.Verify != "" {
					ui.Column(c).FillWidth().MarginTop(cardDetailGap).Children(func() {
						text(sectionVerify, sizeSmall, pet.TokSlate11)
						text(m.Verify, sizeBody, pet.TokSlate12).Selectable()
					})
				}
				for _, ev := range m.Evidence {
					ui.Column(c).FillWidth().MarginTop(cardDetailGap).Padding(cardEvPadY, cardEvPadX).Radius(8).
						Background(uiColor(pet.TokSlate6, dark, 0.4)).Children(func() {
						text(ev.Ref, sizeSmall, pet.TokSlate11)
						text(ev.Quote, sizeBody, pet.TokSlate12).Selectable()
					})
				}
			})
		})

		if errMsg != "" {
			text(errMsg, sizeSmall, pet.TokSlate11)
		}
		ui.Row(c).FillWidth().MarginTop(cardFootGap - cardHeadGap).AlignItems(ui.Center).Gap(8).Children(func() {
			for i, b := range FeedbackPrimary {
				v := mygoui.ButtonGhost
				if i == 0 {
					v = mygoui.ButtonPrimary
				}
				act := b.Action
				mygoui.Button(c, mygoui.ButtonOptions{Label: b.Label, Variant: v, Size: theme.ButtonSmall, Disabled: busy, OnClick: func() { a.feedback(act) }})
			}
			ui.Box(c).Grow(1)
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				for _, b := range FeedbackCalibrate {
					act := b.Action
					hoverText(b.Label, sizeSmall, func() { a.feedback(act) }, busy)
				}
			})
		})
	})
}
