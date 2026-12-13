package gui

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"sync"
	"time"

	"github.com/Cyenoch/mygoui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/pet"
)

// Options 是桌寵 GUI 的依賴。
type Options struct {
	// Loaded 是 pet.LoadRenderer 的結果；Renderer 永遠可用。
	Loaded pet.Loaded
	// Feedback 處理 Detail Card 的四顆按鈕。它在背景 goroutine 執行，不會卡住 UI 執行緒；
	// 成功就關卡片並歸還焦點，失敗就把錯誤顯示在卡片底部並保持開啟。
	Feedback func(ctx context.Context, card ledger.Card, act ledger.Action) error
	// Ack 通知審查管線使用者看過這個 session 的提示。
	Ack func(sessionID string)
	// AckAlert 依告警世代通知審查管線；若提供，可避免舊卡片的 Ack 誤清同 session 更新的未讀告警。
	AckAlert func(sessionID string, gen uint64)
	// Control 提供原生「狀態與引導小卡」的環境偵測、掛載、金鑰與偏好回呼；nil 時不啟用狀態小卡。
	Control *ControlActions
	// OpenControlOnStart 為 true 時，桌寵啟動並完成首次環境快檢後直接展開狀態與引導小卡。
	OpenControlOnStart bool
	Log                io.Writer
}

// App 是原生桌寵：一個透明桌寵視窗（角色加短氣泡）與一個 Detail Card 視窗。
// Run 必須在 main goroutine 呼叫；Present 與 Observe 可從任何 goroutine 呼叫。
type App struct {
	opts Options

	mu       sync.Mutex
	ready    bool
	queued   []func()
	ctrl     *pet.Controller
	cards    map[string]ledger.Card // 每個 session 最新一則訊號，點擊氣泡時對應到卡片內容
	cur      ledger.Card
	hasCur   bool
	busy     bool
	errMsg   string
	expanded bool // 查證與證據是否展開；每次開新卡片都重置為收合
	quit     bool
	cardGen  uint64 // 每開一次卡片加一；舊回饋完成時靠它辨認自己已過期
	closing  bool

	// 狀態與引導小卡狀態（全部受 mu 保護）
	controlOpen    bool
	controlSnap    ControlSnapshot
	controlBusy    bool
	controlTesting bool
	controlStatus  string
	controlErr     bool
	copiedOMP      bool
	copiedPrompt   bool
	copyGen        uint64

	petWin  *mygo.Window
	cardWin *mygo.Window
	cache   bitmaps // 只在桌寵視窗的 UI 執行緒使用

	// 進行中的回饋 goroutine：離開事件迴圈時先取消再等它們收尾，帳本才能安全關閉。
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// 測試縫：預設綁真實視窗，無頭測試換成假的。
	runMain   func(func())
	later     func(func()) // 在目前的 view 建置結束後於主執行緒依序（FIFO）執行；預設走 cardWin.Update
	refresh   func()
	closeCard func()
}

// New 建立 App。視窗要等原生事件迴圈就緒後才會建立。
func New(opts Options) *App {
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	a := &App{opts: opts, cards: map[string]ledger.Card{}, cache: bitmaps{}, runMain: mygo.RunOnMain}
	// Window.Update 把 fn 非同步排進 mygo 的主執行緒佇列（單一 FIFO，不等待、不重入），
	// 所以 view 建置途中呼叫是安全的，先排的先跑，也不用另起 goroutine；事件迴圈結束後 mygo 直接丟棄。
	a.later = func(fn func()) { a.cardWin.Update(fn) }
	a.ctx, a.cancel = context.WithCancel(context.Background())
	a.refresh = func() { a.cardWin.Update(func() {}) }
	a.closeCard = func() { a.ctrl.CardClosed(pet.CloseFeedback) }
	return a
}

// shutdown 取消進行中的回饋並等它們結束；之後的回饋一律不再啟動。
func (a *App) shutdown() {
	a.mu.Lock()
	a.closing = true
	a.mu.Unlock()
	a.cancel()
	a.wg.Wait()
}

// Run 啟動原生事件迴圈並阻塞到結束。mygo 會自行處理 SIGINT 與 SIGTERM，等同呼叫 Quit。
func (a *App) Run() error {
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory) // 無 Dock 圖示
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.mu.Lock(); a.quit = true; a.mu.Unlock() })
	mygo.App.OnQuitCanceled(func() { a.mu.Lock(); a.quit = false; a.mu.Unlock() })
	mygo.App.WhenReady(a.build)
	err := mygo.App.Run()
	a.shutdown()
	return err
}

