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
	if x, _ := CardPosition(1100, 600, work); x != 1100-CardW-12 {
		t.Errorf("預設放左側：%d", x)
	}
	if x, _ := CardPosition(100, 600, work); x != 100+WindowW+12 {
		t.Errorf("左側放不下改放右側：%d", x)
	}
	x, y := CardPosition(1400, 880, work)
	if x < 0 || y < 0 || x+CardW > work.W || y+CardH > work.H {
		t.Errorf("卡片超出工作區：%d,%d", x, y)
	}
	px, py := DefaultPosition(work)
	if px+WindowW > work.W || py+WindowH > work.H {
		t.Errorf("預設位置超出工作區：%d,%d", px, py)
	}
}
