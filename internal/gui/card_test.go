package gui

import (
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
)

// stubWindow 是 pet.Window 的記錄用假視窗，讓卡片的展開、關閉能接真的 pet.Controller 而不開原生視窗。
type stubWindow struct {
	mu               sync.Mutex
	visible, focused bool
	x, y, w, h       int
	hides, shows     int
}

func (w *stubWindow) Show()                { w.mu.Lock(); w.visible, w.shows = true, w.shows+1; w.mu.Unlock() }
func (w *stubWindow) ShowInactive()        { w.visible = true }
func (w *stubWindow) Hide()                { w.mu.Lock(); w.visible, w.hides = false, w.hides+1; w.mu.Unlock() }
func (w *stubWindow) IsVisible() bool      { w.mu.Lock(); defer w.mu.Unlock(); return w.visible }
func (w *stubWindow) IsFocused() bool      { return w.focused }
func (w *stubWindow) Position() (int, int) { return w.x, w.y }
func (w *stubWindow) SetBounds(x, y, cw, ch int) {
	w.mu.Lock()
	w.x, w.y, w.w, w.h = x, y, cw, ch
	w.mu.Unlock()
}
func (w *stubWindow) Update(fn func()) { fn() }

type stubEnv struct{}

func (stubEnv) After(time.Duration, func()) {}
func (stubEnv) Main(fn func())              { fn() }

// cardHarness 把 cardView 接到無頭 Tester：真的 pet.Controller、假視窗，非同步縫換成立即執行。
type cardHarness struct {
	*App
	pet, win *stubWindow
	tt       *ui.Tester
	mu       sync.Mutex
	acts     []ledger.Action
	fail     bool
	gate     chan struct{} // 非 nil 時 Feedback 卡在這裡，模擬寫入進行中
	queue    []func()      // later 的確定性 FIFO：測試用 flush 推進，順序與真實主執行緒佇列相同
	refreshN atomic.Int32  // finish 在回饋 goroutine 內呼叫 refresh，計數要原子
	now      time.Time
	card     ledger.Card
}

func newCardHarness(t *testing.T, c ledger.Card) *cardHarness {
	t.Helper()
	return newCardHarnessIn(t, c, pet.IRect{X: 0, Y: 0, W: 1440, H: 900})
}

func newCardHarnessIn(t *testing.T, c ledger.Card, work pet.IRect) *cardHarness {
	t.Helper()
	h := &cardHarness{pet: &stubWindow{x: min(1100, work.W-pet.WindowW), y: max(0, min(644, work.H-pet.WindowH)), visible: true}, win: &stubWindow{}, card: c, now: time.Unix(1, 0)}
	h.App = New(Options{Log: io.Discard, Feedback: func(_ context.Context, _ ledger.Card, act ledger.Action) error {
		if h.gate != nil {
			<-h.gate
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.acts = append(h.acts, act)
		if h.fail {
			return context.DeadlineExceeded
		}
		return nil
	}})
	h.runMain = func(fn func()) { fn() }
	h.later = func(fn func()) { h.queue = append(h.queue, fn) }
	h.refresh = func() { h.refreshN.Add(1) }
	h.ctrl = pet.NewController(pet.ControllerConfig{
		Renderer: pet.NewOrbRenderer(1), Pet: h.pet, Card: h.win, Env: stubEnv{},
		Work:  work,
		Hooks: pet.Hooks{OpenCard: h.openCard},
	})
	h.closeCard = func() { h.ctrl.CardClosed(pet.CloseFeedback) }
	h.show(t)
	h.tt = ui.NewTester(h.cardView, h.win.w, h.win.h)
	h.tt.Frame()
	return h
}

// show 讓氣泡出現並點擊開卡（真實的 Show、Paint、Click 流程），每次推進一秒以免撞到進場動畫。
func (h *cardHarness) show(t *testing.T) {
	t.Helper()
	h.cards[h.card.SessionID] = h.card
	h.ctrl.Show(BubbleFor(h.card), h.now)
	h.now = h.now.Add(time.Second)
	h.ctrl.Paint(h.now, 0, 0, false)
	if !h.ctrl.Click(h.now) {
		t.Fatal("點擊氣泡應開卡")
	}
}

// reopen 模擬使用者離開（失焦）後再點一則提示開新卡：舊卡尚未送達的延後事件仍留在佇列裡。
func (h *cardHarness) reopen(t *testing.T) {
	t.Helper()
	h.ctrl.CardClosed(pet.CloseBlur)
	h.now = h.now.Add(10 * time.Second)
	h.show(t)
	h.rebuild()
}

// flush 依序執行目前佇列（含執行途中新排入的），等同主執行緒在 view 建置結束後處理 later。
func (h *cardHarness) flush() {
	for len(h.queue) > 0 {
		fn := h.queue[0]
		h.queue = h.queue[1:]
		fn()
	}
}

// click 點文字並推進佇列，錯誤一律回報給呼叫端斷言。
func (h *cardHarness) click(label string) error {
	err := h.tt.Click(label)
	h.flush()
	return err
}

func (h *cardHarness) mustClick(t *testing.T, label string) {
	t.Helper()
	if err := h.click(label); err != nil {
		t.Fatalf("點 %q：%v", label, err)
	}
}

func (h *cardHarness) rebuild() { h.tt.SetSize(h.win.w, h.win.h); h.tt.Frame() }

func (h *cardHarness) actions() []ledger.Action {
	h.wg.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]ledger.Action(nil), h.acts...)
}

