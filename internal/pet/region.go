package pet

import "math"

// IRect 是視窗座標（DIP）的整數矩形，與 mygo.Rectangle 同形，由 gui 轉換。
type IRect struct{ X, Y, W, H int }

// 桌寵視窗版面（DIP）。視窗只含角色與一則短氣泡，大面積內容都在 Detail Card 視窗。
// 視窗底緣就是工作區底緣（見 DefaultPosition），角色半身像貼著視窗底緣，從螢幕底部探出來。
const (
	WindowW   = 320
	WindowH   = 256
	CharSize  = 160 // 角色繪製邊長，畫布 512 縮放到此
	CharX     = WindowW - CharSize - 16
	CharY     = WindowH - CharSize
	regionRow = 4 // 橫條高度，與 windowprobe 相同
)

// 氣泡版面（DIP）：寬度依文字自適應，右緣對齊角色右緣，下緣略壓進角色頭頂上方的透明安全邊。
const (
	BubbleH      = 40
	BubbleMinW   = 112
	BubbleMaxW   = 288
	BubbleY      = CharY - BubbleH + 18
	BubblePadX   = 14 // 氣泡左右內距
	BubbleDot    = 8  // 語意標記點邊長
	BubbleGap    = 8  // 標記點與文字的間距
	BubbleFont   = 14
	bubbleBorder = 1
)

// TextWidth 以字級 size 估算單行文字寬度（DIP）：全形一個字級，半形約 0.56 個字級。
// 沒有量字型的條件（pet 不依賴 mygo）時，這個估算同時供氣泡寬度與卡片高度使用，估不準的代價是
// 氣泡尾端略留白或以省略號收尾、卡片底部略有空白或多一行捲動。
func TextWidth(s string, size float32) float32 {
	var w float32
	for _, r := range s {
		if r < 0x2E80 {
			w += size * 0.56
		} else {
			w += size
		}
	}
	return w
}

// BubbleWidth 依氣泡文字回傳自適應寬度，限制在 [BubbleMinW, BubbleMaxW]。
func BubbleWidth(text string) int {
	w := 2*BubblePadX + BubbleDot + BubbleGap + 2*bubbleBorder + 2 + int(math.Ceil(float64(TextWidth(text, BubbleFont))))
	return max(BubbleMinW, min(w, BubbleMaxW))
}

// CanvasToWindow 把畫布座標換成視窗座標。
func CanvasToWindow(p Point) (x, y float32) {
	s := float32(CharSize) / CanvasSize
	return CharX + p.X*s, CharY + p.Y*s
}

// WindowToCanvas 把視窗座標換成畫布座標，游標追隨用。
func WindowToCanvas(x, y float32) Point {
	s := float32(CanvasSize) / CharSize
	return Point{(x - CharX) * s, (y - CharY) * s}
}

// EllipseRegion 回傳中心 (cx,cy)、半徑 (rx,ry) 的橢圓輸入區域，以每 step 高的橫條近似。
// 每個矩形都完整落在橢圓內，所以橢圓外的透明角落不會攔點擊（對齊 windowprobe 的 circleRegion）。
// ponytail: 橫條近似，邊緣最多少一個橫條寬；要更貼再縮小 step。
func EllipseRegion(cx, cy, rx, ry, step int) []IRect {
	var out []IRect
	for y := cy - ry; y < cy+ry; y += step {
		h := min(step, cy+ry-y)
		far := max(abs(y-cy), abs(y+h-cy)) // 橫條上離中心最遠的 y 偏移
		half := int(float64(rx) * math.Sqrt(math.Max(0, 1-float64(far*far)/float64(ry*ry))))
		if half > 0 {
			out = append(out, IRect{cx - half, y, 2 * half, h})
		}
	}
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// CharacterRegion 是角色在視窗內的可點擊區域：頭部橢圓加身體矩形。
func CharacterRegion() []IRect {
	s := float64(CharSize) / CanvasSize
	px := func(v float64) int { return int(math.Round(v * s)) }
	out := EllipseRegion(CharX+px(256), CharY+px(192), px(160), px(128), regionRow)
	return append(out, IRect{CharX + px(184), CharY + px(312), px(144), px(136)})
}

// BubbleRect 是顯示 text 的氣泡在視窗內的矩形，輸入區域與繪製共用它。
func BubbleRect(text string) IRect {
	w := BubbleWidth(text)
	return IRect{CharX + CharSize - w, BubbleY, w, BubbleH}
}

// Detail Card 視窗尺寸（DIP）。高度依內容在 CardMinH 與 CardH（捲動上限）之間取，見 ClampCardH。
const (
	CardW         = 380
	CardH         = 440
	CardMinH      = 160
	cardGap       = 12 // 卡片與角色本體之間的間距
	cardBottomGap = 12 // 卡片底緣與工作區底緣的間距
)

// ClampCardH 把內容估出的高度限制在可用範圍內，超出上限的內容靠卡片內捲動。
func ClampCardH(h int) int { return max(CardMinH, min(h, CardH)) }

// CardPosition 回傳高 h 的 Detail Card 左上角：貼齊角色本體（不是透明的桌寵視窗）左緣，
// 優先放在角色左側，放不下就放右側，並限制在工作區內。底緣固定在桌寵視窗底緣上方 cardBottomGap，
// 所以高度增加時卡片向上延展，展開與收合共用同一套定位。
func CardPosition(petX, petY, h int, work IRect) (x, y int) {
	x = petX + CharX - CardW - cardGap
	if x < work.X {
		x = petX + CharX + CharSize + cardGap
	}
	y = petY + WindowH - cardBottomGap - h
	x = max(work.X, min(x, work.X+work.W-CardW))
	y = max(work.Y, min(y, work.Y+work.H-h))
	return x, y
}

// DefaultPosition 回傳桌寵視窗預設位置：右側內縮 16，視窗底緣貼齊工作區底緣。
func DefaultPosition(work IRect) (x, y int) {
	return work.X + work.W - WindowW - 16, work.Y + work.H - WindowH
}