// Quit 要求結束事件迴圈。
func (a *App) Quit() { mygo.App.Quit() }

// OpenControl 開啟狀態與引導小卡（有未讀風險時讓位不開啟）。
func (a *App) OpenControl() {
	now := time.Now()
	a.do(func() {
		if a.ctrl != nil {
			a.ctrl.OpenControl(now)
		}
	})
}

// Welcome 顯示首次或未就緒時的溫和無紅點招呼氣泡。
func (a *App) Welcome(text string) {
	now := time.Now()
	a.do(func() {
		if a.ctrl != nil {
			a.ctrl.Welcome(text, now)
		}
	})
}

// Present 顯示一則通過全部防線、mood 達 Lv.2 以上的訊號。
func (a *App) Present(c ledger.Card) {
	now := time.Now()
	a.do(func() {
		a.mu.Lock()
		a.cards[c.SessionID] = c
		a.mu.Unlock()
		a.ctrl.Show(BubbleFor(c), now)
	})
}

// Observe 鏡像審查管線回報的 mood（含 Stage 1 的 side_eye 微表情與自動降級）。
func (a *App) Observe(session string, mood pet.Mood) {
	now := time.Now()
	a.do(func() { a.ctrl.Observe(session, mood, now) })
}

// Activity 回報宿主 agent 這一輪的進度：工作中桌寵低調側看，回合結束平滑回 calm；不出氣泡、不搶焦點。
func (a *App) Activity(session string, act pet.Activity) {
	now := time.Now()
	a.do(func() { a.ctrl.Activity(session, act, now) })
}

// Notice 顯示一則約 3 秒自動消失的便箋（開場確認、doctor --ping 的回應）；glance 為 true 時同時側目。
func (a *App) Notice(text string, glance bool) {
	now := time.Now()
	a.do(func() { a.ctrl.Notice(text, glance, now) })
}

// Murmur 顯示一則約 4.5 秒自動淡出的日常回合角色碎念：無警告點、不可點開 Detail Card、不改 mood。
func (a *App) Murmur(text string) {
	now := time.Now()
	a.do(func() { a.ctrl.Murmur(text, now) })
}

// DismissFinding 在回饋完成後，僅當目前快取、顯示氣泡或開啟中的卡片 FindingID 相符時才清除，
// 避免遲到的舊回饋依 session_id 誤殺同 session 剛抵達的新告警。
func (a *App) DismissFinding(findingID string) {
	if findingID == "" {
		return
	}
	now := time.Now()
	a.do(func() {
		a.mu.Lock()
		for sid, existing := range a.cards {
			if existing.FindingID == findingID {
				delete(a.cards, sid)
			}
		}
		closeCur := a.hasCur && a.cur.FindingID == findingID
		if closeCur {
			a.hasCur = false
			a.busy = false
			a.errMsg = ""
			a.cardGen++
		}
		ctrl := a.ctrl
		closing := a.closing
		a.mu.Unlock()
		if ctrl != nil {
			ctrl.DismissFinding(findingID, now)
		}
		if closeCur && !closing && a.ctx.Err() == nil {
			a.runMain(a.closeCard)
		}
	})
}

