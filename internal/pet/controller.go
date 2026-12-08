package pet

import (
	"math"
	"sync"
	"time"
	"unicode/utf8"
)

// Window 是桌寵與 Detail Card 視窗的最小介面。internal/gui 以 *mygo.Window 實作，
// 測試用假視窗，所以視窗狀態轉移與焦點歸還不需要真的開窗。
type Window interface {
	Show()
	ShowInactive()
	Hide()
	IsVisible() bool
	IsFocused() bool
	Position() (x, y int)
	// SetBounds 一次設定位置與大小，卡片向上延展時不會先長高再跳位置。
	SetBounds(x, y, w, h int)
	// Update 在視窗的 UI 執行緒執行 fn，之後重建 view。其他 goroutine 喚醒視窗一律走這裡。
	Update(fn func())
}

// Env 是計時與執行緒的注入點。
type Env interface {
	After(d time.Duration, fn func()) // fn 可在任何 goroutine 執行
	Main(fn func())                   // fn 在 UI 主執行緒執行
}

// CloseReason 是 Detail Card 關閉的原因，四種都走同一條焦點歸還路徑。
type CloseReason string

const (
	CloseEsc      CloseReason = "esc"
	CloseButton   CloseReason = "button"
	CloseBlur     CloseReason = "blur"
	CloseFeedback CloseReason = "feedback"
)

// Bubble 是短氣泡與點擊後開卡所需的最少資訊。完整卡片內容由 gui 持有。
type Bubble struct {
	SessionID string
	Text      string // hook_line
	Mood      Mood
	Tag       string // you_should_know 或 heads_up
	Severity  string // low、medium 或 high
}

// Accent 回傳這則提示的語意色：高嚴重度 tomato，其餘依 tag。
func (b Bubble) Accent() Token {
	switch {
	case b.Severity == "high":
		return TokTomato9
	case b.Tag == "you_should_know":
		return TokCyan9
	}
	return TokAmber9
}

// BubbleView 是這一幀的氣泡狀態。
type BubbleView struct {
	Visible bool
	Text    string
	Alpha   float32 // 進場 ease-out 200ms，退場 ease-in 150ms，只動透明度與位移
	DY      float32 // 進場時的垂直位移（DIP）；已四捨五入併入 Rect.Y，繪製不要再加一次，這裡只供畫面指紋比對
	Accent  Token
	// Rect 是這一幀氣泡實際畫出的視窗矩形（含進場位移）。繪製與輸入區域共用它。
	Rect IRect
	// Interactive 為 true 才接受點擊並計入輸入區域。退場淡出中的氣泡只是殘影：照畫，但不攔點擊，
	// 點擊直接穿透到下方視窗，Click 也不會處理它。
	Interactive bool
}

// View 是 Paint 的輸出：角色繪製幀、氣泡與下一次排程。
type View struct {
	Frame  Frame
	Bubble BubbleView
	// Next 為 0 代表沒有任何東西在動，視窗不排程更新，等下一次事件喚醒。
	Next time.Duration
}

// Hooks 是控制器對外的出口。
type Hooks struct {
	OpenCard func(b Bubble) int   // 設定卡片內容並回傳內容所需高度，在 card.Show 之前呼叫；0 表示用上限高度
	Ack      func(session string) // 使用者看過：通知審查管線回到 Lv.0
}

// ControllerConfig 是控制器依賴。Renderer、Pet、Card、Env 必填。
type ControllerConfig struct {
	Renderer  CharacterRenderer
	Character *Character // 取停留時間；nil 用預設
	Pet, Card Window
	Env       Env
	Hooks     Hooks
	Work      IRect // 主螢幕工作區，卡片位置用
}

const (
	bubbleIn   = 200 * time.Millisecond
	bubbleOut  = 150 * time.Millisecond
	bubbleRise = 8 // 進場位移（DIP）
	// SleepAfter 是沒有任何事件多久後進入 sleep：完全靜止、不排程更新。
	SleepAfter = 30 * time.Minute
)

