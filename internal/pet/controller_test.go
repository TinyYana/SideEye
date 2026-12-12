package pet

import (
	"math"
	"sync"
	"testing"
	"time"
)

type fakeWindow struct {
	mu                       sync.Mutex
	name                     string
	visible, focused         bool
	x, y, w, h               int
	calls                    []string
	onHide, onShow, onUpdate func()
}

func (w *fakeWindow) rec(s string) {
	w.mu.Lock()
	w.calls = append(w.calls, w.name+"."+s)
	w.mu.Unlock()
}
func (w *fakeWindow) Show() { w.rec("Show"); w.visible, w.focused = true, true }
func (w *fakeWindow) ShowInactive() {
	w.rec("ShowInactive")
	w.visible, w.focused = true, false
}
func (w *fakeWindow) Hide()                { w.rec("Hide"); w.visible, w.focused = false, false }
func (w *fakeWindow) IsVisible() bool      { return w.visible }
func (w *fakeWindow) IsFocused() bool      { return w.focused }
func (w *fakeWindow) Position() (int, int) { return w.x, w.y }
func (w *fakeWindow) SetBounds(x, y, cw, ch int) {
	w.x, w.y, w.w, w.h = x, y, cw, ch
	w.rec("SetBounds")
}
func (w *fakeWindow) Update(fn func()) { w.rec("Update"); fn() }

// fakeEnv 把 After 排進佇列，由測試推進；Main 立即執行。
type fakeEnv struct {
	now    time.Duration
	timers []timer
}
type timer struct {
	at time.Duration
	fn func()
}

func (e *fakeEnv) After(d time.Duration, fn func()) {
	e.timers = append(e.timers, timer{e.now + d, fn})
}
func (e *fakeEnv) Main(fn func()) { fn() }
func (e *fakeEnv) run(d time.Duration) {
	e.now += d
	for {
		ran := false
		for i, tm := range e.timers {
			if tm.at <= e.now {
				e.timers = append(e.timers[:i], e.timers[i+1:]...)
				tm.fn()
				ran = true
				break
			}
		}
		if !ran {
			return
		}
	}
}

type harness struct {
	c         *Controller
	pet, card *fakeWindow
	env       *fakeEnv
	opened    []Bubble
	cardH     int
	acked     []string
	t0        time.Time
}

func newHarness() *harness {
	h := &harness{pet: &fakeWindow{name: "pet", visible: true}, card: &fakeWindow{name: "card"}, env: &fakeEnv{}, t0: time.Unix(1000, 0), cardH: 300}
	h.c = NewController(ControllerConfig{
		Renderer: NewOrbRenderer(1), Pet: h.pet, Card: h.card, Env: h.env,
		Work: IRect{0, 0, 1440, 900},
		Hooks: Hooks{
			OpenCard: func(b Bubble) int { h.opened = append(h.opened, b); return h.cardH },
			Ack:      func(s string) { h.acked = append(h.acked, s) },
		},
	})
	return h
}

func (h *harness) at(d time.Duration) time.Time { return h.t0.Add(d) }

func bubble(mood Mood) Bubble {
	return Bubble{SessionID: "s1", Text: "測試沒跑", Mood: mood, Tag: "heads_up", Severity: "medium"}
}

