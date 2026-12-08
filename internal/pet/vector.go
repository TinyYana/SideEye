package pet

// VectorRenderer 是免外部圖檔的 Q 版保底皮膚：深青短髮帶呆毛、暖橘外套的二頭身角色。
// 所有靜態座標都落在 4 的倍數的 512 畫布格線上（見 render_test.go），動畫只加位移與縮放。
// 每個 Op 的 Name 是部位標籤（head、pupil、catchlight、lid、brow、mouth、badge 等），測試與除錯靠它辨認。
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
	eyeY     = 216
	pupilD   = 32
	mouthCX  = 256
	mouthCY  = 324
	eyeLineW = 4
	// pupilMargin 是瞳孔邊緣到眼眶內緣至少保留的距離，瞳孔永遠不會貼邊。
	pupilMargin = 6
)

// face 是一種 mood 的神情參數，淡入時逐項線性內插。
type face struct {
	scale    float32 // 眼睛放大倍率
	pupil    float32 // 瞳孔倍率；alert 縮小表示視線聚焦
	lid      float32 // 上眼瞼蓋住的比例
	lookX    float32 // 瞳孔固定偏向，-1 至 1
	lookY    float32
	followX  float32 // 游標追隨的倍率；side_eye 為 0，視線完全由 lookX 決定，游標拉不動它
	followY  float32
	browLift float32 // 眉整體上移（負值為上）
	browTilt float32 // 內側端點下壓量，正值為聚焦、負值為期待
	ahoge    float32 // 呆毛：0 垂下，1 豎直
	badge    float32 // 警示徽記大小倍率，0 不畫
	mouthW   float32
	mouthH   float32
}

var faces = map[Mood]face{
	Calm:    {scale: 1, pupil: 1, followX: 0.45, followY: 0.45, mouthW: 24, mouthH: 8},
	SideEye: {scale: 1, pupil: 1, lid: 0.3, lookX: 1, browTilt: 4, mouthW: 16, mouthH: 8},
	Curious: {scale: 1.1, pupil: 1.1, lookY: -0.5, followX: 0.5, followY: 0.5, browLift: -8, browTilt: -4, ahoge: 0.6, mouthW: 20, mouthH: 20},
	Alert:   {scale: 1.15, pupil: 0.8, followX: 0.3, followY: 0.3, browLift: -4, browTilt: 8, ahoge: 1, badge: 1, mouthW: 32, mouthH: 8},
}

func faceFor(m Mood) face {
	if f, ok := faces[m]; ok {
		return f
	}
	return faces[Calm]
}

func mix(a, b face, t float32) face {
	return face{
		scale: lerp(a.scale, b.scale, t), pupil: lerp(a.pupil, b.pupil, t), lid: lerp(a.lid, b.lid, t),
		lookX: lerp(a.lookX, b.lookX, t), lookY: lerp(a.lookY, b.lookY, t),
		followX: lerp(a.followX, b.followX, t), followY: lerp(a.followY, b.followY, t),
		browLift: lerp(a.browLift, b.browLift, t), browTilt: lerp(a.browTilt, b.browTilt, t),
		ahoge: lerp(a.ahoge, b.ahoge, t), badge: lerp(a.badge, b.badge, t),
		mouthW: lerp(a.mouthW, b.mouthW, t), mouthH: lerp(a.mouthH, b.mouthH, t),
	}
}

func circle(name string, cx, cy, d float32, fill, stroke Token, strokeW float32) Op {
	return Op{Kind: OpRect, Name: name, R: Rect{cx - d/2, cy - d/2, d, d}, Radius: d / 2, Fill: fill, Stroke: stroke, StrokeW: strokeW, Alpha: 1}
}

func rrect(name string, x, y, w, h, r float32, fill, stroke Token, strokeW float32) Op {
	return Op{Kind: OpRect, Name: name, R: Rect{x, y, w, h}, Radius: r, Fill: fill, Stroke: stroke, StrokeW: strokeW, Alpha: 1}
}