// Controller 是桌寵視窗的無頭控制器：mood 鏡像、氣泡生命週期、幀節流、輸入區域與焦點歸還。
// 它不呼叫 mygo；gui 把視窗事件轉進來，再把 View 畫出去。
//
// mood 的來源是審查管線（每個 session 一台 Machine）：Observe 把管線回報的 mood 鏡像到
// 本地狀態機，讓 side_eye 與 curious 的自動降級在沒有新事件時也能事件驅動地發生。
// 使用者看過或回饋時，除了本地 Ack，也透過 Hooks.Ack 通知管線，兩邊不會各說各話。
type Controller struct {
	cfg   ControllerConfig
	guard FocusGuard

	mu           sync.Mutex
	m            *Machine
	session      string
	bubble       *Bubble
	shownAt      time.Time
	hiding       bool
	hideAt       time.Time
	talkUntil    time.Time
	lastFrame    time.Time
	lastActive   time.Time
	reduceMotion bool
	cardOpen     bool
	liveRect     IRect // 最近一次 Paint 時可互動氣泡的矩形（與繪製共用 BubbleView.Rect）；W 為 0 代表沒有
	regionSent   bool
	regionRect   IRect         // 上次回傳的輸入區域含的氣泡矩形；W 為 0 代表不含
	still        frameKey      // 上一幀量化後的畫面
	stillFor     time.Duration // 畫面連續不變時目前的排程間隔；0 表示不在退避
}

// NewController 建立控制器。
func NewController(cfg ControllerConfig) *Controller {
	var m *Machine
	if cfg.Character != nil {
		m = cfg.Character.NewMachine()
	} else {
		m = DefaultMachine()
	}
	return &Controller{cfg: cfg, m: m}
}

// SetReduceMotion 套用系統的減少動態設定。
func (c *Controller) SetReduceMotion(on bool) {
	c.mu.Lock()
	c.reduceMotion = on
	c.mu.Unlock()
}

// Observe 鏡像審查管線回報的 mood。只有不同才同步，所以重複回報不會重設停留計時。
func (c *Controller) Observe(session string, mood Mood, now time.Time) {
	c.mu.Lock()
	// 低級不能打斷高級：別的 session 的 mood 比目前低就忽略（calm 也是最低的一級）；
	// 同級或更高則把桌寵切到最新有動靜的 session。
	cur := c.m.Tick(now)
	if session != c.session && mood.Level() < cur.Level() {
		c.mu.Unlock()
		return
	}
	c.session = session
	c.lastActive = now
	if cur != mood {
		c.m.Ack(now)
		c.m.Set(mood, now)
	}
	c.mu.Unlock()
	c.wake()
}

// Show 顯示一則 Lv.2 以上的短氣泡並切到對應 mood。
func (c *Controller) Show(b Bubble, now time.Time) {
	c.mu.Lock()
	if b.SessionID != c.session && b.Mood.Level() < c.m.Tick(now).Level() {
		c.mu.Unlock() // 別的 session 的低級提示不蓋掉進行中的高級提示
		return
	}
	c.session = b.SessionID
	c.lastActive = now
	c.m.Ack(now)
	c.m.Set(b.Mood, now)
	cp := b
	c.bubble, c.shownAt, c.hiding = &cp, now, false
	talk := time.Duration(utf8.RuneCountInString(b.Text)) * 80 * time.Millisecond
	c.talkUntil = now.Add(min(max(talk, 800*time.Millisecond), 2400*time.Millisecond))
	c.mu.Unlock()
	c.wake()
}

func (c *Controller) wake() {
	c.cfg.Pet.Update(func() {})
}

