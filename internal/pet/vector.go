package pet

// VectorRenderer 是免外部圖檔的 Q 版保底皮膚：二頭身、固定格線、四級神情。
// 所有靜態座標都落在 4 的倍數的 512 畫布格線上（見 vector_test.go），動畫只加位移與縮放。
type VectorRenderer struct{ a *anim }

// NewVectorRenderer 建立向量皮膚。seed 只決定眨眼間隔，測試傳固定值就能重現。
func NewVectorRenderer(seed uint64) *VectorRenderer { return &VectorRenderer{a: newAnim(seed)} }

func (*VectorRenderer) Name() string { return "vector" }

// 畫布格線上的版面，單位為 512 畫布座標。
const (
	baseline = 464 // 腳底，呼吸縮放與彈跳以此為基準
	eyeBox   = 72
	eyeLeftX = 168
	eyeRight = 272
	eyeY     = 168
	pupilD   = 32
	mouthCX  = 256
	mouthCY  = 280
	eyeLineW = 4
)

// face 是一種 mood 的神情參數，淡入時逐項線性內插。
type face struct {
	scale     float32 // 眼睛放大倍率
	lid       float32 // 上眼瞼蓋住的比例
	lookX     float32 // 瞳孔偏向，-1 至 1
	lookY     float32
	brow      float32 // 眉線濃度，0 至 1
	mouthW    float32
	mouthH    float32
	accentRim bool // 眼白細邊用語意色
}

var faces = map[Mood]face{
	Calm:    {scale: 1, mouthW: 24, mouthH: 8},
	SideEye: {scale: 1, lid: 0.3, lookX: 0.7, mouthW: 16, mouthH: 8},
	Curious: {scale: 1.1, lookY: -0.5, mouthW: 20, mouthH: 20},
	Alert:   {scale: 1.2, brow: 1, mouthW: 32, mouthH: 8, accentRim: true},
}

func faceFor(m Mood) face {
	if f, ok := faces[m]; ok {
		return f
	}
	return faces[Calm]
}

func mix(a, b face, t float32) face {
	return face{
		scale:     lerp(a.scale, b.scale, t),
		lid:       lerp(a.lid, b.lid, t),
		lookX:     lerp(a.lookX, b.lookX, t),
		lookY:     lerp(a.lookY, b.lookY, t),
		brow:      lerp(a.brow, b.brow, t),
		mouthW:    lerp(a.mouthW, b.mouthW, t),
		mouthH:    lerp(a.mouthH, b.mouthH, t),
		accentRim: b.accentRim && t >= 0.5 || a.accentRim && t < 0.5,
	}
}

func circle(cx, cy, d float32, fill, stroke Token, strokeW float32) Op {
	return Op{Kind: OpRect, R: Rect{cx - d/2, cy - d/2, d, d}, Radius: d / 2, Fill: fill, Stroke: stroke, StrokeW: strokeW, Alpha: 1}
}

func (v *VectorRenderer) Render(in RenderInput) Frame {
	st := v.a.step(in)
	f := mix(faceFor(st.prev), faceFor(st.mood), st.blend)
	accent := in.Accent
	if accent == "" {
		accent = TokAmber9
	}
	rim := TokInk
	rimW := float32(eyeLineW)
	if f.accentRim {
		rim, rimW = accent, rimW*2
	}

	ops := make([]Op, 0, 24)
	// 身體與四肢先畫，頭蓋在最上面。
	ops = append(ops,
		Op{Kind: OpRect, R: Rect{176, 312, 160, 136}, Radius: 48, Fill: TokBody, Stroke: TokInk, StrokeW: 6, Alpha: 1},
		circle(168, 368, 48, TokBody, TokInk, 6),
		circle(344, 368, 48, TokBody, TokInk, 6),
		Op{Kind: OpRect, R: Rect{184, 432, 64, 32}, Radius: 16, Fill: TokInk, Alpha: 1},
		Op{Kind: OpRect, R: Rect{264, 432, 64, 32}, Radius: 16, Fill: TokInk, Alpha: 1},
		Op{Kind: OpRect, R: Rect{96, 64, 320, 256}, Radius: 112, Fill: TokFace, Stroke: TokInk, StrokeW: 8, Alpha: 1},
	)

	cover := f.lid
	if st.blink > cover {
		cover = st.blink
	}
	if st.asleep {
		cover = 1
	}
	closed := cover >= 0.98
	d := eyeBox * f.scale
	travel := (d/2 - pupilD/2) * 0.8
	px := clamp1(f.lookX+st.look.X*0.6) * travel
	py := clamp1(f.lookY+st.look.Y*0.6) * travel
	for _, left := range []float32{eyeLeftX, eyeRight} {
		cx, cy := left+eyeBox/2, float32(eyeY+eyeBox/2)
		ops = append(ops, circle(cx, cy, d, TokEyeWhite, rim, rimW))
		if !closed {
			ops = append(ops, circle(cx+px, cy+py, pupilD, TokInk, "", 0))
		}
		if cover > 0 {
			ops = append(ops, Op{Kind: OpRect, R: Rect{cx - d/2 - rimW, cy - d/2 - rimW, d + 2*rimW, cover*d + rimW}, Fill: TokFace, Alpha: 1})
		}
		if closed {
			ops = append(ops, Op{Kind: OpLine, R: Rect{X: cx - 24, Y: cy}, X2: cx + 24, Y2: cy, Stroke: TokInk, StrokeW: 6, Alpha: 1})
		}
	}
	if f.brow > 0.02 { // 傾斜眉線：外高內低
		top := float32(eyeY) + eyeBox/2 - d/2 - 12
		ops = append(ops,
			Op{Kind: OpLine, R: Rect{X: eyeLeftX + 4, Y: top - 12}, X2: eyeLeftX + eyeBox - 4, Y2: top + 8, Stroke: TokInk, StrokeW: 8, Alpha: f.brow},
			Op{Kind: OpLine, R: Rect{X: eyeRight + eyeBox - 4, Y: top - 12}, X2: eyeRight + 4, Y2: top + 8, Stroke: TokInk, StrokeW: 8, Alpha: f.brow},
		)
	}

	mh := f.mouthH
	if open := 6 + 22*st.mouth; in.Talking && open > mh {
		mh = open
	}
	mw := f.mouthW
	mr := mh / 2
	if mr > mw/2 {
		mr = mw / 2
	}
	ops = append(ops, Op{Kind: OpRect, R: Rect{mouthCX - mw/2 + px/4, mouthCY - mh/2, mw, mh}, Radius: mr, Fill: TokInk, Alpha: 1})

	finalize(ops, st.breath, st.bounce)
	return Frame{Ops: ops, Next: st.next}
}

// finalize 套用呼吸縮放（以腳底為基準的垂直縮放）與彈跳位移。
func finalize(ops []Op, breath, bounce float32) {
	if breath == 1 && bounce == 0 {
		return
	}
	y := func(v float32) float32 { return baseline + (v-baseline)*breath - bounce }
	for i := range ops {
		o := &ops[i]
		switch o.Kind {
		case OpRect:
			o.R.H *= breath
			o.R.Y = y(o.R.Y)
		case OpLine:
			o.R.Y, o.Y2 = y(o.R.Y), y(o.Y2)
		case OpSprite:
			o.R.H *= breath
			o.R.Y = y(o.R.Y)
		}
	}
}
