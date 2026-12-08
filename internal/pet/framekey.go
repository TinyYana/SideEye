package pet

import "math"

// frameKey 是一幀量化後的指紋：座標量化到約半個 DIP（1.6 畫布單位）、透明度量化到 1/32，
// 肉眼看不出差異的幀（呼吸的次像素變化、瞳孔平滑的尾巴）視為同一幀，Controller 才知道畫面其實沒動。
type frameKey struct {
	ops    []opKey
	bubble bubbleKey
}

type opKey struct {
	kind                OpKind
	name                string
	fill, stroke        Token
	x, y, w, h, x2, y2  int32
	alpha, strokeW, rad int32
	pts                 [8]int32 // 折線前 4 個頂點
}

type bubbleKey struct {
	visible bool
	text    string
	alpha   int32
	dy      int32
}

func q(v, step float32) int32 { return int32(math.Round(float64(v / step))) }

const qCoord = float32(CanvasSize) / CharSize / 2 // 半個 DIP 的畫布單位

func keyOf(f Frame, b BubbleView) frameKey {
	k := frameKey{ops: make([]opKey, len(f.Ops)),
		bubble: bubbleKey{b.Visible, b.Text, q(b.Alpha, 1.0/32), q(b.DY, 0.5)}}
	for i, o := range f.Ops {
		k.ops[i] = opKey{o.Kind, o.Name, o.Fill, o.Stroke,
			q(o.R.X, qCoord), q(o.R.Y, qCoord), q(o.R.W, qCoord), q(o.R.H, qCoord), q(o.X2, qCoord), q(o.Y2, qCoord),
			q(o.Alpha, 1.0/32), q(o.StrokeW, 0.5), q(o.Radius, qCoord), [8]int32{}}
		for j := 0; j < len(o.Pts) && j < 4; j++ {
			k.ops[i].pts[2*j], k.ops[i].pts[2*j+1] = q(o.Pts[j].X, qCoord), q(o.Pts[j].Y, qCoord)
		}
	}
	return k
}

func (a frameKey) equal(b frameKey) bool {
	if a.bubble != b.bubble || len(a.ops) != len(b.ops) {
		return false
	}
	for i := range a.ops {
		if a.ops[i] != b.ops[i] {
			return false
		}
	}
	return true
}
