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

// cardView 畫 Detail Card：一個面，段落之間用間距與 0.5px 細線，回饋列固定在底部。
// 沒有訊號就不開視窗，所以沒有空狀態。
func (a *App) cardView(c *ui.Context) {
	theme.Apply(c)
	dark := c.Theme().Dark
	tok := func(t pet.Token) ui.Color { return uiColor(t, dark, 1) }

	a.mu.Lock()
	card, has, busy, errMsg := a.cur, a.hasCur, a.busy, a.errMsg
	a.mu.Unlock()
	c.Root().Background(tok(pet.TokSlate2))
	if !has {
		return
	}
	m := NewCardModel(card)

	text := func(s string, size float32, t pet.Token) ui.Element {
		return ui.Text(c, s).FontSize(size).TextColor(tok(t)).Selectable()
	}
	section := func(title string, body func()) {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			text(title, sizeSmall, pet.TokSlate11)
			body()
		})
	}
	line := func() { ui.Box(c).FillWidth().Height(0.5).Background(tok(pet.TokSlate6)) }

	ui.Column(c).Fill().Padding(20).Gap(14).Children(func() {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			text(m.Title, sizeTitle, pet.TokSlate12).FontWeight(600).Grow(1)
			dot := ui.Box(c).Size(8, 8).Background(tok(m.Marker.Token)).Radius(4)
			if m.Marker.Square {
				dot.Radius(1)
			}
			text(m.TagLabel, sizeSmall, m.TagTextToken)
		})
		line()
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(14).Children(func() {
				section(sectionAttribution, func() { text(m.Attribution, sizeBody, pet.TokSlate12) })
				section(sectionExplain, func() { text(m.Explain, sizeBody, pet.TokSlate12) })
				if m.Verify != "" {
					section(sectionVerify, func() { text(m.Verify, sizeBody, pet.TokSlate12) })
				}
				section(sectionEvidence, func() {
					for _, ev := range m.Evidence {
						text(ev.Ref, sizeSmall, pet.TokSlate11)
						text(ev.Quote, sizeBody, pet.TokSlate12)
					}
				})
			})
		})
		line()
		if errMsg != "" {
			text(errMsg, sizeSmall, pet.TokSlate11)
		}
		ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
			for i, b := range FeedbackButtons {
				v := mygoui.ButtonOutline
				if i == 0 {
					v = mygoui.ButtonPrimary
				}
				act := b.Action
				mygoui.Button(c, mygoui.ButtonOptions{Label: b.Label, Variant: v, Disabled: busy, OnClick: func() { a.feedback(act) }})
			}
		})
	})
}
