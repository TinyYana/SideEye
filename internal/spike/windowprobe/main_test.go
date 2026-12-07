package main

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func covered(rects []mygo.Rectangle, x, y int) bool {
	for _, q := range rects {
		if x >= q.X && x < q.X+q.Width && y >= q.Y && y < q.Y+q.Height {
			return true
		}
	}
	return false
}

// 視窗內每個整數點：圓外一律不被涵蓋（含 (35,35) 這類角落），
// 離圓周 step+1 以內的圓內點一律被涵蓋，圓周附近的鋸齒只允許出現在最外 step+1 圈。
// 繪製與輸入區域共用 radius 與 body，靜態與呼吸態都不改半徑，所以這組邊界就是兩個狀態共用的邊界。
func TestCircleRegionBoundary(t *testing.T) {
	if body != 2*radius {
		t.Fatalf("body %d 與 radius %d 不一致", body, radius)
	}
	const c = winSize / 2
	rects := circleRegion(c, c, radius, step)
	for y := 0; y < winSize; y++ {
		for x := 0; x < winSize; x++ {
			d2 := (x-c)*(x-c) + (y-c)*(y-c)
			switch {
			case d2 > radius*radius && covered(rects, x, y):
				t.Fatalf("圓外點 (%d,%d) 被涵蓋", x, y)
			case d2 <= (radius-step-1)*(radius-step-1) && !covered(rects, x, y):
				t.Fatalf("圓內點 (%d,%d) 沒被涵蓋", x, y)
			}
		}
	}
	for _, pt := range [][2]int{{35, 35}, {125, 35}, {35, 125}, {125, 125}, {pad, pad}} {
		if covered(rects, pt[0], pt[1]) {
			t.Errorf("圓外透明角落 %v 被涵蓋", pt)
		}
	}
	for _, pt := range [][2]int{{c, c}, {c + radius - step - 1, c}, {c - radius + step + 1, c}, {c, c - radius + step + 1}} {
		if !covered(rects, pt[0], pt[1]) {
			t.Errorf("圓內點 %v 沒被涵蓋", pt)
		}
	}
}

func TestLiftClamps(t *testing.T) {
	if lift(250, 40) != 255 || lift(10, 40) != 50 {
		t.Error("lift 溢位或加總錯誤")
	}
}

// 登記後建置一次並回報按鍵狀態，等同 armGuard 的第一階段加一次 view 建置。
func sample(g *guard, gen uint64, held bool) {
	g.request(gen)
	g.observe(held)
}

// 計時器只對自己那一代有效：失去鍵盤再取得後，舊計時器不得關掉新一次焦點。
func TestGuardStaleTimer(t *testing.T) {
	var g guard
	old := g.focus()
	g.cancel() // OnBlur
	cur := g.focus()
	sample(&g, cur, false)
	if g.fire(old) != guardSkip {
		t.Error("舊一代計時器不該動作")
	}
	if g.fire(cur) != guardHide {
		t.Error("新一代計時器應該觸發")
	}
	if g.fire(cur) != guardSkip {
		t.Error("同一代不得觸發第二次")
	}
}

// 按著時（含拖出元素之外，PressedButton 仍為真）等待，放開後的下一次取樣才觸發。
func TestGuardWaitsForRelease(t *testing.T) {
	var g guard
	gen := g.focus()
	for i := 0; i < 3; i++ {
		sample(&g, gen, true)
		if g.fire(gen) != guardWait {
			t.Fatalf("按著時第 %d 次檢查應等待", i)
		}
	}
	sample(&g, gen, false)
	if g.fire(gen) != guardHide {
		t.Error("放開後應觸發")
	}
}