func TestBubbleLifecycleCurious(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Curious), h.at(0))
	v := h.c.Paint(h.at(0), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Alpha > 0.01 || v.Bubble.DY <= 0 {
		t.Fatalf("進場第一幀應透明且有位移：%+v", v.Bubble)
	}
	v = h.c.Paint(h.at(250*time.Millisecond), 0, 0, false)
	if v.Bubble.Alpha != 1 || v.Bubble.DY != 0 || v.Bubble.Text != "測試沒跑" || v.Bubble.Accent != TokAmber9 {
		t.Fatalf("進場後應完全顯示：%+v", v.Bubble)
	}
	// curious 4 秒後降到 side_eye：氣泡退場 150ms 後消失。
	h.c.Paint(h.at(4100*time.Millisecond), 0, 0, false)
	v = h.c.Paint(h.at(4200*time.Millisecond), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Alpha >= 1 {
		t.Fatalf("降級後氣泡應開始退場：%+v", v.Bubble)
	}
	v = h.c.Paint(h.at(4400*time.Millisecond), 0, 0, false)
	if v.Bubble.Visible {
		t.Fatalf("退場完成後氣泡應消失：%+v", v.Bubble)
	}
}

func TestAlertBubbleStaysUntilAck(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Alert), h.at(0))
	if v := h.c.Paint(h.at(time.Minute), 0, 0, false); !v.Bubble.Visible || v.Bubble.Alpha != 1 {
		t.Fatalf("alert 氣泡不應自動消失：%+v", v.Bubble)
	}
	if !h.c.Click(h.at(time.Minute)) {
		t.Fatal("點擊可見氣泡應開卡")
	}
	h.c.Paint(h.at(time.Minute+time.Millisecond), 0, 0, false)
	if v := h.c.Paint(h.at(time.Minute+500*time.Millisecond), 0, 0, false); v.Bubble.Visible {
		t.Fatalf("看過之後氣泡應退場：%+v", v.Bubble)
	}
}

func TestNextWakesForAutomaticDowngrade(t *testing.T) {
	h := newHarness()
	h.c.SetReduceMotion(true)
	h.c.Show(bubble(Curious), h.at(0))
	h.c.Paint(h.at(0), 0, 0, false)
	v := h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	if v.Next <= 0 || v.Next > 4*time.Second {
		t.Fatalf("減少動態時仍要在降級時間點喚醒：Next=%v", v.Next)
	}
}

func TestNonActiveCalmDoesNotEraseSignal(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Alert), h.at(0))
	h.c.Observe("other", Calm, h.at(time.Second))
	if v := h.c.Paint(h.at(2*time.Second), 0, 0, false); !v.Bubble.Visible {
		t.Fatal("其他 session 的 calm 不應蓋掉提示")
	}
	h.c.Observe("s1", Calm, h.at(3*time.Second))
	h.c.Paint(h.at(3*time.Second), 0, 0, false)
	if v := h.c.Paint(h.at(4*time.Second), 0, 0, false); v.Bubble.Visible {
		t.Fatal("作用中 session 回到 calm 後氣泡應消失")
	}
}

func TestObserveMirrorsPipelineMood(t *testing.T) {
	h := newHarness()
	h.c.Observe("s1", SideEye, h.at(0))
	h.c.Observe("s1", SideEye, h.at(1000*time.Millisecond)) // 重複回報不重設停留計時
	v := h.c.Paint(h.at(1600*time.Millisecond), 0, 0, false)
	if len(v.Frame.Ops) == 0 {
		t.Fatal("沒有繪製")
	}
	if dots := named(v.Frame, "status_dot"); len(dots) != 1 || dots[0].Fill != TokSlate11 {
		t.Fatalf("side_eye 停留 1.5 秒後應顯示 calm 狀態圓點：%v", dots)
	}
	if got := h.c.m.Tick(h.at(1600 * time.Millisecond)); got != Calm {
		t.Errorf("side_eye 停留 1.5 秒後應降回 calm，實際 %v", got)
	}
}

func TestRegionIncludesBubbleOnlyWhileVisible(t *testing.T) {
	h := newHarness()
	h.c.Paint(h.at(0), 0, 0, false)
	r, changed := h.c.Region()
	if !changed || len(r) == 0 {
		t.Fatal("第一次必須回傳區域")
	}
	base := len(r)
	if _, changed := h.c.Region(); changed {
		t.Error("沒變化時不應要求重設輸入區域")
	}
	h.c.Show(bubble(Alert), h.at(0))
	v := h.c.Paint(h.at(10*time.Millisecond), 0, 0, false)
	r, changed = h.c.Region()
	if !changed || len(r) != base+1 || r[len(r)-1] != v.Bubble.Rect {
		t.Fatalf("氣泡可見時區域應多一個氣泡矩形：%d 對 %d changed=%v", len(r), base, changed)
	}
}

