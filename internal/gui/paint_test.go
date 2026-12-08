package gui

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/TinyYana/SideEye/internal/pet"
)

// render 用 mygo 的無頭 Tester 畫一幀：不開視窗，只讀回像素。角色框放在視窗的 (CharX, CharY)，像素座標同視窗座標。
func render(t *testing.T, f pet.Frame, cache bitmaps) *image.RGBA {
	t.Helper()
	view := func(c *ui.Context) {
		c.Root().Background(ui.Transparent)
		ui.Column(c).Fill().Children(func() {
			ui.Column(c).Absolute().Left(pet.CharX).Top(pet.CharY).Size(pet.CharSize, pet.CharSize).Draw(func(p *ui.Painter, r ui.Rect) {
				drawFrame(p, r.X-pet.CharX, r.Y-pet.CharY, f, false, cache)
			})
		})
	}
	tt := ui.NewTester(view, pet.WindowW, pet.WindowH)
	tt.Frame()
	return tt.Image()
}

func painted(img *image.RGBA, x, y int) bool {
	_, _, _, a := img.At(x, y).RGBA()
	return a > 0x4000
}

// 斜眉：Painter.Line 只畫水平或垂直線，斜線必須走 StrokePolyline。
// 從左上到右下的對角線，中點要有像素，偏離對角線的角落不能有。
func TestSlantedLineIsDrawnAsDiagonal(t *testing.T) {
	f := pet.Frame{Ops: []pet.Op{{Kind: pet.OpLine, R: pet.Rect{X: 0, Y: 0}, X2: 512, Y2: 512, Stroke: pet.TokSlate12, StrokeW: 24, Alpha: 1}}}
	img := render(t, f, bitmaps{})
	m := int(pet.CharX + pet.CharSize/2)
	cy := int(pet.CharY + pet.CharSize/2)
	if !painted(img, m, cy) {
		t.Fatalf("對角線中點 (%d,%d) 沒有像素", m, cy)
	}
	// 退化成水平條時，右上角附近會有像素；真正的斜線這裡必須是空的。
	if painted(img, int(pet.CharX+pet.CharSize)-6, int(pet.CharY)+6) {
		t.Error("斜線右上角有像素：斜眉退化成水平或垂直條")
	}
	if painted(img, int(pet.CharX)+6, int(pet.CharY+pet.CharSize)-6) {
		t.Error("斜線左下角有像素")
	}
}

// 水平線也走 StrokePolyline，仍要有像素。
func TestHorizontalLineStillDrawn(t *testing.T) {
	f := pet.Frame{Ops: []pet.Op{{Kind: pet.OpLine, R: pet.Rect{X: 64, Y: 256}, X2: 448, Y2: 256, Stroke: pet.TokSlate12, StrokeW: 24, Alpha: 1}}}
	img := render(t, f, bitmaps{})
	if !painted(img, int(pet.CharX+pet.CharSize/2), int(pet.CharY+pet.CharSize/2)) {
		t.Error("水平線中點沒有像素")
	}
}

func solid(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{200, 30, 30, 255})
		}
	}
	return img
}

// 差分圖的垂直呼吸靠縮 R.H：不透明與 crossfade 兩條路徑都要拉伸到 R，不能被 Contain 等比抵消。
// R 是寬 512、高 256 的扁框：拉伸時左側邊緣有像素；Contain 會置中成 256 寬，左側邊緣是空的。
func TestSpriteStretchesToRectOpaqueAndFading(t *testing.T) {
	for _, alpha := range []float32{1, 0.6} {
		op := pet.Op{Kind: pet.OpSprite, R: pet.Rect{X: 0, Y: 128, W: 512, H: 256}, Image: solid(32, 32), Name: "a", Alpha: alpha}
		img := render(t, pet.Frame{Ops: []pet.Op{op}}, bitmaps{})
		if !painted(img, int(pet.CharX)+4, int(pet.CharY+pet.CharSize/2)) {
			t.Errorf("alpha %v：左側邊緣沒有像素，差分圖被等比縮放而不是拉伸", alpha)
		}
		if painted(img, int(pet.CharX+pet.CharSize/2), int(pet.CharY)+4) {
			t.Errorf("alpha %v：R 以外的上緣有像素", alpha)
		}
	}
}

// 位圖快取鍵是 frames 名稱，不是 image.Image 介面值；動態型別不可比較時也不能 panic。
type unhashable struct {
	image.Image
	_ []int
}

func TestBitmapsCacheKeyedByName(t *testing.T) {
	c := bitmaps{}
	img := unhashable{Image: solid(8, 8)}
	a := c.get("a", img)
	if a == nil || c.get("a", img) != a || len(c) != 1 {
		t.Fatal("同名稱應命中快取")
	}
	if c.get("", img) == nil || len(c) != 1 {
		t.Error("沒有名稱時不快取也不 panic")
	}
}