func poly(name string, tok Token, w float32, pts ...Point) Op {
	return Op{Kind: OpPolyline, Name: name, Pts: pts, Stroke: tok, StrokeW: w, Alpha: 1}
}

// 呆毛的兩個端點形狀：垂下與豎直，依 face.ahoge 內插。
var ahogeDroop = [4]Point{{252, 100}, {256, 72}, {280, 60}, {304, 72}}
var ahogeUp = [4]Point{{252, 100}, {248, 72}, {256, 48}, {280, 44}}

// bodyOps 是身體與四肢，先畫，頭蓋在最上面。
func bodyOps() []Op {
	return []Op{
		rrect("shoe", 196, 432, 56, 32, 16, TokInk, "", 0),
		rrect("shoe", 260, 432, 56, 32, 16, TokInk, "", 0),
		rrect("torso", 192, 352, 128, 96, 40, TokOutfit, TokInk, 6),
		rrect("collar", 212, 348, 88, 32, 16, TokCollar, TokInk, 4),
		poly("lapel", TokInk, 6, Point{232, 372}, Point{256, 400}, Point{280, 372}),
		circle("hand", 176, 408, 48, TokSkin, TokInk, 6),
		circle("hand", 336, 408, 48, TokSkin, TokInk, 6),
	}
}

// headOps 是髮、耳、臉與臉頰。瀏海在五官之後才畫，見 bangOps。
func headOps() []Op {
	return []Op{
		rrect("hair", 80, 84, 352, 248, 120, TokHair, TokInk, 8),
		circle("ear", 100, 272, 48, TokSkin, TokInk, 6),
		circle("ear", 412, 272, 48, TokSkin, TokInk, 6),
		rrect("head", 104, 120, 304, 240, 112, TokSkin, TokInk, 6),
		{Kind: OpRect, Name: "cheek", R: Rect{148, 296, 40, 40}, Radius: 20, Fill: TokCheek, Alpha: 0.6},
		{Kind: OpRect, Name: "cheek", R: Rect{324, 296, 40, 40}, Radius: 20, Fill: TokCheek, Alpha: 0.6},
	}
}

// bangOps 是參差的瀏海：一條髮帶加五顆圓弧，輪廓不是一整塊方形。
func bangOps() []Op {
	ops := []Op{rrect("bang", 104, 112, 304, 56, 28, TokHair, "", 0)}
	for i, cx := range []float32{140, 196, 256, 316, 372} {
		cy := float32(160)
		if i%2 == 1 {
			cy = 168
		}
		ops = append(ops, circle("bang", cx, cy, 48, TokHair, "", 0))
	}
	return ops
}

// eyeOps 畫一隻眼：眼白、瞳孔、兩個高光、眼瞼與眼瞼線。
func eyeOps(cx, cy, d float32, f face, px, py, cover float32) []Op {
	ops := []Op{circle("eye", cx, cy, d, TokEyeWhite, TokInk, eyeLineW)}
	closed := cover >= 0.98
	if !closed {
		pd := pupilD * f.pupil
		ops = append(ops,
			circle("pupil", cx+px, cy+py, pd, TokInk, "", 0),
			// 兩個高光（catchlight）跟著瞳孔，大的在左上、小的在右下，眼睛才有神。
			Op{Kind: OpRect, Name: "catchlight", R: Rect{cx + px - pd*0.375, cy + py - pd*0.375, pd * 0.375, pd * 0.375}, Radius: pd * 0.1875, Fill: TokEyeWhite, Alpha: 1},
			Op{Kind: OpRect, Name: "catchlight", R: Rect{cx + px + pd/8, cy + py + pd/8, pd / 4, pd / 4}, Radius: pd / 8, Fill: TokEyeWhite, Alpha: 1},
		)
	}
	if cover > 0 {
		y0 := cy - d/2 + cover*d // 眼瞼下緣
		ops = append(ops, Op{Kind: OpRect, Name: "lid", R: Rect{cx - d/2 - eyeLineW, cy - d/2 - eyeLineW, d + 2*eyeLineW, cover*d + eyeLineW}, Fill: TokSkin, Alpha: 1})
		if closed { // 全閉：彎彎的睫毛線
			ops = append(ops, poly("lidline", TokInk, 6, Point{cx - 24, cy}, Point{cx, cy + 8}, Point{cx + 24, cy}))
		} else { // 半闔：一條帶弧度的眼瞼線，不是切平的矩形邊
			ops = append(ops, poly("lidline", TokInk, 6, Point{cx - d/2 + 2, y0}, Point{cx, y0 + 6}, Point{cx + d/2 - 2, y0}))
		}
	}
	return ops
}