// 氣泡文字不同寬度也不同：輸入區域只含實際氣泡矩形，氣泡左側的空白區仍可穿透。
func TestRegionTracksAdaptiveBubbleRect(t *testing.T) {
	h := newHarness()
	b := bubble(Alert)
	b.Text = "TLS 驗證被關掉了"
	h.c.Show(b, h.at(0))
	h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	r, _ := h.c.Region()
	want := BubbleRect(b.Text) // 300ms 已過進場，沒有位移
	if got := r[len(r)-1]; got != want || want.W >= BubbleMaxW {
		t.Fatalf("區域應含自適應氣泡矩形 %+v，實際 %+v", want, got)
	}
	if covered(r, want.X-6, want.Y+want.H/2) || !covered(r, want.X+want.W/2, want.Y+want.H/2) {
		t.Error("氣泡左側空白區要穿透，氣泡內要可點")
	}
	b.Text = "短"
	h.c.Show(b, h.at(400*time.Millisecond))
	h.c.Paint(h.at(800*time.Millisecond), 0, 0, false)
	r2, changed := h.c.Region() // 800ms 同樣已過進場
	if !changed || r2[len(r2)-1] != BubbleRect("短") {
		t.Errorf("換成不同寬度的氣泡，區域要跟著更新：changed=%v %+v", changed, r2[len(r2)-1])
	}
}

// 展開或收合時只重新定位開著的卡片：底緣不動，頂緣上移或回落；卡片沒開就什麼都不做。
func TestResizeCardKeepsBottomEdge(t *testing.T) {
	h := newHarness()
	h.pet.x, h.pet.y = 1100, 600
	h.c.ResizeCard(400)
	if h.card.h != 0 {
		t.Fatal("卡片沒開時不該動")
	}
	h.c.Show(bubble(Alert), h.at(0))
	h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	h.c.Click(h.at(300 * time.Millisecond))
	bottom, x0 := h.card.y+h.card.h, h.card.x
	h.c.ResizeCard(380)
	if h.card.h != 380 || h.card.y+h.card.h != bottom || h.card.x != x0 || !h.card.visible {
		t.Errorf("展開後底緣不動：y=%d h=%d 底緣原本 %d", h.card.y, h.card.h, bottom)
	}
	h.c.ResizeCard(9999)
	if h.card.h != CardH {
		t.Errorf("高度封頂 %d：%d", CardH, h.card.h)
	}
	h.c.ResizeCard(200)
	if h.card.h != 200 || h.card.y+h.card.h != bottom {
		t.Errorf("收合後底緣仍不動：y=%d h=%d", h.card.y, h.card.h)
	}
	h.c.CardClosed(CloseEsc)
	h.c.ResizeCard(380)
	if h.card.h != 200 {
		t.Error("關閉後不再重新定位")
	}
}

func TestClickOpensCardAndAcks(t *testing.T) {
	h := newHarness()
	if h.c.Click(h.at(0)) {
		t.Fatal("沒有氣泡時點擊不開卡")
	}
	h.pet.x, h.pet.y = 1100, 600
	h.c.Show(bubble(Curious), h.at(0))
	h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	if !h.c.Click(h.at(300 * time.Millisecond)) {
		t.Fatal("氣泡可見時點擊應開卡")
	}
	if len(h.opened) != 1 || h.opened[0].SessionID != "s1" || len(h.acked) != 1 || h.acked[0] != "s1" {
		t.Fatalf("hooks 未正確呼叫：opened=%v acked=%v", h.opened, h.acked)
	}
	if !h.card.visible || !h.c.CardOpen() {
		t.Error("卡片應顯示且狀態為開啟")
	}
	if h.card.x != 1100+CharX-CardW-cardGap {
		t.Errorf("卡片應貼齊角色本體左緣：x=%d", h.card.x)
	}
	if h.card.h != 300 || h.card.y != 600+WindowH-cardBottomGap-300 {
		t.Errorf("卡片應依內容高度 300 並與桌寵底緣對齊：y=%d h=%d", h.card.y, h.card.h)
	}
	if h.c.Click(h.at(400 * time.Millisecond)) {
		t.Error("卡片已開時不重複開")
	}
}

