package pet

import "math"

// Token 是 DESIGN_SYSTEM.md 第 2 節的色票名稱。renderer 只輸出 Token，
// 實際色值由 Resolve 依系統亮暗決定，所以繪製幀與主題無關，也能在無頭環境斷言。
type Token string

const (
	TokSlate2   Token = "slate2"   // 氣泡與卡片背景（暗色為 3）
	TokSlate6   Token = "slate6"   // 分隔線
	TokSlate11  Token = "slate11"  // 次要文字
	TokSlate12  Token = "slate12"  // 內文
	TokCyan9    Token = "cyan9"    // you_should_know 標記
	TokCyan11   Token = "cyan11"   // you_should_know 文字
	TokAmber9   Token = "amber9"   // heads_up 標記
	TokAmber11  Token = "amber11"  // heads_up 文字
	TokTomato9  Token = "tomato9"  // 高嚴重度標記
	TokTomato11 Token = "tomato11" // 高嚴重度文字
	TokInk      Token = "ink"      // 角色輪廓與瞳孔（固定為 slate 12 淺色值）
	TokEyeWhite Token = "eyewhite" // 眼白（固定為 slate 1 淺色值）
	// 向量角色的固定色票：深青髮色、暖膚色與暖橘服裝互補，亮暗兩種桌面都清楚。
	TokHair   Token = "hair"   // 髮、眉、呆毛（深青）
	TokSkin   Token = "skin"   // 臉、耳、手
	TokCheek  Token = "cheek"  // 臉頰紅暈
	TokOutfit Token = "outfit" // 衣服（暖橘）
	TokCollar Token = "collar" // 領口
	// 氣泡固定為深色：桌寵視窗透明，氣泡要在淺色與深色桌面上都清楚，不跟隨系統亮暗。
	TokBubbleBg   Token = "bubblebg"   // 深石板黑底
	TokBubbleEdge Token = "bubbleedge" // 微亮邊框，讓深色氣泡在深色桌面上也有輪廓
	TokBubbleText Token = "bubbletext" // 亮白文字
)

// Color 是不透明的 sRGB 色值。
type Color struct{ R, G, B uint8 }

type pair struct{ light, dark Color }

// 色值取自 Radix Colors 的 slate、cyan、amber、tomato 色階。amber 11 的淺色值調暗，讓它在 slate 2 上達到 4.5:1（見 palette_test.go）。
// 角色本體（Ink、EyeWhite、Face、Body）是物件而不是介面，固定用淺色階，亮暗兩種桌面都清楚。
var palette = map[Token]pair{
	TokSlate2:   {Color{0xf9, 0xf9, 0xfb}, Color{0x21, 0x22, 0x25}},
	TokSlate6:   {Color{0xd9, 0xd9, 0xe0}, Color{0x36, 0x3a, 0x3f}},
	TokSlate11:  {Color{0x60, 0x64, 0x6c}, Color{0xb0, 0xb4, 0xba}},
	TokSlate12:  {Color{0x1c, 0x20, 0x24}, Color{0xed, 0xee, 0xf0}},
	TokCyan9:    {Color{0x00, 0xa2, 0xc7}, Color{0x00, 0xa2, 0xc7}},
	TokCyan11:   {Color{0x00, 0x74, 0x91}, Color{0x4c, 0xcc, 0xe6}},
	TokAmber9:   {Color{0xff, 0xc5, 0x3d}, Color{0xff, 0xc5, 0x3d}},
	TokAmber11:  {Color{0x9e, 0x5c, 0x00}, Color{0xff, 0xca, 0x16}},
	TokTomato9:  {Color{0xe5, 0x4d, 0x2e}, Color{0xe5, 0x4d, 0x2e}},
	TokTomato11: {Color{0xd1, 0x34, 0x15}, Color{0xff, 0x97, 0x7d}},
	TokInk:      {Color{0x1c, 0x20, 0x24}, Color{0x1c, 0x20, 0x24}},
	TokEyeWhite: {Color{0xfc, 0xfc, 0xfd}, Color{0xfc, 0xfc, 0xfd}},
	TokHair:     {Color{0x1f, 0x4d, 0x5a}, Color{0x1f, 0x4d, 0x5a}},
	TokSkin:     {Color{0xff, 0xe3, 0xd2}, Color{0xff, 0xe3, 0xd2}},
	TokCheek:    {Color{0xff, 0x9c, 0x9a}, Color{0xff, 0x9c, 0x9a}},
	TokOutfit:   {Color{0xf0, 0x8a, 0x4b}, Color{0xf0, 0x8a, 0x4b}},
	TokCollar:   {Color{0xff, 0xf7, 0xed}, Color{0xff, 0xf7, 0xed}},

	TokBubbleBg:   {Color{0x16, 0x1a, 0x22}, Color{0x16, 0x1a, 0x22}},
	TokBubbleEdge: {Color{0x64, 0x6f, 0x83}, Color{0x64, 0x6f, 0x83}},
	TokBubbleText: {Color{0xf4, 0xf6, 0xfa}, Color{0xf4, 0xf6, 0xfa}},
}

// Resolve 回傳 token 在指定亮暗下的色值；未知 token 回傳 slate 12，避免畫出看不見的元素。
func Resolve(t Token, dark bool) Color {
	p, ok := palette[t]
	if !ok {
		p = palette[TokSlate12]
	}
	if dark {
		return p.dark
	}
	return p.light
}

// Contrast 回傳兩色的 WCAG 對比值，供測試與 gui 自檢使用。
func Contrast(a, b Color) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(c Color) float64 {
	lin := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}