func cardFixture() ledger.Card {
	c := testCard(observer.TagHeadsUp, "high", observer.AttrMainAgent)
	c.Signal.Mood = pet.Alert
	return c
}

// 預設只露出狀態列、標題、說明與折疊列；怎麼查證與證據收著，舊的段落小標與標題列都不在。
func TestCardDefaultsToCollapsedMinimalView(t *testing.T) {
	h := newCardHarness(t, cardFixture())
	for _, want := range []string{"留意", "主 Agent 決定", "跳過了 migration 測試", "migration 像搬家前先量尺寸", detailsCollapsed, "×",
		"歸檔", "忽略", "原本就知道", "誤報"} {
		if !h.tt.HasText(want) {
			t.Errorf("預設卡片缺少 %q：%v", want, h.tt.Texts())
		}
	}
	texts := map[string]bool{}
	for _, s := range h.tt.Texts() {
		texts[s] = true
	}
	for _, gone := range []string{"go test ./db/...", "skip db tests", "STEP 8", detailsExpanded, "歸屬", "說明", "怎麼查證", "證據"} {
		if texts[gone] || (len(gone) > 6 && h.tt.HasText(gone)) {
			t.Errorf("預設卡片不該出現 %q", gone)
		}
	}
	if h.expanded {
		t.Error("開卡預設必須收合")
	}
	m := NewCardModel(cardFixture())
	if h.win.h != CardHeight(m, false) || h.win.w != pet.CardW {
		t.Errorf("卡片視窗應是收合高度 %d：%dx%d", CardHeight(m, false), h.win.w, h.win.h)
	}
}

// 展開顯示查證與證據、卡片向上延展（底緣不動）；收合再回來；每次開新卡片都回到收合。
func TestCardExpandGrowsUpwardAndReopenCollapses(t *testing.T) {
	h := newCardHarness(t, cardFixture())
	m := NewCardModel(cardFixture())
	bottom := h.win.y + h.win.h
	collapsedH, collapsedY := h.win.h, h.win.y

	h.mustClick(t, detailsCollapsed)
	h.rebuild()
	for _, want := range []string{detailsExpanded, "怎麼查證", "go test ./db/...", "STEP 8", "skip db tests"} {
		if !h.tt.HasText(want) {
			t.Errorf("展開後缺少 %q：%v", want, h.tt.Texts())
		}
	}
	if !h.expanded || h.win.h != CardHeight(m, true) || h.win.h <= collapsedH || h.win.y >= collapsedY || h.win.y+h.win.h != bottom {
		t.Errorf("展開要變高、頂緣上移、底緣不動：y=%d h=%d（原 %d,%d）底緣 %d", h.win.y, h.win.h, collapsedY, collapsedH, bottom)
	}
	if h.win.hides != 0 || !h.win.visible || !h.ctrl.CardOpen() {
		t.Error("展開不可關掉卡片")
	}

	h.mustClick(t, detailsExpanded)
	h.rebuild()
	if h.expanded || h.win.h != collapsedH || h.win.y != collapsedY || h.tt.HasText("go test ./db/...") {
		t.Errorf("收合要回到原位原高：y=%d h=%d", h.win.y, h.win.h)
	}

	h.mustClick(t, detailsCollapsed) // 展開後直接重開另一張卡片
	h.rebuild()
	if !h.expanded {
		t.Fatal("前置：應已展開")
	}
	h.reopen(t)
	if h.expanded || h.win.h != collapsedH || h.win.y != collapsedY || h.tt.HasText("go test ./db/...") {
		t.Errorf("重開要回到收合：expanded=%v y=%d h=%d", h.expanded, h.win.y, h.win.h)
	}
}