// ahogeOp 依 e（0 垂下至 1 豎直）內插呆毛折線。
func ahogeOp(e float32) Op {
	pts := make([]Point, 4)
	for i := range pts {
		pts[i] = Point{lerp(ahogeDroop[i].X, ahogeUp[i].X, e), lerp(ahogeDroop[i].Y, ahogeUp[i].Y, e)}
	}
	return poly("ahoge", TokHair, 12, pts...)
}

func (v *VectorRenderer) Render(in RenderInput) Frame {
	st := v.a.step(in)
	f := mix(faceFor(st.prev), faceFor(st.mood), st.blend)
	accent := in.Accent
	if accent == "" {
		accent = TokAmber9
	}

	ops := make([]Op, 0, 48)
	ops = append(ops, bodyOps()...)
	ops = append(ops, headOps()...)

	cover := f.lid
	if st.blink > cover {
		cover = st.blink
	}
	if st.asleep {
		cover = 1
	}
	d := eyeBox * f.scale
	// 瞳孔偏移：固定偏向加上游標追隨，合成後做「圓形」限幅，瞳孔不會沿方形對角線跑出眼眶；
	// 追隨倍率隨 mood 而定：side_eye 為 0（純水平側視），calm 很小（只在中央柔和跟隨）。
	lx, ly := f.lookX+st.look.X*f.followX, f.lookY+st.look.Y*f.followY
	if n := lx*lx + ly*ly; n > 1 {
		s := 1 / sqrt32(n)
		lx, ly = lx*s, ly*s
	}
	travel := d/2 - pupilD*f.pupil/2 - pupilMargin
	px, py := lx*travel, ly*travel
	for _, left := range []float32{eyeLeftX, eyeRight} {
		ops = append(ops, eyeOps(left+eyeBox/2, eyeY+eyeBox/2, d, f, px, py, cover)...)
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
	ops = append(ops, Op{Kind: OpRect, Name: "mouth", R: Rect{mouthCX - mw/2 + px/4, mouthCY - mh/2, mw, mh}, Radius: mr, Fill: TokInk, Alpha: 1})

	ops = append(ops, bangOps()...)
	// 眉：深青粗弧線，內側端點隨 mood 下壓或上揚；眼睛放大時眉跟著抬高，不壓到眼睛。
	by := float32(eyeY) + eyeBox/2 - d/2 - 12 + f.browLift
	ops = append(ops,
		poly("brow", TokHair, 8, Point{eyeLeftX + 4, by}, Point{eyeLeftX + eyeBox/2, by - 8}, Point{eyeLeftX + eyeBox - 4, by + f.browTilt}),
		poly("brow", TokHair, 8, Point{eyeRight + 4, by + f.browTilt}, Point{eyeRight + eyeBox/2, by - 8}, Point{eyeRight + eyeBox - 4, by}),
		ahogeOp(f.ahoge),
	)
	if bd := 56 * f.badge; bd >= 8 { // alert 的警示徽記：語意色只在這顆小徽記上，眼眶永遠是墨線
		ops = append(ops,
			circle("badge", 416, 100, bd, accent, TokInk, 6),
			rrect("badge_mark", 416-bd/14, 100-bd*0.3, bd/7, bd*0.36, bd/14, TokInk, "", 0),
			circle("badge_mark", 416, 100+bd*0.28, bd/7, TokInk, "", 0),
		)
	}

	finalize(ops, st.breath, st.bounce)
	return Frame{Ops: ops, Next: st.next, Defer: st.until}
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
