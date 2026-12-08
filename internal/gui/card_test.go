package gui

import (
	"context"
	"io"
	"sync"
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
}

func newCardHarness(t *testing.T, c ledger.Card) *cardHarness {
	t.Helper()
	h := &cardHarness{pet: &stubWindow{x: 1100, y: 644, visible: true}, win: &stubWindow{}}
	h.App = New(Options{Log: io.Discard, Feedback: func(_ context.Context, _ ledger.Card, act ledger.Action) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.acts = append(h.acts, act)
		if h.fail {
			return context.DeadlineExceeded
		}
		return nil
	}})
	h.runMain = func(fn func()) { fn() }
	h.later = func(fn func()) { fn() }
	h.refresh = func() {}
	h.ctrl = pet.NewController(pet.ControllerConfig{
		Renderer: pet.NewOrbRenderer(1), Pet: h.pet, Card: h.win, Env: stubEnv{},
		Work:  pet.IRect{X: 0, Y: 0, W: 1440, H: 900},
		Hooks: pet.Hooks{OpenCard: h.openCard},
	})
	h.closeCard = func() { h.ctrl.CardClosed(pet.CloseFeedback) }
	h.cards[c.SessionID] = c
	b := BubbleFor(c)
	h.ctrl.Show(b, time.Unix(0, 0))
	h.ctrl.Paint(time.Unix(1, 0), 0, 0, false)
	if !h.ctrl.Click(time.Unix(1, 0)) {
		t.Fatal("點擊氣泡應開卡")
	}
	h.tt = ui.NewTester(h.cardView, pet.CardW, h.win.h)
	h.tt.Frame()
	return h
}

func (h *cardHarness) rebuild() { h.tt.SetSize(pet.CardW, h.win.h); h.tt.Frame() }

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

	if err := h.tt.Click(detailsCollapsed); err != nil {
		t.Fatal(err)
	}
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

	if err := h.tt.Click(detailsExpanded); err != nil {
		t.Fatal(err)
	}
	h.rebuild()
	if h.expanded || h.win.h != collapsedH || h.win.y != collapsedY || h.tt.HasText("go test ./db/...") {
		t.Errorf("收合要回到原位原高：y=%d h=%d", h.win.y, h.win.h)
	}

	_ = h.tt.Click(detailsCollapsed) // 展開後直接重開另一張卡片
	h.rebuild()
	h.cards["s2"] = cardFixture()
	h.openCard(pet.Bubble{SessionID: "s2"})
	if h.expanded {
		t.Error("openCard 要把展開狀態重置為收合")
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
		if h.win.visible || h.ctrl.CardOpen() {
			t.Error("Esc 要關閉卡片")
		}
	})
	t.Run("關閉鈕", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		if err := h.tt.Click("×"); err != nil {
			t.Fatal(err)
		}
		if h.win.visible || h.ctrl.CardOpen() {
			t.Error("× 要關閉卡片")
		}
	})
	t.Run("回饋鈕", func(t *testing.T) {
		h := newCardHarness(t, cardFixture())
		if err := h.tt.Click("歸檔"); err != nil {
			t.Fatal(err)
		}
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
		if err := h.tt.Click(tc.label); err != nil {
			t.Fatalf("%s：%v", tc.label, err)
		}
		if acts := h.actions(); len(acts) != 1 || acts[0] != tc.act {
			t.Errorf("%s 應送出 %s：%v", tc.label, tc.act, acts)
		}
	}
	h := newCardHarness(t, cardFixture())
	h.fail = true
	_ = h.tt.Click("誤報")
	h.actions()
	h.rebuild()
	if !h.win.visible || !h.tt.HasText("寫入失敗，請稍後再試") {
		t.Fatalf("失敗要保持開啟並顯示錯誤：%v", h.tt.Texts())
	}
	h.fail = false
	if err := h.tt.Click("歸檔"); err != nil {
		t.Fatal(err)
	}
	if acts := h.actions(); len(acts) != 2 || acts[1] != ledger.Archive || h.win.visible {
		t.Errorf("重試成功要關閉：%v visible=%v", acts, h.win.visible)
	}
}
