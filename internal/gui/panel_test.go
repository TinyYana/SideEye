package gui

import (
	"slices"
	"testing"
)

type fakePanel struct {
	mask  uint
	level int
	calls []string
}

func (f *fakePanel) StyleMask() uint     { return f.mask }
func (f *fakePanel) SetStyleMask(m uint) { f.mask = m; f.calls = append(f.calls, "SetStyleMask") }
func (f *fakePanel) SetLevel(l int)      { f.level = l; f.calls = append(f.calls, "SetLevel") }
func (f *fakePanel) MakeClear()          { f.calls = append(f.calls, "MakeClear") }

const (
	maskNonactivating = 1 << 7
	maskFullSize      = 1 << 15
)

func TestWithoutTitledKeepsOtherBitsAndIsIdempotent(t *testing.T) {
	in := uint(styleTitled | maskNonactivating | maskFullSize)
	got := withoutTitled(in)
	if got != maskNonactivating|maskFullSize {
		t.Fatalf("只該拿掉 Titled：%#x", got)
	}
	if withoutTitled(got) != got {
		t.Errorf("重複套用結果要相同")
	}
}

func TestOverlayPetPanelStripsTitledThenClearsAndRaises(t *testing.T) {
	p := &fakePanel{mask: styleTitled | maskNonactivating | maskFullSize}
	overlayPetPanel(p)
	if p.mask&styleTitled != 0 || p.mask&maskNonactivating == 0 {
		t.Errorf("要拿掉 Titled 並保留 NonactivatingPanel：%#x", p.mask)
	}
	if p.level != levelStatus {
		t.Errorf("level = %d", p.level)
	}
	// 外框重建後的透明與陰影設定必須在改樣式之後。
	if want := []string{"SetStyleMask", "MakeClear", "SetLevel"}; !slices.Equal(p.calls, want) {
		t.Errorf("呼叫順序 %v，應為 %v", p.calls, want)
	}
}

func TestOverlayPetPanelSkipsStyleWhenAlreadyBorderless(t *testing.T) {
	p := &fakePanel{mask: maskNonactivating}
	overlayPetPanel(p)
	if want := []string{"SetLevel"}; !slices.Equal(p.calls, want) {
		t.Errorf("樣式沒變不該重設：%v", p.calls)
	}
}

func TestPanelLevelsOrder(t *testing.T) {
	if !(levelDock < levelStatus && levelStatus < levelCard) {
		t.Fatalf("要 Dock(%d) < 桌寵(%d) < 卡片(%d)", levelDock, levelStatus, levelCard)
	}
	c := &fakePanel{mask: styleTitled | maskNonactivating}
	raiseCardPanel(c)
	if c.level != levelCard || c.mask != styleTitled|maskNonactivating {
		t.Errorf("卡片只升 level、不動樣式：level=%d mask=%#x", c.level, c.mask)
	}
}

func TestNilPanelDoesNotPanic(t *testing.T) {
	overlayPetPanel(nil)
	raiseCardPanel(nil)
	if newPanelOps(0) != nil {
		t.Error("handle 0 要回 nil，不對空指標送訊息")
	}
}