// 沒有查證與證據時整條折疊列不顯示。
func TestCardWithoutDetailsHasNoFoldRow(t *testing.T) {
	c := cardFixture()
	c.Signal.VerifyAction, c.Signal.Evidence = "", nil
	h := newCardHarness(t, c)
	if h.tt.HasText(detailsCollapsed) || h.tt.HasText(detailsExpanded) {
		t.Error("沒有可展開內容就不該有折疊列")
	}
}

// 四條關閉路徑都走同一條歸還焦點的路徑：Esc、右上關閉鈕、回饋鈕；點外部由 OnBlur 觸發（見 app.go）。
func TestCardClosePaths(t *testing.T) {
	t.Run("Esc", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		h.tt.Key(0, ui.KeyEscape)
		h.tt.Frame()
		h.flush()
		if h.win.visible || h.ctrl.CardOpen() {
			t.Error("Esc 要關閉卡片")
		}
	})
	t.Run("關閉鈕", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		h.mustClick(t, "×")
		if h.win.visible || h.ctrl.CardOpen() {
			t.Error("× 要關閉卡片")
		}
	})
	t.Run("回饋鈕", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		h.mustClick(t, "歸檔")
		if acts := h.actions(); len(acts) != 1 || acts[0] != ledger.Archive {
			t.Fatalf("動作 %v", acts)
		}
		if h.win.visible {
			t.Error("回饋成功要關閉卡片")
		}
	})
	t.Run("失焦", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		h.ctrl.CardClosed(pet.CloseBlur)
		if h.win.visible || h.ctrl.CardOpen() {
			t.Error("失焦要關閉卡片")
		}
	})
}

// 四種回饋語意各自對應正確的 ledger.Action，寫入失敗時卡片保持開啟並顯示可重試的錯誤。
func TestCardFourFeedbackActionsAndRetry(t *testing.T) {
	for _, tc := range []struct {
		label string
		act   ledger.Action
	}{{"歸檔", ledger.Archive}, {"忽略", ledger.Dismiss}, {"原本就知道", ledger.KnewThis}, {"誤報", ledger.FalsePositive}} {
		h := newCardHarness(t, cardFixture())
		h.mustClick(t, tc.label)
		if acts := h.actions(); len(acts) != 1 || acts[0] != tc.act {
			t.Errorf("%s 應送出 %s：%v", tc.label, tc.act, acts)
		}
	}
	h := newCardHarness(t, cardFixture())
	h.fail = true
	h.mustClick(t, "誤報")
	h.actions()
	h.rebuild()
	if !h.win.visible || !h.tt.HasText("寫入失敗，請稍後再試") {
		t.Fatalf("失敗要保持開啟並顯示錯誤：%v", h.tt.Texts())
	}
	h.fail = false
	h.mustClick(t, "歸檔")
	if acts := h.actions(); len(acts) != 2 || acts[1] != ledger.Archive || h.win.visible {
		t.Errorf("重試成功要關閉：%v visible=%v", acts, h.win.visible)
	}
}

// longCardFixture 的查證與證據展開後遠超卡片上限，內容區必須捲動。
func longCardFixture() ledger.Card {
	c := cardFixture()
	c.Signal.Evidence = nil
	for i := 1; i <= 9; i++ {
		c.Signal.Evidence = append(c.Signal.Evidence, observer.Evidence{
			Kind: observer.EvidenceTranscript, Ref: "STEP " + strconv.Itoa(i),
			Quote: "第 " + strconv.Itoa(i) + " 筆證據：agent 在這一步略過了整組 migration 測試，直接宣告完成並進入下一個任務",
		})
	}
	return c
}

// top 回傳文字目前的 y；Find 對被捲出內容區的文字回報零寬高，這時視為不可見而失敗。
func (h *cardHarness) top(t *testing.T, text string) float32 {
	t.Helper()
	r, ok := h.tt.Find(text)
	if !ok || r.H == 0 {
		t.Fatalf("%q 不在可見範圍：%+v ok=%v", text, r, ok)
	}
	return r.Y
}

func (h *cardHarness) hidden(text string) bool {
	r, ok := h.tt.Find(text)
	return !ok || r.H == 0
}

