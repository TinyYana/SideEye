package pet

import (
	"image"
	"math"
	"math/rand/v2"
	"time"
)

// CharacterRenderer 是桌寵表現層的唯一介面：狀態輸入進來，一幀純資料的繪製指令出去。
// 它不認識視窗、mygo 或檔案系統；時間由 RenderInput.Delta 傳入，所以測試不需 sleep，
// 也不依賴牆上時鐘。實作者各自維護動畫狀態，同一個實例只由一個視窗的繪製執行緒呼叫。
//
// 目前的實作：SpriteRenderer（6 張 512×512 差分 PNG，預設與外部失敗保底皆載入內嵌原創角色包）與 OrbRenderer（極端無圖邊界下的極簡幾何狀態圓標）。
// 若日後擴充原生分件 renderer，須沿用這個介面。Web 分件格式見 docs/SPEC.md 2.4。
type CharacterRenderer interface {
	// Name 回傳實作名稱，例如 "sprite" 或 "orb"。
	Name() string
	// Render 推進動畫 in.Delta，回傳這一幀的繪製指令。
	Render(in RenderInput) Frame
}

// Point 是 512×512 畫布座標。
type Point struct{ X, Y float32 }

// Rect 是 512×512 畫布座標中的矩形。
type Rect struct{ X, Y, W, H float32 }

// RenderInput 是一次繪製的狀態輸入。
type RenderInput struct {
	Mood    Mood
	Talking bool // 氣泡顯示中，嘴型照節奏開合
	// Pointer 是游標在畫布座標的位置。HasPointer 為 false 表示取不到游標，瞳孔緩回中央。
	Pointer    Point
	HasPointer bool
	// Delta 是距離上一次 Render 的時間。超過 MaxDelta 的部分會被截掉，視窗被遮蔽很久後不會一次跳過整段動畫。
	Delta time.Duration
	// ReduceMotion 對應系統的減少動態設定：停止呼吸與彈跳，mood 直接切換，眨眼保留但不位移。
	ReduceMotion bool
	// Sleeping 為 true 時完全靜止，Frame.Next 為 0。
	Sleeping bool
	// Accent 是 alert 警示狀態的語意色；空值用 amber。
	Accent Token
}

// OpKind 是繪製指令的種類。
type OpKind uint8

const (
	OpRect     OpKind = iota // 圓角矩形，W==H 且 Radius==W/2 即為圓
	OpLine                   // 線段 (X,Y)→(X2,Y2)
	OpPolyline               // 折線 Pts，圓角端點
	OpSprite                 // 整張差分圖，鋪滿畫布
)

// Op 是一條繪製指令。Alpha 為 0 至 1。
type Op struct {
	Kind    OpKind
	R       Rect
	Radius  float32
	Fill    Token   // OpRect 填色；空字串表示不填
	Stroke  Token   // OpRect 外框；空字串表示無框
	StrokeW float32 // OpRect 外框寬、OpLine 線寬
	X2, Y2  float32 // OpLine 終點，起點是 (R.X, R.Y)
	Pts     []Point // OpPolyline 的頂點，至少 2 個
	Image   image.Image
	Name    string // OpSprite 的 frames 鍵；極簡狀態圓標的元件標籤（orb、status_ring、status_dot）
	Alpha   float32
}

// Frame 是一幀繪製結果。Next 為 0 代表沒有動畫在進行：視窗不排程更新，直到下一次輸入改變。
type Frame struct {
	Ops  []Op
	Next time.Duration
	// Defer 是 Next 最多可以被拉長到多久而不錯過已排定的事件（例如眨眼起點）；0 表示沒有這類事件。
	// 畫面連續不變時，Controller 會在這個上限內拉長排程間隔，省下無意義的重繪。
	Defer time.Duration
	// Retain 是 renderer 仍常駐的差分名稱（OpSprite 的 Name）；gui 只保留這些與本幀用到的位圖，其餘立刻釋放。
	Retain []string
}

