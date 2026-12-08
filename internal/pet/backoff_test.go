package pet

import (
	"testing"
	"time"
)

// stillRenderer 每次回傳同一幀；mutate 為 true 時 X 位移一個明顯的量。
type stillRenderer struct {
	x      float32
	next   time.Duration
	defer_ time.Duration
}

func (*stillRenderer) Name() string { return "still" }
func (s *stillRenderer) Render(RenderInput) Frame {
	return Frame{Ops: []Op{{Kind: OpRect, R: Rect{s.x, 100, 40, 40}, Fill: TokSlate12, Alpha: 1}}, Next: s.next, Defer: s.defer_}
}

func stillController(r CharacterRenderer) *Controller {
	return NewController(ControllerConfig{Renderer: r, Pet: &fakeWindow{name: "pet"}, Card: &fakeWindow{name: "card"}, Env: &fakeEnv{}})
}

// paintFor 依 View.Next 推進模擬時間，回傳每次排程間隔。
func paintFor(c *Controller, t0 time.Time, n int) []time.Duration {
	var out []time.Duration
	now := t0
	for i := 0; i < n; i++ {
		v := c.Paint(now, 0, 0, false)
		out = append(out, v.Next)
		now = now.Add(v.Next)
	}
	return out
}

// 畫面連續不變：排程間隔逐次加倍到 MaxDelta，不再以 56ms 持續喚醒。
func TestBackoffGrowsWhileFrameIsStill(t *testing.T) {
	c := stillController(&stillRenderer{next: IdleInterval})
	got := paintFor(c, time.Unix(1000, 0), 8)
	if got[0] != IdleInterval {
		t.Fatalf("第一幀應照 renderer 的間隔，實際 %v", got[0])
	}
	for i := 1; i < len(got); i++ {
		if got[i] < got[i-1] || got[i] <= IdleInterval {
			t.Fatalf("畫面不變時間隔應遞增：%v", got)
		}
		if got[i] > MaxDelta {
			t.Fatalf("間隔 %v 超過 MaxDelta，anim 會截掉多出的時間", got[i])
		}
	}
	if got[len(got)-1] != MaxDelta {
		t.Errorf("最終應停在 MaxDelta：%v", got)
	}
}

// 任何明顯變化都立刻回到 renderer 的原間隔。
func TestBackoffResetsOnChange(t *testing.T) {
	r := &stillRenderer{next: IdleInterval}
	c := stillController(r)
	now := time.Unix(1000, 0)
	for i := 0; i < 6; i++ {
		now = now.Add(c.Paint(now, 0, 0, false).Next)
	}
	r.x += 40 // 幀改變（游標、眨眼、mood 都是這樣）
	if v := c.Paint(now, 0, 0, false); v.Next != IdleInterval {
		t.Fatalf("畫面改變後應立刻回到 %v，實際 %v", IdleInterval, v.Next)
	}
	// 次像素的變化（小於半個 DIP）不算變化，繼續退避。
	r.x += 0.2
	now = now.Add(IdleInterval)
	if v := c.Paint(now, 0, 0, false); v.Next <= IdleInterval {
		t.Errorf("次像素變化不應重設退避，Next=%v", v.Next)
	}
}

// 不能睡過 renderer 已排定的事件（下一次眨眼起點）。
func TestBackoffRespectsDefer(t *testing.T) {
	c := stillController(&stillRenderer{next: IdleInterval, defer_: 100 * time.Millisecond})
	for _, d := range paintFor(c, time.Unix(1000, 0), 8) {
		if d > 100*time.Millisecond {
			t.Fatalf("間隔 %v 超過 Defer 100ms", d)
		}
	}
}

// 動畫進行中（renderer 要 16ms）不退避。
func TestBackoffSkipsActiveFrames(t *testing.T) {
	c := stillController(&stillRenderer{next: ActiveInterval})
	for _, d := range paintFor(c, time.Unix(1000, 0), 6) {
		if d != ActiveInterval {
			t.Fatalf("進行中的動畫不應退避：%v", d)
		}
	}
}

// 實機現象的回歸：alert 含氣泡待機時，進場動畫結束後的喚醒次數要遠低於 18 FPS，且眨眼仍完整。
func TestAlertWithBubbleIdleWakeups(t *testing.T) {
	h := newHarness()
	h.c = NewController(ControllerConfig{
		Renderer: NewSpriteRenderer(newCounting().load, 1), Pet: h.pet, Card: h.card, Env: h.env,
		Work: IRect{0, 0, 1440, 900},
		Hooks: Hooks{
			OpenCard: func(b Bubble) int { h.opened = append(h.opened, b); return h.cardH },
			Ack:      func(s string) { h.acked = append(h.acked, s) },
		},
	})
	h.c.Show(bubble(Alert), h.at(0))
	now, end := h.at(0), h.at(0).Add(20*time.Second)
	var wakeups, blinkFrames, tail int
	var tailStart time.Time
	for now.Before(end) {
		v := h.c.Paint(now, 0, 0, false)
		if now.Sub(h.at(0)) >= 5*time.Second { // 跳過進場、彈跳與淡入
			if tail == 0 {
				tailStart = now
			}
			tail++
			if len(v.Frame.Ops) > 0 && v.Frame.Ops[0].Name == "blink" {
				blinkFrames++
			}
		}
		wakeups++
		if v.Next == 0 {
			t.Fatal("alert 待機應持續排程呼吸")
		}
		now = now.Add(v.Next)
	}
	secs := end.Sub(tailStart).Seconds()
	rate := float64(tail) / secs
	t.Logf("alert 待機 %.1f 次喚醒/秒，眨眼幀 %d", rate, blinkFrames)
	if rate > 9 {
		t.Errorf("待機喚醒 %.1f 次/秒，退避後應遠低於 18", rate)
	}
	if blinkFrames < 3 {
		t.Errorf("眨眼只畫了 %d 幀：退避不能吃掉眨眼", blinkFrames)
	}
}

// 游標移動時要立刻恢復追隨的取樣率。
func TestBackoffResetsWhenPointerMoves(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Alert), h.at(0))
	now := h.at(0)
	for now.Before(h.at(6 * time.Second)) {
		now = now.Add(h.c.Paint(now, 0, 0, false).Next)
	}
	if v := h.c.Paint(now, 0, 0, false); v.Next < 100*time.Millisecond {
		t.Fatalf("靜止時應已退避：%v", v.Next)
	}
	moved := false
	for i := 0; i < 8 && !moved; i++ {
		now = now.Add(30 * time.Millisecond)
		v := h.c.Paint(now, 40+float32(i)*30, -80, true)
		moved = v.Next <= IdleInterval
	}
	if !moved {
		t.Error("游標大幅移動後應回到待機取樣率")
	}
}