// 舊卡延遲抵達的關閉與縮放屬於舊世代：關閉、重開新卡後才處理佇列，新卡不被關也不被縮放。
func TestStaleDeferredCloseAndToggleDoNotTouchReopenedCard(t *testing.T) {
	t.Run("關閉", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		if err := h.tt.Click("×"); err != nil { // 排進佇列但還沒執行
			t.Fatal(err)
		}
		if len(h.queue) == 0 || !h.win.visible {
			t.Fatalf("前置：關閉應已排隊且卡片仍開著：queue=%d", len(h.queue))
		}
		oldGen := h.cardGen
		h.reopen(t)
		if h.cardGen == oldGen {
			t.Fatal("重開要換世代")
		}
		hides := h.win.hides
		h.flush()
		if !h.win.visible || !h.ctrl.CardOpen() || h.win.hides != hides {
			t.Errorf("舊卡的關閉不能關掉新卡：visible=%v open=%v hides %d→%d", h.win.visible, h.ctrl.CardOpen(), hides, h.win.hides)
		}
		// 直接以舊世代呼叫也一樣無效。
		h.closeAsync(oldGen, pet.CloseEsc)
		h.flush()
		if !h.win.visible || !h.ctrl.CardOpen() {
			t.Error("以舊世代呼叫 closeAsync 不該關閉新卡")
		}
		// 新卡自己的關閉照常生效。
		h.closeAsync(h.cardGen, pet.CloseEsc)
		h.flush()
		if h.win.visible || h.ctrl.CardOpen() {
			t.Error("目前世代的關閉要生效")
		}
	})
	t.Run("展開", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		collapsedH, collapsedY := h.win.h, h.win.y
		if err := h.tt.Click(detailsCollapsed); err != nil { // 展開旗標已切換，縮放還在佇列
			t.Fatal(err)
		}
		if !h.expanded || len(h.queue) == 0 {
			t.Fatalf("前置：展開旗標已切換且縮放已排隊：expanded=%v queue=%d", h.expanded, len(h.queue))
		}
		oldGen := h.cardGen
		m := NewCardModel(cardFixture())
		h.reopen(t)
		if h.expanded {
			t.Fatal("新卡必須是收合")
		}
		h.flush() // 舊卡的縮放此時才抵達
		if h.expanded || h.win.h != collapsedH || h.win.y != collapsedY {
			t.Errorf("舊卡的縮放不能作用到新卡：expanded=%v y=%d h=%d（應 %d,%d）", h.expanded, h.win.y, h.win.h, collapsedY, collapsedH)
		}
		h.toggleDetails(oldGen, m) // 舊世代直接呼叫：狀態與視窗都不動
		h.flush()
		if h.expanded || h.win.h != collapsedH {
			t.Errorf("以舊世代呼叫 toggleDetails 不該改動新卡：expanded=%v h=%d", h.expanded, h.win.h)
		}
		h.rebuild()
		if !h.tt.HasText(detailsCollapsed) || h.tt.HasText(detailsExpanded) {
			t.Error("新卡的折疊列應仍是收合")
		}
	})
}

// 每開新卡，內容區的捲動身分隨 cardGen 更換，從頂端開始；同一張卡內捲動位置照常保留。
func TestScrollRestartsAtTopForEachNewCard(t *testing.T) {
	// 說明本身就超過卡片上限：重開同一張長卡（收合）內容仍會溢出，沒有換身分的話捲動位置會被帶到新卡。
	c := cardFixture()
	paras := make([]string, 30)
	for i := range paras {
		paras[i] = "第 " + strconv.Itoa(i+1) + " 段說明：這一段刻意寫得很長，確保說明本身就把內容區撐到需要捲動才看得完"
	}
	c.Signal.ExplainMD = strings.Join(paras, "\n")
	h := newCardHarness(t, c)
	if h.win.h != pet.CardH {
		t.Fatalf("長說明應頂到上限 %d：%d", pet.CardH, h.win.h)
	}
	title0 := h.top(t, "跳過了 migration 測試")
	h.tt.Scroll(pet.CardW/2, 200, 0, 120)
	h.tt.Frame()
	if !h.hidden("跳過了 migration 測試") {
		t.Fatal("前置：標題應已捲出內容區")
	}
	h.tt.Frame()
	if !h.hidden("跳過了 migration 測試") {
		t.Error("同一張卡重建後捲動位置要保留")
	}
	h.reopen(t)
	if got := h.top(t, "跳過了 migration 測試"); got != title0 {
		t.Errorf("新卡必須從捲動頂端開始：標題 y=%v，頂端應為 %v", got, title0)
	}
}

