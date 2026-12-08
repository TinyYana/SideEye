package gui

import (
	"image"

	"github.com/egoist/mygo/ui"

	"github.com/TinyYana/SideEye/internal/pet"
)

func uiColor(t pet.Token, dark bool, alpha float32) ui.Color {
	c := pet.Resolve(t, dark)
	return ui.RGBA(c.R, c.G, c.B, alpha)
}

// scale 是畫布 512 換成視窗 DIP 的倍率。
const scale = float32(pet.CharSize) / pet.CanvasSize

// canvasRect 把畫布矩形換成視窗內的 ui.Rect。ox、oy 是視窗內容區原點。
func canvasRect(r pet.Rect, ox, oy float32) ui.Rect {
	return ui.Rect{X: ox + pet.CharX + r.X*scale, Y: oy + pet.CharY + r.Y*scale, W: r.W * scale, H: r.H * scale}
}

// bitmaps 快取差分圖的 GPU 位圖：Bitmap 轉換不便宜，只在 UI 執行緒使用。
// 鍵用 frames 名稱，不用 image.Image 介面值：動態型別若不可比較，當 map 鍵會 panic。
type bitmaps map[string]*ui.Bitmap

func (b bitmaps) get(name string, img image.Image) *ui.Bitmap {
	if name == "" { // 沒有名稱就無法安全快取；SpriteRenderer 一律帶名稱
		return ui.NewBitmap(img)
	}
	if bm, ok := b[name]; ok {
		return bm
	}
	bm := ui.NewBitmap(img)
	b[name] = bm
	return bm
}

// drawFrame 把 renderer 的繪製指令畫到 Painter。origin 是視窗內容區的左上角。
func drawFrame(p *ui.Painter, ox, oy float32, f pet.Frame, dark bool, cache bitmaps) {
	for _, op := range f.Ops {
		r := canvasRect(op.R, ox, oy)
		switch op.Kind {
		case pet.OpRect:
			if op.Fill != "" {
				p.Fill(r, uiColor(op.Fill, dark, op.Alpha), op.Radius*scale)
			}
			if op.Stroke != "" && op.StrokeW > 0 {
				p.Stroke(r, uiColor(op.Stroke, dark, op.Alpha), op.Radius*scale, op.StrokeW*scale)
			}
		case pet.OpLine:
			x2 := ox + pet.CharX + op.X2*scale
			y2 := oy + pet.CharY + op.Y2*scale
			// Painter.Line 只畫水平與垂直線；alert 的斜眉要走 StrokePolyline。
			p.StrokePolyline([][2]float32{{r.X, r.Y}, {x2, y2}}, op.StrokeW*scale, uiColor(op.Stroke, dark, op.Alpha))
		case pet.OpSprite:
			if op.Image == nil {
				continue
			}
			// 一律拉伸整張圖到 r：renderer 用 R.H 做腳底垂直呼吸，Contain 會等比抵消它；
			// 不透明與 crossfade 兩條路徑也因此一致。
			var o ui.ImageOptions
			if op.Alpha < 1 {
				o.Tint = ui.RGBA(255, 255, 255, op.Alpha)
			}
			p.ImageRegion(cache.get(op.Name, op.Image), ui.Rect{}, r, o)
		}
	}
}
