package pet

import (
	"testing"
	"time"
)

func TestControlCardToggleAndAlertPreemption(t *testing.T) {
	controlOpens := 0
	controlCloses := 0
	h := newHarness()
	h.c = NewController(ControllerConfig{
		Renderer: NewOrbRenderer(1), Pet: h.pet, Card: h.card, Env: h.env,
		Work: IRect{0, 0, 1440, 900},
		Hooks: Hooks{
			OpenCard: func(b Bubble) int { h.opened = append(h.opened, b); return 300 },
			OpenControl: func() int {
				controlOpens++
				return 460
			},
			ControlClosed: func() {
				controlCloses++
			},
			Ack: func(s string) { h.acked = append(h.acked, s) },
		},
	})

	// 1. 無未讀風險時點擊桌寵：開啟狀態與引導小卡
	if !h.c.Click(h.at(0)) {
		t.Fatal("無未讀風險時點擊應開啟狀態小卡")
	}
	if !h.c.ControlOpen() || !h.card.visible || controlOpens != 1 {
		t.Fatalf("狀態小卡未開啟：open=%v visible=%v opens=%d", h.c.ControlOpen(), h.card.visible, controlOpens)
	}
	if h.card.h != 460 {
		t.Errorf("狀態小卡高度應可超過 Detail Card 440 上限：got=%d want=460", h.card.h)
	}

	// 2. 狀態小卡開啟期間，測試連線便箋（Notice）仍可顯示
	h.c.Notice("連上了，放它跑吧，有偷懶我會叫你", true, h.at(time.Second))
	v := h.c.Paint(h.at(1500*time.Millisecond), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Text != "連上了，放它跑吧，有偷懶我會叫你" {
		t.Fatalf("狀態小卡開啟時測試連線便箋應顯示：%+v", v.Bubble)
	}

	// 3. 狀態小卡開啟期間突然進來真實風險 alert：自動讓位關閉狀態小卡並顯示風險氣泡
	h.c.Show(bubble(Alert), h.at(2*time.Second))
	if h.c.ControlOpen() || h.card.visible || controlCloses != 1 {
		t.Fatalf("真風險進來時狀態小卡應自動收起讓位：controlOpen=%v visible=%v closes=%d", h.c.ControlOpen(), h.card.visible, controlCloses)
	}
	v = h.c.Paint(h.at(2300*time.Millisecond), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Text != "測試沒跑" || v.Bubble.Accent != TokAmber9 {
		t.Fatalf("真風險氣泡應立刻顯示：%+v", v.Bubble)
	}

	// 4. 有未讀風險氣泡時點擊桌寵：依然開啟 Detail Card（行為不變）
	if !h.c.Click(h.at(3 * time.Second)) {
		t.Fatal("有未讀風險氣泡時點擊應開啟 Detail Card")
	}
	if h.c.ControlOpen() || !h.c.CardOpen() || len(h.opened) != 1 {
		t.Fatalf("應開啟 Detail Card 而非狀態小卡：control=%v card=%v opened=%d", h.c.ControlOpen(), h.c.CardOpen(), len(h.opened))
	}

	// 5. 關閉 Detail Card 後，回到待機可再次開關狀態小卡
	h.c.CardClosed(CloseButton)
	h.c.Paint(h.at(4 * time.Second), 0, 0, false)
	if !h.c.Click(h.at(5 * time.Second)) || !h.c.ControlOpen() {
		t.Fatal("回到待機後再次點擊應開啟狀態小卡")
	}
	if !h.c.Click(h.at(6 * time.Second)) || h.c.ControlOpen() || h.card.visible {
		t.Fatal("狀態小卡開啟中再次點擊桌寵應收合")
	}
}

func TestWelcomeBubbleNoRedDotAndInteractive(t *testing.T) {
	h := newHarness()
	h.c.Welcome("我先坐這囉，點我一下把旁邊的 Agent 接起來", h.at(0))
	v := h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	if !v.Bubble.Visible || !v.Bubble.Interactive || v.Bubble.Accent != "" {
		t.Fatalf("招呼氣泡應可見、可點擊且無紅點：%+v", v.Bubble)
	}
	h.c.ClearWelcome()
	v = h.c.Paint(h.at(time.Second), 0, 0, false)
	if v.Bubble.Visible {
		t.Fatal("ClearWelcome 後招呼氣泡應清除")
	}
}

func TestControlCardBoundsSitsAboveBubbleWithoutOverlap(t *testing.T) {
	work := IRect{X: 0, Y: 25, W: 1920, H: 1000}
	petX, petY := DefaultPosition(IRect{X: 0, Y: 0, W: 1920, H: 1080}, work)
	b := ControlCardBounds(petX, petY, 480, work)
	bubbleTop := petY + BubbleY
	if b.Y+b.H > bubbleTop-cardGap {
		t.Errorf("狀態小卡底緣 %d 不應蓋到氣泡頂緣 %d（需留 %d 間距）", b.Y+b.H, bubbleTop, cardGap)
	}
	if b.X < work.X || b.Y < work.Y || b.X+b.W > work.X+work.W {
		t.Errorf("狀態小卡越界：%+v work=%+v", b, work)
	}
}
