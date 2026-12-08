package gui

import (
	"image"
	"runtime/debug"
	"sync/atomic"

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

// bitmapEntry 是一張差分的 GPU 位圖與它畫過幾次。
type bitmapEntry struct {
	bm    *ui.Bitmap
	draws int
}

// bitmaps 快取差分圖的 GPU 位圖：Bitmap 轉換不便宜，只在 UI 執行緒使用。
// 鍵用 frames 名稱，不用 image.Image 介面值：動態型別若不可比較，當 map 鍵會 panic。
// 常駐數量由 renderer 決定（Frame.Retain，最多 2 張）；prune 會把其餘位圖立刻丟掉。
//
// mygo 的 Bitmap 沒有 Destroy：NewBitmap 把圖轉成自己的 RGBA 拷貝；Metal renderer 另外以圖的 ID
// 快取 GPU 貼圖，丟掉 Bitmap 並不會立刻釋放貼圖，要等 renderer 的 sweep（每 120 幀一次，
// 超過 240 幀沒畫的貼圖才釋放）或視窗閒置的 trim（見 docs/MYGO_SPIKE_NOTES.md 10）。
// 所以這裡能控制的是 CPU 側：丟掉 Bitmap 與來源圖的引用，畫過後用 ReleasePixels 丟掉 CPU 拷貝，
// 同時限制同一時間最多 2 張，GPU 貼圖的存量因此有上界。
type bitmaps map[string]*bitmapEntry

func (b bitmaps) get(name string, img image.Image) *ui.Bitmap {
	if name == "" { // 沒有名稱就無法安全快取；SpriteRenderer 一律帶名稱
		return ui.NewBitmap(img)
	}
	e, ok := b[name]
	if !ok {
		e = &bitmapEntry{bm: ui.NewBitmap(img)}
		b[name] = e
	}
	return e.bm
}

// drawn 記錄 name 又畫了一次。第二次繪製時貼圖已確定上傳，可以丟掉 CPU 拷貝。
func (b bitmaps) drawn(name string) {
	if e := b[name]; e != nil {
		if e.draws++; e.draws == 2 {
			e.bm.ReleasePixels()
		}
	}
}

// reclaim 在位圖被丟掉後請 Go 把堆還給作業系統；單一在途，不會堆疊。測試可替換。
var reclaim = func() {
	if reclaiming.CompareAndSwap(false, true) {
		go func() {
			defer reclaiming.Store(false)
			debug.FreeOSMemory()
		}()
	}
}

var reclaiming atomic.Bool

// prune 丟掉本幀沒用到、renderer 也不再保留的位圖（crossfade 結束後的舊姿勢、退回向量後的全部）。
func (b bitmaps) prune(f pet.Frame) {
	keep := make(map[string]bool, 2)
	for _, op := range f.Ops {
		if op.Kind == pet.OpSprite {
			keep[op.Name] = true
		}
	}
	for _, n := range f.Retain {
		keep[n] = true
	}
	dropped := false
	for n := range b {
		if !keep[n] {
			delete(b, n)
			dropped = true
		}
	}
	if dropped {
		reclaim()
	}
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
		case pet.OpPolyline:
			if len(op.Pts) < 2 {
				continue
			}
			pts := make([][2]float32, len(op.Pts))
			for i, pt := range op.Pts {
				pts[i] = [2]float32{ox + pet.CharX + pt.X*scale, oy + pet.CharY + pt.Y*scale}
			}
			p.StrokePolyline(pts, op.StrokeW*scale, uiColor(op.Stroke, dark, op.Alpha))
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
			cache.drawn(op.Name)
		}
	}
	cache.prune(f)
}