// 登記之後沒有新的建置，pressed 可能是舊值，不得觸發。
func TestGuardNeedsFreshBuild(t *testing.T) {
	var g guard
	gen := g.focus()
	g.observe(false) // 取得鍵盤之前就存在的舊樣本
	g.request(gen)
	if g.fire(gen) != guardWait {
		t.Fatal("登記後沒有新建置，應等待")
	}
	g.observe(true) // 登記之後有人按下
	if g.fire(gen) != guardWait {
		t.Fatal("新建置顯示按著，應等待")
	}
	g.request(gen)
	g.observe(false)
	if g.fire(gen) != guardHide {
		t.Error("新建置顯示已放開，應觸發")
	}
}

// 開卡（或失去鍵盤）作廢進行中的計時器，包含正在等滑鼠放開的那一種。
func TestGuardCancel(t *testing.T) {
	var g guard
	gen := g.focus()
	sample(&g, gen, false)
	g.cancel() // 開卡
	if g.fire(gen) != guardSkip {
		t.Error("開卡後計時器應作廢")
	}
	gen = g.focus()
	sample(&g, gen, true)
	if g.fire(gen) != guardWait {
		t.Fatal("按著時應等待")
	}
	g.cancel()
	sample(&g, gen, false)
	if g.fire(gen) != guardSkip {
		t.Error("等待中途開卡，放開後不得觸發")
	}
}

type fakePet struct {
	g       *guard
	focused bool
	calls   []string
}

func (f *fakePet) IsFocused() bool { return f.focused }
func (f *fakePet) Hide() {
	f.calls = append(f.calls, "hide")
	f.focused = false
	f.g.cancel() // 真實的 Hide 會同步觸發 OnBlur，OnBlur 呼叫 cancel；runGuard 不得持有鎖，否則這裡死鎖
}
func (f *fakePet) ShowInactive() { f.calls = append(f.calls, "showInactive") }

func TestRunGuard(t *testing.T) {
	var g guard
	pet := &fakePet{g: &g, focused: true}
	gen := g.focus()
	sample(&g, gen, false)
	if runGuard(&g, gen, pet, func() bool { return false }) != guardHide {
		t.Fatal("應觸發")
	}
	if got := strings.Join(pet.calls, ","); got != "hide,showInactive" {
		t.Errorf("呼叫順序 %q", got)
	}
	// 判斷通過但桌寵已不在取得鍵盤的狀態，或卡片已開：不動作。
	for name, tc := range map[string]struct {
		focused, card bool
	}{"已失焦": {false, false}, "卡片開著": {true, true}} {
		pet := &fakePet{g: &g, focused: tc.focused}
		gen := g.focus()
		sample(&g, gen, false)
		runGuard(&g, gen, pet, func() bool { return tc.card })
		if len(pet.calls) != 0 {
			t.Errorf("%s不該 Hide: %v", name, pet.calls)
		}
	}
}

// 以單一執行緒的執行器模擬 mygo 主執行緒：事件與 RunGuard 區塊都經過它，
// 另有數個 goroutine 以計時器的身分排入。用 -race 跑，並檢查每一代最多隱藏一次、
// 作廢之後（cancel 已執行）同一代不會再隱藏。
func TestGuardSerializedStress(t *testing.T) {
	var g guard
	main := make(chan func())
	done := make(chan struct{})
	hides := map[uint64]int{}
	cancelled := map[uint64]bool{}
	var cur uint64
	go func() {
		for f := range main {
			f()
		}
		close(done)
	}()
	run := func(f func()) { // 等同 mygo.RunOnMain
		ack := make(chan struct{})
		main <- func() { f(); close(ack) }
		<-ack
	}
	var wg sync.WaitGroup
	for n := 0; n < 200; n++ {
		run(func() { cur = g.focus() })
		gen := cur
		wg.Add(1)
		go func() { // 計時器 goroutine
			defer wg.Done()
			run(func() { g.request(gen) })
			run(func() {
				if g.fire(gen) == guardHide {
					if cancelled[gen] {
						t.Errorf("gen %d 作廢後仍隱藏", gen)
					}
					hides[gen]++
				}
			})
		}()
		if n%3 == 0 {
			run(func() { g.cancel(); cancelled[gen] = true }) // 開卡或失焦
		}
		run(func() { g.observe(n%5 == 0) }) // view 建置
	}
	wg.Wait()
	close(main)
	<-done
	for gen, c := range hides {
		if c > 1 {
			t.Errorf("gen %d 隱藏 %d 次", gen, c)
		}
	}
}

