package pet

import "testing"

func covered(rects []IRect, x, y int) bool {
	for _, q := range rects {
		if x >= q.X && x < q.X+q.W && y >= q.Y && y < q.Y+q.H {
			return true
		}
	}
	return false
}

// 移植 windowprobe 的圓形邊界測試：橢圓外一律不被涵蓋，離邊緣一個橫條以內的內部點一律涵蓋。
func TestEllipseRegionBoundary(t *testing.T) {
	cx, cy, rx, ry := 100, 80, 60, 40
	rects := EllipseRegion(cx, cy, rx, ry, regionRow)
	for y := 0; y < 200; y++ {
		for x := 0; x < 220; x++ {
			outside := float64((x-cx)*(x-cx))/float64(rx*rx)+float64((y-cy)*(y-cy))/float64(ry*ry) > 1
			deep := float64((x-cx)*(x-cx))/float64((rx-regionRow-1)*(rx-regionRow-1))+float64((y-cy)*(y-cy))/float64((ry-regionRow-1)*(ry-regionRow-1)) <= 1
			switch {
			case outside && covered(rects, x, y):
				t.Fatalf("橢圓外點 (%d,%d) 被涵蓋", x, y)
			case deep && !covered(rects, x, y):
				t.Fatalf("橢圓內點 (%d,%d) 沒被涵蓋", x, y)
			}
		}
	}
}

func TestCharacterRegionStaysInsideWindowAndIgnoresTransparentCorners(t *testing.T) {
	rects := CharacterRegion()
	for _, r := range rects {
		if r.X < CharX || r.Y < CharY || r.X+r.W > CharX+CharSize || r.Y+r.H > CharY+CharSize {
			t.Fatalf("輸入區域 %+v 超出角色繪製範圍", r)
		}
	}
	for _, pt := range [][2]int{{CharX + 2, CharY + 2}, {CharX + CharSize - 2, CharY + 2}, {0, 0}, {WindowW - 1, 0}, {BubbleRect("短").X - 4, BubbleY + 4}} {
		if covered(rects, pt[0], pt[1]) {
			t.Errorf("透明角落 %v 不該攔點擊", pt)
		}
	}
	if !covered(rects, CharX+CharSize/2, CharY+CharSize/3) {
		t.Error("頭部中心應可點")
	}
}

func TestCoordinateRoundTrip(t *testing.T) {
	x, y := CanvasToWindow(Point{256, 256})
	p := WindowToCanvas(x, y)
	if p.X != 256 || p.Y != 256 {
		t.Errorf("座標換算不可逆：%v", p)
	}
}

func TestCardBoundsClamps(t *testing.T) {
	work := IRect{0, 0, 1440, 900}
	b := CardBounds(1100, 600, 300, work)
	if b.X != 1100+CharX-CardW-cardGap || b.Y != 600+WindowH-cardBottomGap-300 || b.W != CardW || b.H != 300 {
		t.Errorf("預設貼齊角色左緣、底緣在桌寵視窗底緣上方 %d：%+v", cardBottomGap, b)
	}
	if gap := (1100 + CharX) - (b.X + b.W); gap != cardGap {
		t.Errorf("卡片右緣與角色左緣應只隔 %d：%d", cardGap, gap)
	}
	if b := CardBounds(100, 600, 300, work); b.X != 100+CharX+CharSize+cardGap {
		t.Errorf("左側放不下改放角色右側：%d", b.X)
	}
	for _, h := range []int{CardMinH, 300, CardH} {
		b := CardBounds(1400, 880, h, work)
		if b.X < 0 || b.Y < 0 || b.X+b.W > work.W || b.Y+b.H > work.H-cardBottomGap {
			t.Errorf("h=%d 卡片超出工作區：%+v", h, b)
		}
	}
	if ClampCardH(10) != CardMinH || ClampCardH(9999) != CardH || ClampCardH(300) != 300 {
		t.Error("ClampCardH 應限制在 CardMinH 與 CardH 之間")
	}
	px, py := DefaultPosition(work, work)
	if px+WindowW > work.W || py+WindowH > work.H {
		t.Errorf("預設位置超出工作區：%d,%d", px, py)
	}
}

// 極小工作區：實際卡片寬高先被工作區限制，再由固定底緣定位；展開與收合都不越界，底緣不動，
// 內容超出的部分靠卡片內捲動。
func TestCardBoundsTinyWorkArea(t *testing.T) {
	for _, work := range []IRect{{0, 0, 360, 420}, {40, 25, 360, 420}, {0, 0, 300, 200}, {10, 10, 200, 10}} {
		petX, petY := DefaultPosition(work, work)
		for _, pet := range [][2]int{{petX, petY}, {work.X, work.Y}, {work.X + work.W, work.Y + work.H}} {
			var bottom int
			for i, h := range []int{CardMinH, 300, CardH, 9999} {
				b := CardBounds(pet[0], pet[1], h, work)
				if b.W > work.W || b.X < work.X || b.X+b.W > work.X+work.W ||
					b.Y < work.Y || b.Y+b.H > work.Y+work.H || b.W <= 0 || b.H <= 0 {
					t.Fatalf("work=%+v pet=%v h=%d 卡片 %+v 越界", work, pet, h, b)
				}
				if work.H > cardBottomGap && b.Y+b.H > work.Y+work.H-cardBottomGap {
					t.Errorf("work=%+v h=%d 底緣 %d 壓進工作區底部間距", work, h, b.Y+b.H)
				}
				if i == 0 {
					bottom = b.Y + b.H
				} else if got := b.Y + b.H; got != bottom && b.Y != work.Y {
					t.Errorf("work=%+v pet=%v h=%d 底緣 %d 應固定在 %d", work, pet, h, got, bottom)
				}
			}
		}
	}
	b := CardBounds(1000, 600, CardH, IRect{0, 0, 360, 420})
	if b.W != 360 || b.H != 408 || b.Y+b.H != 408 {
		t.Errorf("360×420 工作區：寬限縮到 360、高限縮到 408、底緣 408：%+v", b)
	}
}