func TestCardClosedReturnsFocusOnEveryPath(t *testing.T) {
	for _, reason := range []CloseReason{CloseEsc, CloseButton, CloseBlur, CloseFeedback} {
		t.Run(string(reason), func(t *testing.T) {
			h := newHarness()
			h.c.Show(bubble(Alert), h.at(0))
			h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
			h.c.Click(h.at(300 * time.Millisecond))
			h.pet.focused = true // 實測：卡片隱藏後桌寵會短暫取得鍵盤
			h.card.calls, h.pet.calls = nil, nil
			h.c.CardClosed(reason)
			if h.card.visible || h.c.CardOpen() {
				t.Error("卡片應已隱藏")
			}
			if got := h.pet.calls; len(got) < 3 || got[0] != "pet.Hide" || got[1] != "pet.ShowInactive" {
				t.Errorf("應 Hide 再 ShowInactive 把鍵盤還給原 app：%v", got)
			}
			if h.pet.focused || !h.pet.visible {
				t.Error("歸還後桌寵應可見且不持有鍵盤")
			}
			h.c.CardClosed(reason) // 可重複呼叫
		})
	}
}

func TestCardClosedWithoutPetFocusDoesNotFlicker(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Alert), h.at(0))
	h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	h.c.Click(h.at(300 * time.Millisecond))
	h.pet.calls = nil
	h.c.CardClosed(CloseEsc)
	for _, c := range h.pet.calls {
		if c == "pet.Hide" || c == "pet.ShowInactive" {
			t.Errorf("桌寵沒有鍵盤時不該閃爍：%v", h.pet.calls)
		}
	}
}

func TestGuardReturnsKeyboardAfterPointerRelease(t *testing.T) {
	h := newHarness()
	h.pet.focused = true
	h.c.PetFocused()
	h.c.PetBuilt(false)
	h.env.run(guardDelay) // 登記檢查
	h.c.PetBuilt(false)   // Update 之後 view 重建
	h.env.run(guardCheck) // 判斷
	if h.pet.focused {
		t.Fatalf("守衛應把鍵盤還回去：%v", h.pet.calls)
	}
	if n := countCalls(h.pet, "pet.Hide"); n != 1 {
		t.Errorf("Hide 應只發生一次，實際 %d", n)
	}
}

func TestGuardWaitsWhilePressedAndRespectsCard(t *testing.T) {
	h := newHarness()
	h.pet.focused = true
	h.c.PetFocused()
	h.c.PointerDown()
	h.env.run(guardDelay)
	h.c.PetBuilt(true) // 還按著
	h.env.run(guardCheck)
	if !h.pet.focused {
		t.Fatal("按住期間不可隱藏桌寵")
	}
	h.c.PetBuilt(false)
	h.env.run(guardDelay)
	h.c.PetBuilt(false)
	h.card.visible = true // 卡片接手鍵盤
	h.env.run(guardCheck)
	if countCalls(h.pet, "pet.Hide") != 0 {
		t.Error("卡片開啟時守衛不可隱藏桌寵")
	}
}

func TestGuardCancelledByBlurAndCardOpen(t *testing.T) {
	h := newHarness()
	h.pet.focused = true
	h.c.PetFocused()
	h.c.PetBlurred()
	h.env.run(guardDelay)
	h.c.PetBuilt(false)
	h.env.run(guardCheck)
	if countCalls(h.pet, "pet.Hide") != 0 {
		t.Error("失去鍵盤後舊代數計時器應作廢")
	}
}

func countCalls(w *fakeWindow, name string) int {
	n := 0
	for _, c := range w.calls {
		if c == name {
			n++
		}
	}
	return n
}

func TestSleepAfterIdle(t *testing.T) {
	h := newHarness()
	h.c.Observe("s1", Calm, h.at(0))
	h.c.Paint(h.at(time.Second), 0, 0, false)
	v := h.c.Paint(h.at(SleepAfter+time.Minute), 0, 0, false)
	if v.Next != 0 || len(v.Frame.Ops) == 0 || v.Frame.Ops[0].Alpha >= 1 {
		t.Errorf("閒置過久應 sleep：Next=%v ops=%+v", v.Next, v.Frame.Ops)
	}
	h.c.Observe("s1", SideEye, h.at(SleepAfter+2*time.Minute))
	if v := h.c.Paint(h.at(SleepAfter+2*time.Minute), 0, 0, false); v.Next == 0 {
		t.Error("新事件應喚醒")
	}
}