const (
	// MaxDelta 限制單次推進的時間。
	MaxDelta = 250 * time.Millisecond
	// ActiveInterval 是動畫進行中（彈跳、淡入、嘴型、眨眼）的幀間隔，約 60 FPS。
	ActiveInterval = 16 * time.Millisecond
	// BlinkInterval 是只有眨眼在進行時的幀間隔，約 30 FPS。
	BlinkInterval = 33 * time.Millisecond
	// IdleInterval 是待機呼吸的幀間隔，約 18 FPS，落在 15 至 20 FPS 的預算內。
	IdleInterval = 56 * time.Millisecond

	breathPeriod  = 3600 * time.Millisecond
	breathAmp     = 0.015
	breathSteps   = 3
	blinkClose    = 90 * time.Millisecond
	blinkOpen     = 120 * time.Millisecond
	blinkMin      = 3 * time.Second
	blinkMax      = 7 * time.Second
	moodFade      = 120 * time.Millisecond
	bounceLen     = 350 * time.Millisecond
	bounceAmp     = 16 // 畫布單位
	talkPeriod    = 320 * time.Millisecond
	lookTau       = 120 * time.Millisecond // 瞳孔追隨的時間常數
	moodBounceMin = 2                      // curious 以上才彈跳（Lv.2）
)

// anim 是各 renderer 共用的動畫核心：呼吸、眨眼、mood 淡入、彈跳、嘴型與游標追隨。
type anim struct {
	rng *rand.Rand

	elapsed time.Duration
	mood    Mood
	prev    Mood
	fade    time.Duration // 已淡入的時間；>= moodFade 為完成
	started bool

	nextBlink time.Duration // 下一次眨眼開始的 elapsed
	blinkAt   time.Duration // 目前眨眼的起點，負值表示沒有進行中
	bounceAt  time.Duration // 彈跳起點，負值表示沒有進行中
	talkAt    time.Duration // 開始說話的 elapsed，負值表示沒在說話

	look Point // 已平滑的瞳孔偏移，範圍 -1 至 1
}

func newAnim(seed uint64) *anim {
	a := &anim{rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), blinkAt: -1, bounceAt: -1, talkAt: -1}
	a.nextBlink = a.randomBlink()
	return a
}

func (a *anim) randomBlink() time.Duration {
	span := int64(blinkMax - blinkMin)
	return a.elapsed + blinkMin + time.Duration(a.rng.Int64N(span+1))
}

// state 是這一幀的動畫量，由 step 計算。
type state struct {
	mood, prev Mood
	blend      float32 // mood 淡入進度，1 為完成
	blink      float32 // 0 睜開，1 全閉
	breath     float32 // 垂直縮放，1 至 1+breathAmp
	bounce     float32 // 向上位移（畫布單位），>= 0
	mouth      float32 // 0 閉，1 全開
	look       Point
	asleep     bool
	next       time.Duration
	until      time.Duration // 距離下一次眨眼起點；進行中的眨眼為 0
}