// 日誌只有字數與預定標記，輸入原文不得出現。
func TestInputSummaryHidesText(t *testing.T) {
	var buf bytes.Buffer
	logw = &buf
	defer func() { logw = os.Stderr }()
	const secret = "hunter2-token-abc c1"
	logf("card.input %s", inputSummary(secret))
	out := buf.String()
	if strings.Contains(out, "hunter2") || strings.Contains(out, "token") || strings.Contains(out, secret) {
		t.Fatalf("日誌含輸入原文: %q", out)
	}
	if !strings.Contains(out, "len=20") || !strings.Contains(out, "markers=[c1]") {
		t.Errorf("摘要缺字數或標記: %q", out)
	}
	if got := inputSummary(""); got != "len=0 markers=[]" {
		t.Errorf("空輸入摘要 %q", got)
	}
}

// 按下事件送達後、下一次建置之前，守衛就看得到按著：這一段沒有 observe 呼叫。
func TestGuardPointerDownBeforeBuild(t *testing.T) {
	var g guard
	gen := g.focus()
	sample(&g, gen, false) // 最近一次建置看到的是未按下
	g.pointerDown()        // 按下事件已到，建置還沒到
	if g.fire(gen) != guardWait {
		t.Fatal("按下事件已送達，不得隱藏")
	}
	g.request(gen)
	g.observe(false) // 放開後的建置才清除按著
	if g.fire(gen) != guardHide {
		t.Error("放開並重建之後應觸發")
	}
}

// 事件回呼直接驅動：不經任何建置就改變按著狀態。
func TestPointerEventNoBuild(t *testing.T) {
	p := &probe{}
	gen := p.guard.focus()
	sample(&p.guard, gen, false)
	p.pointerEvent(ui.InputEvent{Kind: ui.InputPointerDown})
	if p.guard.fire(gen) != guardWait {
		t.Error("PointerDown 沒有立即設為按著")
	}
	p.pointerEvent(ui.InputEvent{Kind: ui.InputPointerMove}) // 其他事件不影響
	if p.guard.fire(gen) != guardWait {
		t.Error("PointerMove 不該清掉按著")
	}
	p.pointerEvent(ui.InputEvent{Kind: ui.InputPointerUp, Canceled: true})
	if p.guard.fire(gen) != guardWait {
		t.Error("PointerUp 事件不該清掉按著，要等建置")
	}
	sample(&p.guard, gen, false)
	if p.guard.fire(gen) != guardHide {
		t.Error("放開後應觸發")
	}
}

// 以 mygo 的無頭 Tester（不開視窗）走真實的 petView：按下、拖出元素範圍、元素外放開，
// 以及系統取消按下，守衛都要看到正確的按著狀態，證明 ObserveInput 與 PressedButton 都接在 view 上。
func TestPetViewPointerWiring(t *testing.T) {
	logw = &bytes.Buffer{}
	defer func() { logw = os.Stderr }()
	held := func(p *probe) bool { p.guard.mu.Lock(); defer p.guard.mu.Unlock(); return p.guard.pressed }

	p := &probe{} // pet、card 為 nil；p.open 為 nil，按下後放開在圓外不構成點擊
	tst := ui.NewTester(p.petView, winSize, winSize)
	tst.Frame()
	if held(p) {
		t.Fatal("一開始不該是按著")
	}
	tst.Press(winSize/2, winSize/2) // 圓心
	if !held(p) {
		t.Error("按下圓心後守衛沒有看到按著")
	}
	tst.Move(winSize-2, winSize-2) // 拖出角色元素範圍（仍按著）
	tst.Frame()
	if !held(p) {
		t.Error("拖出元素範圍仍按著，守衛卻看到已放開（Pressed() 的舊行為）")
	}
	tst.Release(winSize-2, winSize-2) // 元素外放開，沒有 pointerUp 事件，靠建置清除
	tst.Frame()
	if held(p) {
		t.Error("元素外放開後建置沒有清掉按著")
	}

	tst.Press(winSize/2, winSize/2)
	tst.CancelPress()
	tst.Frame()
	if held(p) {
		t.Error("系統取消按下後守衛仍是按著")
	}
}