// do 在視窗就緒後執行 fn；就緒前的呼叫排隊，不丟事件。
func (a *App) do(fn func()) {
	a.mu.Lock()
	if !a.ready {
		a.queued = append(a.queued, fn)
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	fn()
}

func toIRect(r mygo.Rectangle) pet.IRect { return pet.IRect{X: r.X, Y: r.Y, W: r.Width, H: r.Height} }

// dockArea 回傳桌寵要貼齊底緣的區域。macOS 的 WorkArea 把整個 Dock 高度扣掉，用它貼底會讓半身像懸空，
// 所以貼完整螢幕邊界（Dock 預設居中，右下角不會被擋）。Windows 與 Linux 的工作列通常橫跨整個底緣，
// 貼 Bounds 會蓋住時鐘與系統匣，維持貼工作區。
func dockArea(goos string, bounds, work pet.IRect) pet.IRect {
	if goos == "darwin" {
		return bounds
	}
	return work
}

// winAdapter 讓 *mygo.Window 符合 pet.Window。
type winAdapter struct{ w *mygo.Window }

func (w winAdapter) Show()                { w.w.Show() }
func (w winAdapter) ShowInactive()        { w.w.ShowInactive() }
func (w winAdapter) Hide()                { w.w.Hide() }
func (w winAdapter) IsVisible() bool      { return w.w.IsVisible() }
func (w winAdapter) IsFocused() bool      { return w.w.IsFocused() }
func (w winAdapter) Position() (int, int) { return w.w.Position() }
func (w winAdapter) SetBounds(x, y, cw, ch int) {
	w.w.SetBounds(mygo.Rectangle{X: x, Y: y, Width: cw, Height: ch})
}
func (w winAdapter) Update(fn func()) { w.w.Update(fn) }

type env struct{}

func (env) After(d time.Duration, fn func()) { time.AfterFunc(d, fn) }
func (env) Main(fn func())                   { mygo.RunOnMain(fn) }

// build 在原生事件迴圈就緒後建立兩個視窗與控制器，對齊 internal/spike/windowprobe 已驗證的模式。
func (a *App) build() {
	initPlatformFonts(a.opts.Log)
	d := mygo.Screen.PrimaryDisplay()
	wa := toIRect(d.WorkArea)
	px, py := pet.DefaultPosition(dockArea(runtime.GOOS, toIRect(d.Bounds), wa), wa)

	petRect := mygo.Rectangle{X: px, Y: py, Width: pet.WindowW, Height: pet.WindowH}
	a.petWin = mygo.NewWindow(mygo.WindowOptions{
		Title: "SideEye", X: px, Y: py, Width: pet.WindowW, Height: pet.WindowH,
		Transparent: true, Frameless: true, AlwaysOnTop: true, SkipTaskbar: true, DisableShadow: true,
		DisableResize: true, Panel: true, Hidden: true, Content: ui.View(a.petView),
	})
	// 卡片是無框懸浮的 popover：沒有系統標題列，圓角與陰影由視窗負責，邊框由內容畫。
	// 視窗底色先塗 slate 2，圓角之外不會露出別的顏色。
	a.cardWin = mygo.NewWindow(mygo.WindowOptions{
		Title: "SideEye", Panel: true, Hidden: true, Width: pet.CardW, Height: pet.CardH,
		Frameless: true, Transparent: true, CornerRadius: cardRadius, AlwaysOnTop: true, SkipTaskbar: true,
		DisableResize: true, Content: ui.View(a.cardView),
	})
	// 視窗還沒排上螢幕：先剝掉 macOS 讓 AppKit 夾回 Dock 之上的 Titled 樣式，再把桌寵放回貼底的座標。
	mygo.RunOnMain(func() {
		overlayPetPanel(newPanelOps(a.petWin.NativeHandle()))
		a.petWin.SetBounds(petRect)
		raiseCardPanel(newPanelOps(a.cardWin.NativeHandle()))
	})
	hooks := pet.Hooks{OpenCard: a.openCard, Ack: a.opts.Ack, AckAlert: a.opts.AckAlert}
	if a.opts.Control != nil {
		hooks.OpenControl = a.openControl
		hooks.ControlClosed = a.controlClosed
	}
	a.ctrl = pet.NewController(pet.ControllerConfig{
		Renderer: a.opts.Loaded.Renderer, Character: a.opts.Loaded.Character,
		Pet: winAdapter{a.petWin}, Card: winAdapter{a.cardWin}, Env: env{}, Work: wa,
		Hooks: hooks,
	})
	a.petWin.OnFocus(a.ctrl.PetFocused)
	a.petWin.OnBlur(a.ctrl.PetBlurred)
	// 關閉改為隱藏，失去焦點也關閉並歸還鍵盤。退出中不攔截，否則 App.Quit 與 SIGTERM 會被取消。
	a.cardWin.OnClose(func(e *mygo.CloseEvent) {
		a.mu.Lock()
		quitting := a.quit
		a.mu.Unlock()
		if quitting {
			return
		}
		e.PreventDefault()
		a.ctrl.CardClosed(pet.CloseEsc)
	})
	a.cardWin.OnBlur(func() { a.ctrl.CardClosed(pet.CloseBlur) })

	a.petWin.ShowInactive() // 事件都註冊完才顯示，且不取焦點
	if l := a.opts.Loaded; l.FellBack {
		target := "內嵌預設角色包"
		if l.Renderer != nil && l.Renderer.Name() == "orb" {
			target = "極簡狀態圓標"
		}
		fmt.Fprintf(a.opts.Log, "sideeye: 角色包載入失敗，改用%s：%v\n", target, l.Err)
	}

	a.drain()
	a.runStartupInspect()
}

// drain 依序執行就緒前排隊的事件，直到佇列真的空了才標記就緒。
// 執行期間進來的事件（ready 仍是 false）會接在佇列尾端，不會插到舊事件前面。
func (a *App) drain() {
	a.mu.Lock()
	for len(a.queued) > 0 {
		q := a.queued
		a.queued = nil
		a.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		a.mu.Lock()
	}
	a.ready = true
	a.mu.Unlock()
}

func (a *App) openCard(b pet.Bubble) int {
	a.mu.Lock()
	a.controlOpen = false
	a.cur, a.hasCur = a.cards[b.SessionID], true
	h := CardHeight(NewCardModel(a.cur), false)
	a.busy, a.errMsg, a.expanded = false, "", false
	a.cardGen++
	a.mu.Unlock()
	a.refresh()
	return h
}

// closeAsync 從卡片的建置裡關閉卡片（Esc 與關閉鈕）。Hide 與焦點歸還排到建置結束之後才跑，
// 不在自己的 view 建置途中隱藏自己的視窗。gen 是發出請求的那張卡片：延後抵達時若已換開新卡，
// 這個關閉屬於舊卡，直接丟棄。
func (a *App) closeAsync(gen uint64, r pet.CloseReason) {
	a.later(func() {
		if a.currentGen() != gen {
			return
		}
		a.ctrl.CardClosed(r)
	})
}

func (a *App) currentGen() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cardGen
}