// 半身像貼齊螢幕實體底緣：角色繪製框底緣就是視窗底緣，視窗底緣就是 screen 底緣，零縫隙。
// macOS 傳完整 Bounds：WorkArea 扣掉 Dock 後底緣上移，用它算就是懸空的原因。
func TestCharacterAnchoredToScreenBottom(t *testing.T) {
	if CharY+CharSize != WindowH {
		t.Errorf("角色底緣 %d 應等於視窗底緣 %d", CharY+CharSize, WindowH)
	}
	cases := []struct {
		name         string
		screen, work IRect
		wantX        int
	}{
		{"mac Dock 在底部", IRect{0, 0, 1440, 900}, IRect{0, 25, 1440, 815}, 1440 - WindowW - 16},
		{"Dock 在右側改靠工作區右緣", IRect{0, 0, 1440, 900}, IRect{0, 25, 1380, 875}, 1380 - WindowW - 16},
		{"Dock 在左側", IRect{0, 0, 1440, 900}, IRect{80, 25, 1360, 875}, 1440 - WindowW - 16},
		{"副螢幕原點非零", IRect{-1920, 0, 1920, 1080}, IRect{-1920, 25, 1920, 1055}, -WindowW - 16},
		{"高解析度", IRect{0, 0, 3008, 1692}, IRect{0, 38, 3008, 1654}, 3008 - WindowW - 16},
		{"窄到放不下時左緣夾在螢幕內", IRect{100, 0, 200, 600}, IRect{100, 0, 200, 600}, 100},
	}
	for _, c := range cases {
		x, y := DefaultPosition(c.screen, c.work)
		if y+WindowH != c.screen.Y+c.screen.H {
			t.Errorf("%s：視窗底緣 %d 應貼齊螢幕底緣 %d", c.name, y+WindowH, c.screen.Y+c.screen.H)
		}
		if x != c.wantX {
			t.Errorf("%s：x=%d，應為 %d", c.name, x, c.wantX)
		}
		if x < c.screen.X {
			t.Errorf("%s：x=%d 超出螢幕左緣", c.name, x)
		}
	}
}

// 桌寵貼著螢幕最底緣時，卡片仍完整落在工作區內，不被底緣或右緣裁切。
func TestCardInsideWorkWhenPetAtScreenBottom(t *testing.T) {
	screen := IRect{0, 0, 1440, 900}
	for _, work := range []IRect{{0, 25, 1440, 815}, {0, 25, 1380, 875}, {0, 25, 1440, 875}} {
		px, py := DefaultPosition(screen, work)
		for _, h := range []int{CardMinH, 300, CardH, 9999} {
			b := CardBounds(px, py, h, work)
			if b.X < work.X || b.Y < work.Y || b.X+b.W > work.X+work.W || b.Y+b.H > work.Y+work.H-cardBottomGap {
				t.Errorf("work=%+v h=%d 卡片 %+v 超出可視範圍", work, h, b)
			}
		}
	}
}

// 展開時卡片變高，底緣不動、頂緣上移；展開與收合共用同一套定位。
func TestCardGrowsUpwardFromFixedBottom(t *testing.T) {
	work := IRect{0, 0, 1440, 900}
	b1 := CardBounds(1100, 640, 220, work)
	b2 := CardBounds(1100, 640, 360, work)
	if b1.Y+b1.H != b2.Y+b2.H {
		t.Errorf("底緣必須不動：%d 對 %d", b1.Y+b1.H, b2.Y+b2.H)
	}
	if b2.Y >= b1.Y {
		t.Errorf("變高要向上延展：%d 對 %d", b2.Y, b1.Y)
	}
}

// 氣泡寬度依文字自適應，右緣固定對齊角色右緣，並限制在上下限之間。
func TestBubbleWidthAdaptsToText(t *testing.T) {
	short, long := BubbleWidth("TLS 驗證被關掉了"), BubbleWidth("這是一段很長很長很長很長很長很長很長很長很長的提示")
	if short >= long || short < BubbleMinW || long != BubbleMaxW {
		t.Errorf("短句 %d 應小於長句 %d，長句封頂 %d", short, long, BubbleMaxW)
	}
	if w := BubbleWidth(""); w != BubbleMinW {
		t.Errorf("空字串取下限：%d", w)
	}
	for _, text := range []string{"短", "TLS 驗證被關掉了", "這是一段很長很長很長很長很長很長很長很長很長的提示"} {
		r := BubbleRect(text)
		if r.X+r.W != CharX+CharSize || r.Y != BubbleY || r.H != BubbleH || r.X < 0 {
			t.Errorf("%q 氣泡矩形 %+v 應右緣對齊角色、不出視窗", text, r)
		}
		if r.Y+r.H > CharY+20 {
			t.Errorf("%q 氣泡下緣 %d 不該壓到角色頭部", text, r.Y+r.H)
		}
	}
}