// 以 Tester 走真實 petView，在指標事件送達當下（建置之前）檢查守衛。
// 前置：取得鍵盤、登記檢查並建置過一次，此時 fire 的其他條件都成立，只差「按著」。
func armedProbe(t *testing.T) (*probe, *ui.Tester, uint64) {
	t.Helper()
	logw = &bytes.Buffer{}
	t.Cleanup(func() { logw = os.Stderr })
	p := &probe{}
	tst := ui.NewTester(p.petView, winSize, winSize)
	tst.Frame()
	gen := p.guard.focus()
	p.guard.request(gen)
	tst.Frame() // 登記之後已建置，按著為 false
	return p, tst, gen
}

// 依賴 ObserveInput：按下事件送達、view 還沒重建，守衛就不能隱藏桌寵。
// 拿掉 petView 裡的 ch.ObserveInput(p.pointerEvent)，afterPointer 不會被呼叫，這個測試會失敗。
func TestObserveInputProtectsBeforeBuild(t *testing.T) {
	p, tst, gen := armedProbe(t)
	var downs int
	var atDown guardAction = -1
	p.afterPointer = func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown {
			downs++
			atDown = p.guard.fire(gen) // 事件剛到，建置還沒跑
		}
	}
	tst.Press(winSize/2, winSize/2)
	if downs == 0 {
		t.Fatal("PointerDown 沒有送到 ObserveInput 回呼，ObserveInput 沒有接在 view 上")
	}
	if atDown != guardWait {
		t.Errorf("按下事件送達、建置之前 fire 回傳 %v，應為 guardWait", atDown)
	}
}

// 放開事件送達到處理 Clicked() 的建置之前，守衛不得隱藏；點擊開卡後該代作廢。
func TestGuardHoldsUntilClickedHandled(t *testing.T) {
	p, tst, gen := armedProbe(t)
	var opens int
	p.open = func() { opens++; p.guard.cancel() } // 等同 openCard 開頭的 guard.cancel
	var atUp guardAction = -1
	p.afterPointer = func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerUp {
			atUp = p.guard.fire(gen) // 放開事件剛到，處理 Clicked() 的建置還沒跑
		}
	}
	tst.Press(winSize/2, winSize/2)
	tst.Release(winSize/2, winSize/2)
	if atUp == -1 {
		t.Fatal("沒有看到 PointerUp")
	}
	if atUp == guardHide {
		t.Fatal("放開事件到處理 Clicked() 之間守衛回傳 guardHide，會在開卡前隱藏桌寵")
	}
	if opens != 1 {
		t.Fatalf("點擊開卡 %d 次，應為 1", opens)
	}
	if got := p.guard.fire(gen); got != guardSkip {
		t.Errorf("開卡後該代應作廢，fire 回傳 %v", got)
	}
}

// 沒有點擊的放開（在圓外放開）：建置清除按著之後，守衛才可以隱藏。
func TestGuardHidesAfterNonClickRelease(t *testing.T) {
	p, tst, gen := armedProbe(t)
	tst.Press(winSize/2, winSize/2)
	tst.Move(winSize-2, winSize-2)
	tst.Release(winSize-2, winSize-2)
	got := guardWait
	for i := 0; i < 5 && got == guardWait; i++ { // 對應 armGuard 的重排：登記、建置、再判斷
		p.guard.request(gen)
		tst.Frame()
		got = p.guard.fire(gen)
	}
	if got != guardHide {
		t.Errorf("放開並重建後守衛應觸發，實際 %v", got)
	}
}