// toggleDetails 展開或收合查證與證據，並讓卡片依新高度重新定位：底緣不動，向上延展。
// 內容高度由 CardHeight 估算，與桌寵的輸入區域無關；失焦關閉不受影響，因為視窗沒有換手。
// gen 是發出請求的那張卡片：世代不符就什麼都不改；展開狀態與高度在同一把鎖內算好，
// 延後的縮放抵達時再核對一次，舊卡的縮放不會落到剛開啟的新卡上。
func (a *App) toggleDetails(gen uint64, m CardModel) {
	a.mu.Lock()
	if gen != a.cardGen {
		a.mu.Unlock()
		return
	}
	a.expanded = !a.expanded
	h := CardHeight(m, a.expanded)
	a.mu.Unlock()
	a.later(func() {
		if a.currentGen() != gen {
			return
		}
		a.ctrl.ResizeCard(h)
		a.refresh()
	})
}

// bubbleRadius 是氣泡圓角；高度 40 的氣泡取 12，圓而不膨。
const bubbleRadius = 12

// petView 建置桌寵視窗：透明背景，角色與氣泡都畫在視窗內，輸入區域只涵蓋它們。
func (a *App) petView(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	now := time.Now()
	a.ctrl.SetReduceMotion(c.Preferences().ReduceMotion)
	dark := c.Theme().Dark

	cur := mygo.Screen.CursorScreenPoint()
	wx, wy := a.petWin.Position()
	v := a.ctrl.Paint(now, float32(cur.X-wx), float32(cur.Y-wy), true)

	if rects, changed := a.ctrl.Region(); changed {
		out := make([]mygo.Rectangle, len(rects))
		for i, r := range rects {
			out[i] = mygo.Rectangle{X: r.X, Y: r.Y, Width: r.W, Height: r.H}
		}
		a.petWin.SetInputRegion(out)
	}

	clicked, held := false, false
	ui.Column(c).Fill().Children(func() {
		ch := ui.Column(c).Absolute().Left(pet.CharX).Top(pet.CharY).Size(pet.CharSize, pet.CharSize).Cursor(ui.CursorPointer)
		ch.ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind == ui.InputPointerDown {
				a.ctrl.PointerDown()
			}
		})
		_, h := ch.PressedButton() // 不用 Pressed()：指標移出元素它就變 false
		held = held || h
		frame := v.Frame
		ch.Draw(func(p *ui.Painter, r ui.Rect) { drawFrame(p, r.X-pet.CharX, r.Y-pet.CharY, frame, dark, a.cache) })
		clicked = clicked || ch.Clicked()

		if b := v.Bubble; b.Visible {
			// 氣泡矩形（已含進場位移）由 pet.BubbleRect 依文字估出，輸入區域用同一個矩形，氣泡外的透明區照樣穿透。
			// 退場淡出中的殘影不可互動：不顯示手形游標、不收點擊，輸入區域也已不含它。
			// 標記點與文字在同一個 Row 內垂直置中，不再另外用絕對座標壓在角落。
			box := ui.Row(c).Absolute().Left(float32(b.Rect.X)).Top(float32(b.Rect.Y)).Size(float32(b.Rect.W), float32(b.Rect.H)).
				Background(uiColor(pet.TokBubbleBg, dark, 1)).Radius(bubbleRadius).Border(1, uiColor(pet.TokBubbleEdge, dark, 1)).
				Padding(0, pet.BubblePadX).Gap(pet.BubbleGap).AlignItems(ui.Center).Opacity(b.Alpha)
			if b.Interactive {
				box.Cursor(ui.CursorPointer)
				box.ObserveInput(func(ev ui.InputEvent) {
					if ev.Kind == ui.InputPointerDown {
						a.ctrl.PointerDown() // 比 FocusGuard 的焦點事件早到，避免點擊氣泡被當成搶焦點
					}
				})
				_, h := box.PressedButton()
				held = held || h
			}
			box.Children(func() {
				// 語意標記點：日常角色碎念不帶警告點；高嚴重度改為方形，不只靠顏色區分（對齊 Detail Card 的標記）。
				if b.Accent != "" {
					dot := ui.Box(c).Size(pet.BubbleDot, pet.BubbleDot).Shrink(0).Background(uiColor(b.Accent, dark, 1)).Radius(pet.BubbleDot / 2)
					if b.Accent == pet.TokTomato9 {
						dot.Radius(2)
					}
				}
				ui.Text(c, b.Text).Font(theme.FontFamily(c)).FontSize(pet.BubbleFont).TextColor(uiColor(pet.TokBubbleText, dark, 1)).Grow(1).MaxLines(1).Ellipsis("…")
			})
			if b.Interactive {
				clicked = clicked || box.Clicked()
			}
		}
	})
	a.ctrl.PetBuilt(held)
	if clicked {
		a.ctrl.Click(now)
	}
	if v.Next > 0 && !c.WindowHidden() {
		c.After(v.Next)
	}
}

