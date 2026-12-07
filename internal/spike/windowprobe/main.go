// Command windowprobe 是 M1.5 的透明穿透與 Panel 焦點 Spike，實測完成後刪除（見 docs/MYGO_SPIKE_NOTES.md 第 7 節）。
// 桌寵視窗：透明、無框、置頂，只有角色圓形接收滑鼠（SetInputRegion）。
// Detail Card：Panel 視窗，點角色開啟，Esc、關閉鈕、點外部（OnBlur）關閉。
// 桌寵視窗預設也是 Panel（非啟用，點它不會讓 SideEye 變成前景 app），建立時 Hidden、以 ShowInactive 顯示。
// 所有事件以 `spike t=<ms> ...` 逐行寫到 stderr，供外部驅動腳本核對。
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Cyenoch/mygoui"
	"github.com/Cyenoch/mygoui/form"
	"github.com/Cyenoch/mygoui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	winSize = 160 // 桌寵視窗邊長（DIP）
	pad     = 32  // 角色與視窗邊緣的距離
	body    = winSize - 2*pad
	radius  = body / 2 // 繪製的圓與輸入區域共用，靜態與呼吸態都不變
	step    = 4        // circleRegion 橫條高度
)

var (
	start    = time.Now()
	frames   atomic.Int64 // 桌寵 Draw 回呼次數，換算 FPS
	breathe  = flag.Bool("breathe", false, "待機呼吸動畫（每幀重畫，只變色不變形），預設為靜止待機")
	petX     = flag.Int("x", 400, "桌寵視窗 X（DIP）")
	petY     = flag.Int("y", 300, "桌寵視窗 Y（DIP）")
	petPanel = flag.Bool("pet-panel", true, "桌寵視窗用 Panel；false 為一般視窗，供對照點擊是否啟用 app")
	petGuard = flag.Bool("pet-guard", true, "桌寵取得鍵盤超過 300 毫秒且卡片未開時，Hide 再 ShowInactive 把鍵盤還給原 app")
)

// circleRegion 回傳圓心 (cx,cy)、半徑 r 的輸入區域，以每 step 高的橫條近似。
// 每個矩形都完整落在圓內，所以圓外的透明角落不會攔點擊。
// ponytail: 橫條近似，邊緣最多少 r-sqrt(r*r-step*step/4) 個 DIP；要更貼再縮小 step。
func circleRegion(cx, cy, r, step int) []mygo.Rectangle {
	var out []mygo.Rectangle
	for y := cy - r; y < cy+r; y += step {
		h := min(step, cy+r-y)
		far := max(abs(y-cy), abs(y+h-cy)) // 橫條上離圓心最遠的 y 偏移
		half := int(math.Sqrt(float64(r*r - far*far)))
		if half > 0 {
			out = append(out, mygo.Rectangle{X: cx - half, Y: y, Width: 2 * half, Height: h})
		}
	}
	return out
}

// lift 給色版加亮度，上限 255，避免 uint8 溢位繞回。
func lift(v, k uint8) uint8 { return uint8(min(int(v)+int(k), 255)) }

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// logw 是日誌輸出，測試時換成緩衝區。
var logw io.Writer = os.Stderr

func logf(format string, a ...any) {
	fmt.Fprintf(logw, "spike t=%d %s\n", time.Since(start).Milliseconds(), fmt.Sprintf(format, a...))
}

// markers 是驗收手冊預定打進卡片的標記。日誌只記字數與出現了哪些標記，不記輸入原文，
// 避免誤把使用者打的密碼或 token 寫進 stderr。
var markers = []string{"c1", "c2", "c3"}

func inputSummary(text string) string {
	var found []string
	for _, m := range markers {
		if strings.Contains(text, m) {
			found = append(found, m)
		}
	}
	return fmt.Sprintf("len=%d markers=[%s]", len(text), strings.Join(found, ","))
}

// guard 是桌寵鍵盤守衛的狀態機：桌寵取得鍵盤後，等滑鼠放開且卡片沒有開啟，才把鍵盤還給原 app。
// 每次取得鍵盤產生新的代數（gen），計時器只對自己那一代有效；失去鍵盤、開卡都讓舊代數作廢。
// 按住狀態：ObserveInput 在指標按下事件送達的當下（下一次建置之前）就設為按著；
// 只有 view 建置時讀到的 Element.PressedButton()（按下期間不論指標在哪都為真）為 false 才清回去。
// 放開事件不清除：放開之後、處理 Clicked()（開卡會 cancel）的那次建置結束之前，保護必須還在，
// 否則計時器區塊可能插在「放開事件」與「處理點擊的建置」之間而隱藏桌寵。建置與計時器區塊
// 都在主執行緒，一次建置跑完之前區塊不會插進來，所以由建置清除就涵蓋到 Clicked() 處理完。
// 不認 Element.Pressed()：它在指標移出元素範圍時就回傳 false，拖出圓外按著也會被當成已放開。
// 觸發前還要求登記之後至少又建置過一次，確保 pressed 不是登記之前的舊值。
// 除了計時器 goroutine，所有方法都在 mygo 主執行緒呼叫；mu 只保護計時器 goroutine 與主執行緒的交會。
type guard struct {
	mu      sync.Mutex
	gen     uint64
	armed   bool
	pressed bool
	builds  uint64 // view 建置次數
	sampled uint64 // 取得鍵盤或登記檢查時的 builds
}