func TestLowerMoodFromOtherSessionDoesNotInterruptAlert(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Alert), h.at(0))
	h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	h.c.Observe("s2", SideEye, h.at(time.Second))
	other := bubble(Curious)
	other.SessionID, other.Text = "s2", "別的 session"
	h.c.Show(other, h.at(2*time.Second))
	v := h.c.Paint(h.at(3*time.Second), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Alpha != 1 || v.Bubble.Text != "測試沒跑" {
		t.Fatalf("alert 氣泡應維持不變：%+v", v.Bubble)
	}
	// 同級可以覆蓋，與 Machine.Set 一致。
	peer := bubble(Alert)
	peer.SessionID, peer.Text = "s2", "同級提示"
	h.c.Show(peer, h.at(4*time.Second))
	if v := h.c.Paint(h.at(5*time.Second), 0, 0, false); v.Bubble.Text != "同級提示" {
		t.Fatalf("同級提示應可覆蓋：%+v", v.Bubble)
	}
}

// 進場每一幀：繪製用的 bv.Rect（已含四捨五入的位移）與 Region() 回傳的氣泡矩形完全相同，
// 氣泡畫在哪裡就在哪裡可點；位移四捨五入後逐幀單調回到原位。
func TestBubbleRectMatchesRegionEveryFadeInFrame(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Alert), h.at(0))
	rest := BubbleRect("測試沒跑")
	prevY, sawShift := rest.Y+bubbleRise, false
	for ms := 0; ms <= 260; ms += 8 {
		v := h.c.Paint(h.at(time.Duration(ms)*time.Millisecond), 0, 0, false)
		b := v.Bubble
		if !b.Visible || !b.Interactive {
			t.Fatalf("%dms 進場中的氣泡應可見且可互動：%+v", ms, b)
		}
		r, _ := h.c.Region()
		if got := r[len(r)-1]; got != b.Rect {
			t.Fatalf("%dms 輸入區域 %+v 與畫出的氣泡 %+v 不同", ms, got, b.Rect)
		}
		if want := rest.Y + int(math.Round(float64(b.DY))); b.Rect.Y != want || b.Rect.X != rest.X || b.Rect.W != rest.W || b.Rect.H != rest.H {
			t.Fatalf("%dms 矩形 %+v 應只有 Y 隨位移 %.2f 變動（靜止 %+v）", ms, b.Rect, b.DY, rest)
		}
		if b.Rect.Y > prevY {
			t.Fatalf("%dms 位移應單調回到原位：%d 之後出現 %d", ms, prevY, b.Rect.Y)
		}
		prevY, sawShift = b.Rect.Y, sawShift || b.Rect.Y != rest.Y
	}
	if !sawShift || prevY != rest.Y {
		t.Errorf("進場要有位移且最後回到原位：%d 對 %d", prevY, rest.Y)
	}
	// 減少動態：沒有位移，矩形就是靜止位置。
	h2 := newHarness()
	h2.c.SetReduceMotion(true)
	h2.c.Show(bubble(Alert), h2.at(0))
	if v := h2.c.Paint(h2.at(20*time.Millisecond), 0, 0, false); v.Bubble.Rect != rest {
		t.Errorf("減少動態不位移：%+v", v.Bubble.Rect)
	}
}

