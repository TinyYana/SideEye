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

func TestCardPositionClamps(t *testing.T) {
	work := IRect{0, 0, 1440, 900}
	x, y := CardPosition(1100, 600, 300, work)
	if x != 1100+CharX-CardW-cardGap || y != 600+WindowH-cardBottomGap-300 {
		t.Errorf("預設貼齊角色左緣、底緣在桌寵視窗底緣上方 %d：%d,%d", cardBottomGap, x, y)
	}
	if gap := (1100 + CharX) - (x + CardW); gap != cardGap {
		t.Errorf("卡片右緣與角色左緣應只隔 %d：%d", cardGap, gap)
	}
	if x, _ := CardPosition(100, 600, 300, work); x != 100+CharX+CharSize+cardGap {
		t.Errorf("左側放不下改放角色右側：%d", x)
	}
	for _, h := range []int{CardMinH, 300, CardH} {
		x, y := CardPosition(1400, 880, h, work)
		if x < 0 || y < 0 || x+CardW > work.W || y+h > work.H {
			t.Errorf("h=%d 卡片超出工作區：%d,%d", h, x, y)
		}
	}
	if ClampCardH(10) != CardMinH || ClampCardH(9999) != CardH || ClampCardH(300) != 300 {
		t.Error("ClampCardH 應限制在 CardMinH 與 CardH 之間")
	}
	px, py := DefaultPosition(work)
	if px+WindowW > work.W || py+WindowH > work.H {
		t.Errorf("預設位置超出工作區：%d,%d", px, py)
	}
}

// 半身像貼齊工作區底緣：視窗底緣就是工作區底緣，角色繪製框底緣就是視窗底緣。
func TestCharacterAnchoredToWorkAreaBottom(t *testing.T) {
	if CharY+CharSize != WindowH {
		t.Errorf("角色底緣 %d 應等於視窗底緣 %d", CharY+CharSize, WindowH)
	}
	work := IRect{0, 25, 1440, 875}
	px, py := DefaultPosition(work)
	if py+WindowH != work.Y+work.H {
		t.Errorf("視窗底緣 %d 應貼齊工作區底緣 %d", py+WindowH, work.Y+work.H)
	}
	if work.X+work.W-(px+WindowW) != 16 {
		t.Errorf("右側應保留 16：%d", work.X+work.W-(px+WindowW))
	}
}

// 展開時卡片變高，底緣不動、頂緣上移；展開與收合共用同一套定位。
func TestCardGrowsUpwardFromFixedBottom(t *testing.T) {
	work := IRect{0, 0, 1440, 900}
	_, y1 := CardPosition(1100, 640, 220, work)
	_, y2 := CardPosition(1100, 640, 360, work)
	if y1+220 != y2+360 {
		t.Errorf("底緣必須不動：%d 對 %d", y1+220, y2+360)
	}
	if y2 >= y1 {
		t.Errorf("變高要向上延展：%d 對 %d", y2, y1)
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