// feedback 在背景 goroutine 處理按鈕：SQLite 與檔案寫入不卡 UI 執行緒，結果透過 runMain 回到主執行緒。
func (a *App) feedback(act ledger.Action) {
	a.mu.Lock()
	if a.busy || !a.hasCur || a.opts.Feedback == nil || a.closing {
		a.mu.Unlock()
		return
	}
	a.busy, a.errMsg = true, ""
	card, gen := a.cur, a.cardGen
	a.wg.Add(1)
	a.mu.Unlock()
	a.later(a.refresh) // 忙碌態立刻重繪，按鈕馬上停用；view 建置中不重入 Update，走延後佇列
	go func() {
		defer a.wg.Done()
		ctx, cancel := context.WithTimeout(a.ctx, ledger.DefaultTimeout+time.Second)
		defer cancel()
		err := a.opts.Feedback(ctx, card, act)
		if a.ctx.Err() != nil { // 正在結束：事件迴圈可能已停，不再回主執行緒
			return
		}
		a.runMain(func() { a.finish(gen, act, err) })
	}()
}

// finish 在主執行緒套用回饋結果。卡片世代不符代表使用者在回饋期間已換開新卡片，
// 這個結果不能關掉新卡片，也不能把錯誤寫到新卡片上。
func (a *App) finish(gen uint64, act ledger.Action, err error) {
	a.mu.Lock()
	if gen != a.cardGen {
		a.mu.Unlock()
		if err != nil {
			fmt.Fprintf(a.opts.Log, "sideeye: 回饋 %s 失敗：%v\n", act, err)
		}
		return
	}
	a.busy = false
	if err != nil {
		a.errMsg = "寫入失敗，請稍後再試"
	}
	a.mu.Unlock()
	if err != nil {
		fmt.Fprintf(a.opts.Log, "sideeye: 回饋 %s 失敗：%v\n", act, err)
		a.refresh()
		return
	}
	a.closeCard()
}