func (a *anim) step(in RenderInput) state {
	d := in.Delta
	if d < 0 {
		d = 0
	}
	if d > MaxDelta {
		d = MaxDelta
	}
	if in.Sleeping {
		a.elapsed += d
		a.mood, a.prev, a.fade, a.started = in.Mood, in.Mood, moodFade, true
		a.look = Point{}
		a.blinkAt, a.bounceAt, a.talkAt = -1, -1, -1
		return state{mood: in.Mood, prev: in.Mood, blend: 1, breath: 1, asleep: true}
	}
	a.elapsed += d
	if !a.started {
		a.started, a.mood, a.prev, a.fade = true, in.Mood, in.Mood, moodFade
	} else if in.Mood != a.mood {
		a.prev, a.mood, a.fade = a.mood, in.Mood, 0
		if !in.ReduceMotion && in.Mood.Level() >= moodBounceMin && in.Mood.Level() > a.prev.Level() {
			a.bounceAt = a.elapsed
		}
	}
	if in.ReduceMotion {
		a.fade = moodFade // 直接切換
		a.bounceAt = -1
	} else if a.fade < moodFade {
		a.fade += d
	}

	st := state{mood: a.mood, prev: a.prev, blend: 1, breath: 1}
	if a.fade < moodFade {
		st.blend = float32(a.fade) / float32(moodFade)
	}
	fading := st.blend < 1

	// 呼吸：垂直縮放 1.0 至 1.015，週期 3.6 秒，sine ease-in-out。
	if !in.ReduceMotion {
		phase := 2 * math.Pi * float64(a.elapsed%breathPeriod) / float64(breathPeriod)
		// 量化成 breathSteps 級：所有部位同時換級，畫面在兩級之間完全不變，Controller 才能辨識「沒動」並退避；
		// 每級的位移不到半個 DIP，肉眼看不出階梯。
		lvl := (1 - math.Cos(phase)) / 2
		st.breath = 1 + breathAmp*float32(math.Round(lvl*breathSteps)/breathSteps)
	}

	// 眨眼：隨機間隔 3 至 7 秒，閉 90ms、開 120ms。
	blinking := false
	if a.blinkAt < 0 && a.elapsed >= a.nextBlink {
		a.blinkAt = a.nextBlink
	}
	if a.blinkAt >= 0 {
		t := a.elapsed - a.blinkAt
		switch {
		case t < blinkClose:
			st.blink, blinking = float32(t)/float32(blinkClose), true
		case t < blinkClose+blinkOpen:
			st.blink, blinking = 1-float32(t-blinkClose)/float32(blinkOpen), true
		default:
			a.blinkAt = -1
			a.nextBlink = a.randomBlink()
		}
	}

	// 彈跳：350ms 阻尼正弦，Lv.2 以上升級時觸發一次。
	bouncing := false
	if a.bounceAt >= 0 {
		t := a.elapsed - a.bounceAt
		if t >= bounceLen {
			a.bounceAt = -1
		} else {
			u := float64(t) / float64(bounceLen)
			st.bounce = bounceAmp * float32(math.Sin(u*2*math.Pi)*math.Exp(-3*u))
			if st.bounce < 0 {
				st.bounce = 0
			}
			bouncing = true
		}
	}

	// 嘴型：說話時照 talkPeriod 開合，不說話時緩緩閉上。
	talking := false
	if in.Talking {
		if a.talkAt < 0 {
			a.talkAt = a.elapsed
		}
		t := a.elapsed - a.talkAt
		st.mouth = float32((1 - math.Cos(2*math.Pi*float64(t%talkPeriod)/float64(talkPeriod))) / 2)
		talking = !in.ReduceMotion
		if in.ReduceMotion {
			st.mouth = 0.5
		}
	} else {
		a.talkAt = -1
	}

	// 游標微追隨：瞳孔朝指標方向偏移，指數平滑；沒有指標就緩回中央。
	target := Point{}
	if in.HasPointer {
		target = Point{clamp1((in.Pointer.X - 256) / 256), clamp1((in.Pointer.Y - 176) / 256)}
	}
	k := float32(1)
	if !in.ReduceMotion {
		k = float32(1 - math.Exp(-float64(d)/float64(lookTau)))
	}
	a.look.X += (target.X - a.look.X) * k
	a.look.Y += (target.Y - a.look.Y) * k
	st.look = a.look

	// 游標追隨只調瞳孔位置，隨待機幀率取樣即可，不另外拉高幀率；眨眼 210 毫秒用 30 FPS。
	if !blinking {
		st.until = max(a.nextBlink-a.elapsed, ActiveInterval)
	}
	switch {
	case fading || bouncing || talking:
		st.next = ActiveInterval
	case blinking:
		st.next = BlinkInterval
	case !in.ReduceMotion:
		st.next = IdleInterval // 待機只有呼吸，15 至 20 FPS
	default:
		// 減少動態：只剩眨眼，睡到下次眨眼開始。
		st.next = a.nextBlink - a.elapsed
		if st.next < ActiveInterval {
			st.next = ActiveInterval
		}
	}
	return st
}

func clamp1(v float32) float32 {
	switch {
	case v < -1:
		return -1
	case v > 1:
		return 1
	}
	return v
}

// finalize 套用呼吸縮放（以畫布底緣為基準的垂直縮放）與彈跳位移。
func finalize(ops []Op, breath, bounce float32) {
	if breath == 1 && bounce == 0 {
		return
	}
	const baseline = float32(CanvasSize)
	y := func(v float32) float32 { return baseline + (v-baseline)*breath - bounce }
	for i := range ops {
		o := &ops[i]
		switch o.Kind {
		case OpRect, OpSprite:
			o.R.H *= breath
			o.R.Y = y(o.R.Y)
		case OpLine:
			o.R.Y, o.Y2 = y(o.R.Y), y(o.Y2)
		case OpPolyline:
			for j := range o.Pts {
				o.Pts[j].Y = y(o.Pts[j].Y)
			}
		}
	}
}