// Paint 回傳這一幀要畫的內容。pointer 是游標在桌寵視窗內的座標（DIP），hasPointer 為 false 表示取不到。
func (c *Controller) Paint(now time.Time, px, py float32, hasPointer bool) View {
	c.mu.Lock()
	defer c.mu.Unlock()
	mood := c.m.Tick(now)
	if c.lastActive.IsZero() {
		c.lastActive = now // 啟動後從第一幀開始算閒置
	}

	want := c.bubble != nil && mood.Level() >= Curious.Level()
	if !want && c.bubble != nil && !c.hiding {
		c.hiding, c.hideAt = true, now
	}
	bv := BubbleView{}
	animating := false
	if c.bubble != nil {
		switch {
		case c.hiding:
			t := float32(now.Sub(c.hideAt)) / float32(bubbleOut)
			if t >= 1 {
				c.bubble, c.hiding = nil, false
			} else {
				bv = BubbleView{Visible: true, Alpha: 1 - t*t, Text: c.bubble.Text, Accent: c.bubble.Accent(), Rect: BubbleRect(c.bubble.Text)}
				animating = true
			}
		default:
			t := float32(now.Sub(c.shownAt)) / float32(bubbleIn)
			a, dy := float32(1), float32(0)
			if t < 1 {
				e := 1 - (1-t)*(1-t) // ease-out
				a, dy = e, bubbleRise*(1-e)
				animating = true
			}
			if c.reduceMotion {
				dy = 0
			}
			r := BubbleRect(c.bubble.Text)
			r.Y += int(math.Round(float64(dy))) // 位移併入矩形：畫出來的位置就是輸入區域的位置
			bv = BubbleView{Visible: true, Interactive: true, Alpha: a, DY: dy, Text: c.bubble.Text, Accent: c.bubble.Accent(), Rect: r}
		}
	}

	var delta time.Duration
	if !c.lastFrame.IsZero() {
		delta = now.Sub(c.lastFrame)
	}
	c.lastFrame = now
	in := RenderInput{
		Mood:         mood,
		Talking:      bv.Visible && !c.hiding && now.Before(c.talkUntil),
		Delta:        delta,
		ReduceMotion: c.reduceMotion,
		Sleeping:     now.Sub(c.lastActive) >= SleepAfter && mood == Calm,
	}
	if c.bubble != nil {
		in.Accent = c.bubble.Accent()
	}
	if hasPointer {
		in.Pointer, in.HasPointer = WindowToCanvas(px, py), true
	}
	fr := c.cfg.Renderer.Render(in)

	next := fr.Next
	if animating && (next == 0 || next > ActiveInterval) {
		next = ActiveInterval
	}
	next = c.backoff(fr, bv, animating, next)
	if at, ok := c.m.NextChange(); ok { // side_eye、curious 的自動降級要有人喚醒
		if wake := at.Sub(now); wake > 0 && (next == 0 || wake < next) {
			next = wake
		}
	}
	c.liveRect = IRect{}
	if bv.Interactive {
		c.liveRect = bv.Rect
	}
	return View{Frame: fr, Bubble: bv, Next: next}
}

// Region 回傳目前的輸入區域（角色加可見的氣泡，氣泡矩形隨文字寬度變動）；changed 為 false 代表與上次回傳相同，
// 呼叫端不必再呼叫 SetInputRegion。
func (c *Controller) Region() (rects []IRect, changed bool) {
	c.mu.Lock()
	bubble := c.liveRect
	changed = !c.regionSent || bubble != c.regionRect
	c.regionSent, c.regionRect = true, bubble
	c.mu.Unlock()
	rects = CharacterRegion()
	if bubble.W > 0 {
		rects = append(rects, bubble)
	}
	return rects, changed
}

// backoff 在畫面連續不變時拉長排程間隔：每次加倍，上限是 MaxDelta 與 renderer 回報的 Defer
// （下一次眨眼起點，不能睡過頭）。任何變化（游標、眨眼、mood、氣泡動畫）都立即回到 renderer 的原間隔，
// 所以待機呼吸以外的反應不會變慢，只有「畫面其實沒動」的喚醒被省掉。呼叫端已持有 c.mu。
func (c *Controller) backoff(fr Frame, bv BubbleView, animating bool, next time.Duration) time.Duration {
	key := keyOf(fr, bv)
	same := !animating && next >= IdleInterval && key.equal(c.still) // 只退避待機級；眨眼、淡入、彈跳與說話本來就在動
	c.still = key
	if !same {
		c.stillFor = 0
		return next
	}
	if c.stillFor < next {
		c.stillFor = next
	}
	c.stillFor = min(c.stillFor*2, MaxDelta)
	if fr.Defer > 0 {
		c.stillFor = min(c.stillFor, fr.Defer)
	}
	return max(c.stillFor, next)
}
