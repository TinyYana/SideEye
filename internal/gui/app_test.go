package gui

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/ledger"
	"github.com/TinyYana/SideEye/internal/observer"
	"github.com/TinyYana/SideEye/internal/pet"
)

// fakeApp 把 App 的視窗縫換成計數器，不碰 mygo 原生執行緒。runMain 立即執行。
type fakeApp struct {
	*App
	closed, refreshed atomic.Int32
}

func newFakeApp(fb func(context.Context, ledger.Card, ledger.Action) error) *fakeApp {
	f := &fakeApp{App: New(Options{Feedback: fb, Log: io.Discard})}
	f.runMain = func(fn func()) { fn() }
	f.refresh = func() { f.refreshed.Add(1) }
	f.closeCard = func() { f.closed.Add(1) }
	return f
}

func (f *fakeApp) open(session string) {
	f.mu.Lock()
	f.cards[session] = ledger.Card{SessionID: session, Signal: observer.Stage2{TopicKey: "t-" + session}}
	f.mu.Unlock()
	f.openCard(pet.Bubble{SessionID: session})
}

// 舊回饋完成時，使用者可能已換開另一張卡片：舊結果不能關掉新卡片，也不能把錯誤寫上去。
func TestStaleFeedbackDoesNotCloseNewCard(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	f := newFakeApp(func(ctx context.Context, c ledger.Card, a ledger.Action) error {
		started <- struct{}{}
		<-release
		return nil
	})
	f.open("s1")
	f.feedback(ledger.Archive)
	<-started
	f.open("s2") // 回饋進行中換開新卡片
	close(release)
	f.wg.Wait() // 只等回饋 goroutine 跑完；shutdown 會取消 ctx 讓它提早離開，測不到世代比對
	if n := f.closed.Load(); n != 0 {
		t.Fatalf("舊回饋關掉了新卡片 %d 次", n)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errMsg != "" || f.busy {
		t.Errorf("新卡片狀態被舊回饋改寫：busy=%v err=%q", f.busy, f.errMsg)
	}
}

func TestStaleFeedbackErrorDoesNotLeakToNewCard(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	f := newFakeApp(func(context.Context, ledger.Card, ledger.Action) error {
		started <- struct{}{}
		<-release
		return errors.New("boom")
	})
	f.open("s1")
	f.feedback(ledger.Dismiss)
	<-started
	f.open("s2")
	close(release)
	f.wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errMsg != "" {
		t.Errorf("舊卡片的錯誤顯示在新卡片：%q", f.errMsg)
	}
}

func TestFeedbackSuccessClosesCurrentCardAndFailureKeepsItOpen(t *testing.T) {
	var fail atomic.Bool
	f := newFakeApp(func(context.Context, ledger.Card, ledger.Action) error {
		if fail.Load() {
			return errors.New("boom")
		}
		return nil
	})
	f.open("s1")
	fail.Store(true)
	f.feedback(ledger.Archive)
	f.wg.Wait()
	f.mu.Lock()
	msg, busy := f.errMsg, f.busy
	f.mu.Unlock()
	if f.closed.Load() != 0 || msg == "" || busy || f.refreshed.Load() < 2 {
		t.Fatalf("失敗要保持開啟並顯示錯誤：closed=%d msg=%q busy=%v", f.closed.Load(), msg, busy)
	}
	fail.Store(false)
	f.feedback(ledger.Archive)
	f.wg.Wait()
	if f.closed.Load() != 1 {
		t.Errorf("成功要關卡片：%d", f.closed.Load())
	}
}

// 退出時先取消再等待：回饋 goroutine 看得到取消，shutdown 不會卡住，也不會再回主執行緒。
func TestShutdownCancelsAndWaitsForFeedback(t *testing.T) {
	started := make(chan struct{}, 1)
	var sawCancel atomic.Bool
	f := newFakeApp(func(ctx context.Context, _ ledger.Card, _ ledger.Action) error {
		started <- struct{}{}
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond) // 模擬收尾
		sawCancel.Store(true)
		return ctx.Err()
	})
	var mainCalls atomic.Int32
	f.runMain = func(fn func()) { mainCalls.Add(1); fn() }
	f.open("s1")
	f.feedback(ledger.Archive)
	<-started
	done := make(chan struct{})
	go func() { f.shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown 卡住")
	}
	if !sawCancel.Load() {
		t.Error("shutdown 回來時回饋 goroutine 還沒收尾")
	}
	if mainCalls.Load() != 0 {
		t.Error("退出後不該再排程主執行緒")
	}
	f.feedback(ledger.Archive) // 退出後的回饋直接忽略，不啟動 goroutine
	f.wg.Wait()
}

