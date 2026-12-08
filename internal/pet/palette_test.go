package pet

import "testing"

// 文字對比：一般文字 4.5:1（DESIGN_SYSTEM.md 第 2 節）。背景是氣泡與卡片的 slate 2（暗色為 3）。
func TestPaletteTextContrast(t *testing.T) {
	for _, dark := range []bool{false, true} {
		bg := Resolve(TokSlate2, dark)
		for _, tok := range []Token{TokSlate11, TokSlate12, TokCyan11, TokAmber11, TokTomato11} {
			if c := Contrast(Resolve(tok, dark), bg); c < 4.5 {
				t.Errorf("dark=%v %s 對比 %.2f，需至少 4.5", dark, tok, c)
			}
		}
	}
}

func TestResolveUnknownFallsBackToInk(t *testing.T) {
	if Resolve("nope", false) != Resolve(TokSlate12, false) {
		t.Error("未知 token 應退回 slate 12")
	}
}

// 氣泡固定為深色高對比：文字至少 4.5:1，語意標記點與邊框至少 3:1（非文字元素），亮暗桌面用同一組色。
func TestBubblePaletteContrast(t *testing.T) {
	for _, dark := range []bool{false, true} {
		bg := Resolve(TokBubbleBg, dark)
		if bg != Resolve(TokBubbleBg, !dark) || Resolve(TokBubbleText, dark) != Resolve(TokBubbleText, !dark) {
			t.Error("氣泡色票不應隨系統亮暗改變")
		}
		if c := Contrast(Resolve(TokBubbleText, dark), bg); c < 4.5 {
			t.Errorf("氣泡文字對比 %.2f，需至少 4.5", c)
		}
		for _, tok := range []Token{TokCyan9, TokAmber9, TokTomato9, TokBubbleEdge} {
			if c := Contrast(Resolve(tok, dark), bg); c < 3 {
				t.Errorf("%s 對氣泡底色對比 %.2f，需至少 3", tok, c)
			}
		}
	}
	// 深色氣泡在淺色桌面上也要立體清楚：對最淺的桌面底（白）至少 12:1。
	if c := Contrast(Resolve(TokBubbleBg, false), Color{0xff, 0xff, 0xff}); c < 12 {
		t.Errorf("氣泡底色對白色桌面只有 %.2f", c)
	}
}

// 角色不能再是灰白方塊：髮色與膚色、服裝彼此要有明確差異，眼白高光在瞳孔上清楚。
func TestCharacterPaletteIsDistinct(t *testing.T) {
	skin, hair, outfit, ink := Resolve(TokSkin, false), Resolve(TokHair, false), Resolve(TokOutfit, false), Resolve(TokInk, false)
	if c := Contrast(skin, hair); c < 5 {
		t.Errorf("髮色與膚色對比 %.2f", c)
	}
	if c := Contrast(Resolve(TokEyeWhite, false), ink); c < 12 {
		t.Errorf("高光與瞳孔對比 %.2f", c)
	}
	if skin == outfit || hair == outfit || skin == Resolve(TokSlate12, true) {
		t.Error("膚、髮、服裝應是不同色")
	}
}