type guardAction int

const (
	guardSkip guardAction = iota // 這一代已作廢或已處理，什麼都不做
	guardWait                    // 還按著，或登記後尚未重建，稍後再檢查同一代
	guardHide                    // 條件成立，Hide 再 ShowInactive
)

// focus 在桌寵取得鍵盤時呼叫，回傳這一代的編號。
func (g *guard) focus() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gen++
	g.armed = true
	g.sampled = g.builds
	return g.gen
}

// cancel 在桌寵失去鍵盤或卡片開啟時呼叫，讓進行中的計時器作廢。
func (g *guard) cancel() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gen++
	g.armed = false
}

// observe 在每次 view 建置時呼叫，pressed 為 PressedButton() 的結果。
func (g *guard) observe(pressed bool) {
	g.mu.Lock()
	g.pressed = pressed
	g.builds++
	g.mu.Unlock()
}

// pointerDown 在按下事件送達時呼叫，早於下一次建置，補上「事件已到、建置未到」的空隙。
func (g *guard) pointerDown() {
	g.mu.Lock()
	g.pressed = true
	g.mu.Unlock()
}

// request 登記一次檢查：之後 fire 要看到比現在更新的 observe 才算數。
func (g *guard) request(gen uint64) {
	g.mu.Lock()
	if gen == g.gen && g.armed {
		g.sampled = g.builds
	}
	g.mu.Unlock()
}

// fire 判斷這一代能否觸發。hide 成立後這一代立即作廢，同一代不會觸發第二次。
func (g *guard) fire(gen uint64) guardAction {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case gen != g.gen || !g.armed:
		return guardSkip
	case g.builds <= g.sampled || g.pressed:
		return guardWait
	}
	g.gen++
	g.armed = false
	return guardHide
}

type petWindow interface {
	IsFocused() bool
	Hide()
	ShowInactive()
}

// runGuard 把代數比對、按住檢查與 Hide、ShowInactive 放在同一次呼叫裡。
// 必須在主執行緒呼叫（mygo.RunOnMain）：焦點、失焦、開卡與 view 建置都在主執行緒，
// 這段執行期間它們不會插進來，所以不會有「比對通過之後才開卡、才按下」的空隙。
// 呼叫者不得持有 guard.mu：Hide 會同步觸發 OnBlur，OnBlur 會呼叫 cancel。
func runGuard(g *guard, gen uint64, pet petWindow, cardVisible func() bool) guardAction {
	act := g.fire(gen)
	if act == guardHide && pet.IsFocused() && !cardVisible() {
		logf("pet.guard hide+showInactive")
		pet.Hide()
		pet.ShowInactive()
	}
	return act
}

type probe struct {
	pet, card *mygo.Window
	hovering  bool
	quitting  bool
	guard     guard
	text      string
	closeBtn  ui.Handle
	open      func() // 點角色時呼叫；ready 設為 openCard，測試留空
	// afterPointer 只給測試：每個指標事件送達後立刻呼叫。
	afterPointer func(ev ui.InputEvent)
}

// pointerEvent 是角色元素的 ObserveInput 回呼，只觀察不攔截，不影響點擊。
func (p *probe) pointerEvent(ev ui.InputEvent) {
	if ev.Kind == ui.InputPointerDown {
		p.guard.pointerDown()
	}
	if p.afterPointer != nil { // 測試用：在事件送達當下、建置之前插入檢查
		p.afterPointer(ev)
	}
}

func (p *probe) petView(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	if *breathe {
		c.AnimationFrame()
	}
	ui.Column(c).Fill().Padding(pad).Children(func() {
		ch := ui.Column(c).Size(body, body).Cursor(ui.CursorPointer)
		hov := ch.Hovered()
		ch.ObserveInput(p.pointerEvent)
		_, held := ch.PressedButton() // 不用 Pressed()：指標移出元素它就變 false
		p.guard.observe(held)
		ch.Draw(func(pt *ui.Painter, r ui.Rect) {
			frames.Add(1)
			col := ui.RGB(120, 160, 230)
			if hov {
				col = ui.RGB(250, 170, 90)
			}
			if *breathe { // 呼吸只調亮度，圓的位置與半徑固定，輸入區域不用跟著動
				k := uint8(40 * (1 + math.Sin(float64(time.Since(start))/float64(time.Second)*2)) / 2)
				col = ui.RGB(lift(col.R, k), lift(col.G, k), lift(col.B, k))
			}
			pt.Fill(r, col, radius)
		})
		if hov != p.hovering {
			p.hovering = hov
			logf("pet.hover=%v", hov)
		}
		if ch.Clicked() {
			logf("pet.click")
			if p.open != nil {
				p.open()
			}
		}
	})
}