// 退場淡出中的氣泡只是殘影：仍畫出（Visible），但不可互動、不在輸入區域、Click 也不處理，
// 畫面與輸入規則寫在同一個 Interactive 旗標。
func TestFadingOutBubbleIsNotInteractive(t *testing.T) {
	h := newHarness()
	h.c.Show(bubble(Curious), h.at(0))
	h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	r, _ := h.c.Region()
	live := r[len(r)-1]
	if live != BubbleRect("測試沒跑") {
		t.Fatalf("靜止氣泡區域：%+v", live)
	}
	h.c.Paint(h.at(4100*time.Millisecond), 0, 0, false) // curious 降級
	v := h.c.Paint(h.at(4200*time.Millisecond), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Interactive {
		t.Fatalf("退場中應可見但不可互動：%+v", v.Bubble)
	}
	r, changed := h.c.Region()
	if !changed || covered(r, live.X+live.W/2, live.Y+live.H/2) {
		t.Errorf("退場開始就該把氣泡移出輸入區域（點擊穿透）：changed=%v", changed)
	}
	if h.c.Click(h.at(4200 * time.Millisecond)) {
		t.Error("退場中的殘影不該能開卡")
	}
}

// 實機 1920x1080、底部 Dock 74（有頭實機實測）：氣泡、開卡、展開收合、關卡的整個過程中，
// 控制器不移動桌寵視窗，視窗底緣始終等於螢幕最底緣（bottom_gap_px == 0），卡片完整留在工作區內。
func TestPetStaysOnScreenBottomThroughBubbleAndCard(t *testing.T) {
	screen, work := IRect{0, 0, 1920, 1080}, IRect{0, 25, 1920, 981}
	h := newHarness()
	h.c.cfg.Work = work
	h.pet.x, h.pet.y = DefaultPosition(screen, work)
	h.pet.w, h.pet.h = WindowW, WindowH
	checkPet := func(step string) {
		t.Helper()
		if got := h.pet.y + h.pet.h; got != screen.Y+screen.H {
			t.Errorf("%s：桌寵底緣 %d，應貼齊螢幕底緣 %d", step, got, screen.Y+screen.H)
		}
		if b := (IRect{h.card.x, h.card.y, h.card.w, h.card.h}); h.card.h > 0 &&
			(b.X < work.X || b.Y < work.Y || b.X+b.W > work.X+work.W || b.Y+b.H > work.Y+work.H) {
			t.Errorf("%s：卡片 %+v 超出工作區 %+v", step, b, work)
		}
	}
	checkPet("建立")
	h.c.Show(bubble(Alert), h.at(0))
	h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	checkPet("氣泡彈出")
	h.c.Click(h.at(300 * time.Millisecond))
	checkPet("開卡")
	for _, ch := range []int{380, 9999, 200} {
		h.c.ResizeCard(ch)
		checkPet("展開收合")
	}
	h.pet.focused = true // 卡片隱藏後桌寵偶爾取得鍵盤：Hide 再 ShowInactive 歸還
	h.c.CardClosed(CloseEsc)
	checkPet("關卡")
	for _, call := range h.pet.calls {
		if call == "pet.SetBounds" {
			t.Fatalf("控制器不該移動桌寵視窗：%v", h.pet.calls)
		}
	}
}

func TestControllerDismissFindingMatchesOnlyExactFindingID(t *testing.T) {
	h := newHarness()
	b1 := bubble(Alert)
	b1.FindingID = "boot-1"
	b1.Text = "舊告警"
	h.c.Show(b1, h.at(0))

	b2 := bubble(Alert)
	b2.FindingID = "boot-2"
	b2.Text = "新告警"
	h.c.Show(b2, h.at(100*time.Millisecond))

	// 遲到的舊卡 boot-1 回饋不可誤殺同 session 的新卡 boot-2。
	h.c.DismissFinding("boot-1", h.at(200*time.Millisecond))
	v := h.c.Paint(h.at(300*time.Millisecond), 0, 0, false)
	if !v.Bubble.Visible || v.Bubble.Text != "新告警" {
		t.Fatalf("stale DismissFinding cleared newer bubble: %+v", v.Bubble)
	}

	// 精確符合 boot-2 時才收起氣泡並回到 Calm。
	h.c.DismissFinding("boot-2", h.at(400*time.Millisecond))
	v2 := h.c.Paint(h.at(500*time.Millisecond), 0, 0, false)
	if v2.Bubble.Visible {
		t.Fatalf("matching DismissFinding left bubble visible: %+v", v2.Bubble)
	}
}
