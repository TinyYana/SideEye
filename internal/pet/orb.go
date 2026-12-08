package pet

// OrbRenderer 是極端無圖邊界（例如模擬圖片解碼全失敗）下的極簡幾何狀態圓標。
// 只以純深色 Radix 圓形底搭配極簡狀態外環與中心狀態色點呈現 mood，不繪製任何五官或人形輪廓。
type OrbRenderer struct{ a *anim }

// NewOrbRenderer 建立極簡幾何狀態圓標 renderer。seed 只決定動畫時序，測試傳固定值即可重現。
func NewOrbRenderer(seed uint64) *OrbRenderer { return &OrbRenderer{a: newAnim(seed)} }

func (*OrbRenderer) Name() string { return "orb" }

func orbStatus(m Mood, accent Token) (tok Token, dotD, ringW, ringAlpha float32) {
	switch m {
	case SideEye:
		return TokCyan9, 40, 6, 0.85
	case Curious:
		return TokAmber9, 52, 8, 1
	case Alert:
		if accent == "" {
			accent = TokTomato9
		}
		return accent, 64, 10, 1
	default:
		return TokSlate11, 32, 4, 0.35
	}
}

func (o *OrbRenderer) Render(in RenderInput) Frame {
	st := o.a.step(in)
	tok, dotD, ringW, ringAlpha := orbStatus(st.mood, in.Accent)

	baseAlpha := float32(1)
	dotAlpha := float32(1)
	if st.asleep {
		baseAlpha = 0.75
		ringAlpha = 0.35
		dotAlpha = 0.45
	} else if in.Talking {
		dotD += 12 * st.mouth
	}

	const (
		orbBaseD = float32(256)
		mid      = float32(CanvasSize) / 2
	)
	// 呼吸採用等比縮放（width 與 height 同步縮放），圓標在任何時刻都維持正圓，不拉成橢圓。
	orbD := orbBaseD * st.breath
	dotScaled := dotD * st.breath
	cy := mid - st.bounce
	ops := []Op{
		{
			Kind:    OpRect,
			Name:    "orb",
			R:       Rect{mid - orbD/2, cy - orbD/2, orbD, orbD},
			Radius:  orbD / 2,
			Fill:    TokBubbleBg,
			Stroke:  TokBubbleEdge,
			StrokeW: 6 * st.breath,
			Alpha:   baseAlpha,
		},
		{
			Kind:    OpRect,
			Name:    "status_ring",
			R:       Rect{mid - orbD/2, cy - orbD/2, orbD, orbD},
			Radius:  orbD / 2,
			Stroke:  tok,
			StrokeW: ringW * st.breath,
			Alpha:   ringAlpha,
		},
		{
			Kind:   OpRect,
			Name:   "status_dot",
			R:      Rect{mid - dotScaled/2, cy - dotScaled/2, dotScaled, dotScaled},
			Radius: dotScaled / 2,
			Fill:   tok,
			Alpha:  dotAlpha,
		},
	}

	return Frame{Ops: ops, Next: st.next, Defer: st.until}
}