// 就緒前排隊的事件要依序先跑完，排空期間新進的事件接在尾端，不能插隊。
func TestDrainRunsQueuedEventsInOrderIncludingLateArrivals(t *testing.T) {
	a := New(Options{})
	var mu sync.Mutex
	var got []int
	rec := func(n int) func() { return func() { mu.Lock(); got = append(got, n); mu.Unlock() } }
	a.do(rec(1))
	a.do(func() {
		rec(2)()
		a.do(rec(4)) // 排空期間才到，必須排在 3 之後
	})
	a.do(rec(3))
	a.drain()
	a.do(rec(5)) // 就緒後直接執行
	mu.Lock()
	defer mu.Unlock()
	want := []int{1, 2, 3, 4, 5}
	if len(got) != len(want) {
		t.Fatalf("順序 %v，要 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("順序 %v，要 %v", got, want)
		}
	}
	if !a.ready || len(a.queued) != 0 {
		t.Errorf("排空後 ready=%v queued=%d", a.ready, len(a.queued))
	}
}

// 就緒瞬間與並發進來的事件：全部執行且各執行一次（-race 下跑）。
func TestDrainConcurrentWithDo(t *testing.T) {
	a := New(Options{})
	var n atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.do(func() { n.Add(1) }) }()
	}
	a.drain()
	wg.Wait()
	a.drain()
	if n.Load() != 200 {
		t.Errorf("事件執行 %d 次，要 200", n.Load())
	}
}

// macOS 貼完整螢幕邊界（不扣 Dock），其餘平台貼工作區，避免蓋住工作列。
func TestDockArea(t *testing.T) {
	bounds, work := pet.IRect{X: 0, Y: 0, W: 1440, H: 900}, pet.IRect{X: 0, Y: 25, W: 1440, H: 815}
	if got := dockArea("darwin", bounds, work); got != bounds {
		t.Errorf("darwin 應貼 Bounds：%+v", got)
	}
	for _, goos := range []string{"windows", "linux"} {
		if got := dockArea(goos, bounds, work); got != work {
			t.Errorf("%s 應貼工作區：%+v", goos, got)
		}
	}
	_, y := pet.DefaultPosition(dockArea("darwin", bounds, work), work)
	if y+pet.WindowH != bounds.Y+bounds.H {
		t.Errorf("darwin 視窗底緣 %d 應等於螢幕底緣 %d", y+pet.WindowH, bounds.Y+bounds.H)
	}
}

func TestAppDismissFindingMatchesOnlyExactFindingID(t *testing.T) {
	f := newFakeApp(nil)
	f.drain()

	openWithID := func(session, findingID string) {
		card := ledger.Card{FindingID: findingID, SessionID: session, Signal: observer.Stage2{TopicKey: "t-" + session}}
		f.mu.Lock()
		f.cards[session] = card
		f.mu.Unlock()
		f.openCard(BubbleFor(card))
	}

	openWithID("s1", "boot-1")
	f.DismissFinding("boot-1")
	if got := f.closed.Load(); got != 1 {
		t.Fatalf("DismissFinding should close open matching card, got closed=%d", got)
	}
	f.mu.Lock()
	hasCur := f.hasCur
	_, stillCached := f.cards["s1"]
	f.mu.Unlock()
	if hasCur || stillCached {
		t.Fatalf("DismissFinding left stale state: hasCur=%v stillCached=%v", hasCur, stillCached)
	}

	// 同 session 換成新卡 boot-2 後，遲到的 boot-1 DismissFinding 不得清掉 boot-2。
	openWithID("s1", "boot-2")
	f.DismissFinding("boot-1")
	if got := f.closed.Load(); got != 1 {
		t.Fatalf("stale DismissFinding closed newer card: closed=%d, want 1", got)
	}
	f.mu.Lock()
	hasCur = f.hasCur
	curID := f.cur.FindingID
	cached, ok := f.cards["s1"]
	f.mu.Unlock()
	if !hasCur || curID != "boot-2" || !ok || cached.FindingID != "boot-2" {
		t.Fatalf("stale DismissFinding corrupted newer card: hasCur=%v curID=%q cached=%+v", hasCur, curID, cached)
	}
}
