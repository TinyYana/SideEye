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
	for _, pt := range [][2]int{{CharX + 2, CharY + 2}, {CharX + CharSize - 2, CharY + 2}, {0, 0}, {WindowW - 1, 0}, {BubbleX + 4, BubbleY + 4}} {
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
	if x != 1100+CharX-CardW-cardGap || y != 600+WindowH-300 {
		t.Errorf("預設貼齊角色左緣、底緣對齊桌寵視窗：%d,%d", x, y)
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