// 進入忙碌立即排程重繪，且四個回饋按鈕全數停用（不可重複觸發、不取鍵盤焦點），完成後才恢復並關卡。
func TestBusyDisablesAllFeedbackControlsAndRepaintsImmediately(t *testing.T) {
	h := newCardHarness(t, cardFixture())
	h.gate = make(chan struct{})
	before := h.refreshN.Load()
	h.mustClick(t, "誤報")
	if got := h.refreshN.Load(); got <= before {
		t.Fatalf("進入忙碌後要立刻重繪：refresh %d→%d", before, got)
	}
	if !h.busy {
		t.Fatal("前置：應處於忙碌")
	}
	h.rebuild()
	for _, label := range []string{"歸檔", "忽略", "原本就知道", "誤報"} {
		a, ok := h.tt.Access(label)
		if !ok || !a.Disabled || a.Focusable {
			t.Errorf("忙碌時 %q 應停用且不可取得焦點：ok=%v %+v", label, ok, a)
		}
	}
	// 忙碌中再點任何回饋都不會重複送出。
	for _, label := range []string{"誤報", "原本就知道", "歸檔"} {
		_ = h.click(label) // 停用元素是否回報錯誤由 mygo 決定；斷言只看有沒有送出
	}
	close(h.gate)
	if acts := h.actions(); len(acts) != 1 || acts[0] != ledger.FalsePositive {
		t.Errorf("忙碌期間只能送出一次：%v", acts)
	}
	if h.win.visible {
		t.Error("成功後要關卡")
	}
}

// 失敗後回到可操作狀態，校準連結重新可聚焦。
func TestCalibrateLinkRecoversAfterFailure(t *testing.T) {
	h := newCardHarness(t, cardFixture())
	h.fail = true
	h.mustClick(t, "原本就知道")
	h.actions()
	h.rebuild()
	if a, ok := h.tt.Access("原本就知道"); !ok || a.Disabled || !a.Focusable {
		t.Errorf("失敗後應恢復可用：ok=%v %+v", ok, a)
	}
}

// 極小工作區（360×420）：卡片寬高被工作區限制，展開前後都不越界、底緣固定；長內容能捲到最後一筆證據。
func TestTinyWorkAreaKeepsCardInsideAndLongContentScrollsToEnd(t *testing.T) {
	work := pet.IRect{X: 0, Y: 0, W: 360, H: 420}
	h := newCardHarnessIn(t, longCardFixture(), work)
	inside := func(stage string) {
		t.Helper()
		if h.win.x < work.X || h.win.y < work.Y || h.win.x+h.win.w > work.X+work.W || h.win.y+h.win.h > work.Y+work.H-12 {
			t.Fatalf("%s：卡片 %d,%d %dx%d 超出 %+v 或壓進底部間距", stage, h.win.x, h.win.y, h.win.w, h.win.h, work)
		}
	}
	inside("收合")
	bottom := h.win.y + h.win.h
	h.mustClick(t, detailsCollapsed)
	h.rebuild()
	inside("展開")
	if h.win.h != work.H-12 || h.win.w != work.W {
		t.Errorf("展開應頂到工作區可用高 %d 與寬 %d：%dx%d", work.H-12, work.W, h.win.w, h.win.h)
	}
	if got := h.win.y + h.win.h; got != bottom {
		t.Errorf("展開前後底緣應固定：%d 對 %d", got, bottom)
	}

	last := "第 9 筆證據：agent 在這一步略過了整組 migration 測試，直接宣告完成並進入下一個任務"
	footer, ok := h.tt.Access("歸檔")
	if !ok {
		t.Fatal("找不到回饋列")
	}
	for i := 0; i < 30 && !h.visibleAbove(last, footer.Bounds.Y); i++ {
		h.tt.Scroll(float32(work.W)/2, 200, 0, 120)
		h.tt.Frame()
	}
	if !h.visibleAbove(last, footer.Bounds.Y) {
		r, _ := h.tt.Find(last)
		t.Errorf("長內容必須能捲到最後一筆證據：y=%v h=%v 回饋列頂 %v", r.Y, r.H, footer.Bounds.Y)
	}
	h.tt.Scroll(float32(work.W)/2, 200, 0, -5000) // 捲回頂端才點得到折疊列
	h.tt.Frame()
	h.mustClick(t, detailsExpanded)
	h.rebuild()
	inside("收合回來")
	if got := h.win.y + h.win.h; got != bottom {
		t.Errorf("收合回來底緣應固定：%d 對 %d", got, bottom)
	}
}

// visibleAbove 回報文字整段落在卡片內容區內（底緣不超過 limit）。
func (h *cardHarness) visibleAbove(text string, limit float32) bool {
	r, ok := h.tt.Find(text)
	return ok && r.H > 0 && r.Y >= 0 && r.Y+r.H <= limit
}
