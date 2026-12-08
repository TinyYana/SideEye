package pet

import "testing"

// 文字對比：一般文字 4.5:1（DESIGN_SYSTEM.md 第 2 節）。背景是氣泡與卡片的 slate 2（暗色為 3）。
func TestPaletteTextContrast(t *testing.T) {
	for _, dark := range []bool{false, true} {
		bg := Resolve(TokSlate2, dark)
		for _, tok := range []Token{TokSlate11, TokSlate12, TokCyan11, TokAmber11} {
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