func (p *probe) cardView(c *ui.Context) {
	theme.Apply(c)
	mygoui.Card(c, mygoui.CardOptions{Label: "Detail Card"}, func() {
		mygoui.CardHeader(c, func() {
			mygoui.CardTitle(c, "焦點測試")
			mygoui.CardDescription(c, "輸入文字，確認鍵盤在這張卡片")
		})
		mygoui.CardContent(c, func() {
			before := len(p.text)
			form.Input(c, &p.text, form.InputOptions{Label: "測試文字", FullWidth: true})
			if len(p.text) != before {
				logf("card.input %s", inputSummary(p.text))
			}
		})
		mygoui.CardFooter(c, func() {
			mygoui.Button(c, mygoui.ButtonOptions{Label: "關閉", Handle: &p.closeBtn, OnClick: func() {
				logf("card.closeButton")
				p.card.Hide()
			}})
		})
	})
}

func (p *probe) openCard() {
	x, y := p.pet.Position()
	p.card.SetPosition(x+winSize, y)
	p.guard.cancel()
	logf("card.open") // 先記錄再 Show，Show 內部觸發的 card.show 與 card.focus 一定排在後面
	p.card.Show()
}

// armGuard 300 毫秒後在主執行緒登記檢查（Update 之後會重建，view 的 observe 取得最新按鍵狀態），
// 再過 60 毫秒於同一個 RunOnMain 區塊內完成判斷與 Hide、ShowInactive；還要等就重排同一代。
func (p *probe) armGuard(gen uint64) {
	time.AfterFunc(300*time.Millisecond, func() {
		p.pet.Update(func() { p.guard.request(gen) })
		time.AfterFunc(60*time.Millisecond, func() {
			mygo.RunOnMain(func() {
				if runGuard(&p.guard, gen, p.pet, p.card.IsVisible) == guardWait {
					p.armGuard(gen)
				}
			})
		})
	})
}

func (p *probe) ready() {
	p.pet = mygo.NewWindow(mygo.WindowOptions{
		Title: "SideEye Pet", X: *petX, Y: *petY, Width: winSize, Height: winSize,
		Transparent: true, Frameless: true, AlwaysOnTop: true, SkipTaskbar: true, DisableShadow: true,
		DisableResize: true, Panel: *petPanel, Hidden: true, Content: ui.View(p.petView),
	})
	p.open = p.openCard
	p.pet.SetInputRegion(circleRegion(winSize/2, winSize/2, radius, step))
	// mygo v0.11.1 沒有 WindowOptions.Focusable：一般視窗與 Panel 的 canBecomeKeyWindow 都回傳 true，
	// Panel 還設 becomesKeyOnlyIfNeeded:0，所以點桌寵時它會成為 key window（Panel 不啟用 app，一般視窗會）。
	// ShowInactive 與待機不取鍵盤；取得鍵盤後若滑鼠已放開且卡片沒有接手，過 300 毫秒 Hide 再 ShowInactive，
	// 依 Panel 文件「隱藏時把鍵盤還給原本的 app」歸還，桌寵本身不需要鍵盤。
	// 滑鼠還按著時不動作（隱藏會吃掉點擊），每個 300 毫秒重查；計時器綁定取得鍵盤那一代，失去鍵盤或開卡即作廢。
	p.pet.OnFocus(func() {
		logf("pet.focus")
		if *petGuard {
			p.armGuard(p.guard.focus())
		}
	})
	p.pet.OnBlur(func() { logf("pet.blur"); p.guard.cancel() })
	p.pet.OnShow(func() { logf("pet.show focused=%v", p.pet.IsFocused()) })

	p.card = mygo.NewWindow(mygo.WindowOptions{
		Title: "SideEye Detail", Panel: true, Hidden: true, Width: 360, Height: 260,
		DisableResize: true, Content: ui.View(p.cardView),
	})
	// 與 mygo launcher 範例相同：關閉改為隱藏，失去焦點也隱藏。
	// 退出中不攔截，否則 App.Quit 與 SIGTERM 會被這個 OnClose 取消。
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { p.quitting = true; logf("app.beforeQuit") })
	mygo.App.OnQuitCanceled(func() { p.quitting = false; logf("app.quitCanceled") })
	p.card.OnClose(func(e *mygo.CloseEvent) {
		logf("card.close(Esc/Cmd-W) quitting=%v", p.quitting)
		if p.quitting {
			return
		}
		e.PreventDefault()
		p.card.Hide()
	})
	p.card.OnShow(func() { logf("card.show") })
	p.card.OnHide(func() { logf("card.hide") })
	p.card.OnFocus(func() { logf("card.focus") })
	p.card.OnBlur(func() { logf("card.blur"); p.card.Hide() })

	go func() { // 每 2 秒回報 Draw 次數
		for range time.Tick(2 * time.Second) {
			logf("frames_per_s=%.1f", float64(frames.Swap(0))/2)
		}
	}()
	p.pet.ShowInactive() // 事件都註冊完才顯示，且不取焦點
	logf("ready pid=%d breathe=%v petPanel=%v petGuard=%v", os.Getpid(), *breathe, *petPanel, *petGuard)
}

func main() {
	flag.Parse()
	p := &probe{}
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory) // 無 Dock 圖示，與正式桌寵一致
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(p.ready)
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
