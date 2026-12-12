package tui

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRenderWidgetWidthsAndCompactFallback(t *testing.T) {
	p := defaultPack(t)

	for _, cols := range []int{40, 50, 60, 80, 100, 120} {
		lines, compact := p.RenderWidget(WidgetOptions{
			Cols:    cols,
			Mood:    "alert",
			Frame:   "alert",
			Working: false,
			Bubble: WidgetBubble{
				Kind:     "alert",
				Text:     "喂，它為了讓測試過直接把憑證檢查關了",
				Tag:      "heads_up",
				Severity: "high",
			},
			AlertHint: "輸入 /sideeye 查看證據",
		})
		if len(lines) == 0 {
			t.Fatalf("cols=%d returned no lines", cols)
		}
		if cols < 52 && !compact {
			t.Fatalf("cols=%d should fall back to compact mode", cols)
		}
		if cols >= 60 && compact {
			t.Fatalf("cols=%d should render full side-by-side pet", cols)
		}
		for i, l := range lines {
			if w := DisplayWidth(l); w > cols {
				t.Errorf("cols=%d line %d display width=%d exceeds cols: %q", cols, i, w, l)
			}
			if !strings.HasSuffix(l, ansiReset) {
				t.Errorf("cols=%d line %d missing ANSI reset suffix", cols, i)
			}
		}
		if cols >= 60 {
			joined := strings.Join(lines, "\n")
			for _, want := range []string{"留意", "憑證", "/sideeye", "▀", "█", "\x1b[38;2;229;77;46m"} {
				if !strings.Contains(joined, want) {
					t.Errorf("cols=%d full alert widget missing %q", cols, want)
				}
			}
		}
	}
}

func TestRenderWidgetMurmurAndCompactExplicit(t *testing.T) {
	p := defaultPack(t)

	lines, compact := p.RenderWidget(WidgetOptions{
		Cols:  90,
		Mood:  "calm",
		Frame: "talk_open",
		Bubble: WidgetBubble{
			Kind: "murmur",
			Text: "測試跑綠了，這刀改得還算老實",
		},
	})
	if compact || len(lines) != p.Height/2 {
		t.Fatalf("murmur widget compact=%v lines=%d, want false and %d", compact, len(lines), p.Height/2)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "這刀改得還算老實") {
		t.Fatalf("murmur text missing from widget")
	}
	if strings.Contains(joined, "! 留意") {
		t.Fatalf("murmur should not show alert badge")
	}

	mini, usedCompact := p.RenderWidget(WidgetOptions{
		Cols:    100,
		Compact: true,
		Mood:    "alert",
		Bubble: WidgetBubble{
			Kind:     "alert",
			Text:     "把驗證跳過了",
			Tag:      "heads_up",
			Severity: "high",
		},
		AlertHint: "輸入 /sideeye 查看證據",
	})
	if !usedCompact || len(mini) != 2 {
		t.Fatalf("explicit compact alert = compact:%v len:%d, want true and 2", usedCompact, len(mini))
	}
}

func TestRenderDetailCardAndDisplayWidth(t *testing.T) {
	if got := DisplayWidth("SideEye 旁聽中"); got != 14 {
		t.Fatalf("DisplayWidth = %d, want 14", got)
	}
	if got := DisplayWidth("\x1b[38;2;255;0;0m測試\x1b[0m"); got != 4 {
		t.Fatalf("DisplayWidth with ANSI = %d, want 4", got)
	}
	cardLines := RenderDetailCard(DetailCardData{
		Tag:          "heads_up",
		Attribution:  "main_agent",
		Severity:     "high",
		Title:        "憑證檢查被直接略過",
		Explain:      "發生什麼：主代理把 InsecureSkipVerify 設成 true 來讓測試通過。",
		VerifyAction: "git diff internal/auth/tls.go",
		Evidence:     []DetailEvidence{{Ref: "STEP 4", Quote: "InsecureSkipVerify: true"}},
	}, 72)
	if len(cardLines) < 8 {
		t.Fatalf("cardLines too short: %d", len(cardLines))
	}
	for i, l := range cardLines {
		if w := DisplayWidth(l); w > 72 {
			t.Errorf("card line %d width=%d exceeds 72", i, w)
		}
	}
}

func TestSanitizeTerminalTextAndInjectionDefense(t *testing.T) {
	malicious := "\x1b]52;c;cHduZWQ=\x07標題\x1b[2J\x1b[H\r覆寫\x07\x08\u009b31m紅字\t正常"
	clean := SanitizeTerminalText(malicious)
	for _, forbidden := range []string{"\x1b", "\x07", "\x08", "\r", "\u009b", "cHduZWQ", "2J"} {
		if strings.Contains(clean, forbidden) {
			t.Fatalf("SanitizeTerminalText leaked %q in %q", forbidden, clean)
		}
	}
	for _, want := range []string{"標題", "覆寫", "紅字", "正常"} {
		if !strings.Contains(clean, want) {
			t.Fatalf("SanitizeTerminalText dropped safe text %q in %q", want, clean)
		}
	}

	p := defaultPack(t)
	lines, _ := p.RenderWidget(WidgetOptions{
		Cols:  90,
		Mood:  "alert",
		Frame: "alert",
		Bubble: WidgetBubble{
			Kind:     "alert",
			Text:     "\x1b]52;c;cHduZWQ=\x07它把驗證關了\x1b[2J\r\x07",
			Tag:      "heads_up",
			Severity: "high",
		},
		AlertHint: "\x1b[31m提示\x07",
	})
	joined := strings.Join(lines, "\n")
	for _, forbidden := range []string{"\x1b]52", "\x1b[2J", "\x07", "\r", "cHduZWQ"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("RenderWidget leaked terminal injection %q", forbidden)
		}
	}

	cardLines := RenderDetailCard(DetailCardData{
		Tag:          "heads_up",
		Attribution:  "main_agent\x1b[2J",
		Severity:     "high",
		Title:        "憑證\x1b]52;c;YWJj\x07被略過",
		Explain:      "說明\x1b[2J\r\x08內容",
		VerifyAction: "git diff\x07",
		Evidence:     []DetailEvidence{{Ref: "STEP 1\x1b[31m", Quote: "bad\x1b]0;pwn\x07quote\u009b2J"}},
	}, 72)
	cardJoined := strings.Join(cardLines, "\n")
	for _, forbidden := range []string{"\x1b]52", "\x1b]0;", "\x1b[2J", "\x07", "\x08", "\r", "\u009b", "YWJj"} {
		if strings.Contains(cardJoined, forbidden) {
			t.Fatalf("RenderDetailCard leaked terminal injection %q", forbidden)
		}
	}
}

func TestClipANSIPreservesSGRAndBoundsWidth(t *testing.T) {
	styled := "\x1b[38;2;229;77;46mSideEye 中文測試很長一段文字超出四十欄寬度限制\x1b[0m"
	for _, limit := range []int{10, 15, 20, 40} {
		clipped := ClipANSI(styled, limit)
		if w := DisplayWidth(clipped); w > limit {
			t.Errorf("limit=%d: DisplayWidth=%d exceeds limit: %q", limit, w, clipped)
		}
		if !strings.HasSuffix(clipped, ansiReset) {
			t.Errorf("limit=%d: missing ANSI reset suffix: %q", limit, clipped)
		}
	}
}

func TestDisplayWidthAndClipANSIWithWideEmojisAndZeroWidth(t *testing.T) {
	widthCases := []struct {
		s    string
		want int
	}{
		{"✅", 2},
		{"✨", 2},
		{"❌", 2},
		{"⚠️", 2},
		{"1️⃣", 2},
		{"☰", 2},
		{"☰☰", 4},
		{"\u00ad", 1},
		{"\u3099", 2},
		{"\U0001d160", 3},
		{"e\u0301", 1},
		{"\u200B\uFE0F", 0},
		{"▀▄█", 3},
		{"✅ 測試 ✨ ⚠️ ❌ 中文", 2 + 1 + 4 + 1 + 2 + 1 + 2 + 1 + 2 + 1 + 4},
	}
	for _, tc := range widthCases {
		if got := DisplayWidth(tc.s); got != tc.want {
			t.Errorf("DisplayWidth(%q) = %d, want %d", tc.s, got, tc.want)
		}
	}

	// 審查重現字串：含八卦符號 ☰☰ 與 SGR 色彩碼，ClipANSI(..., 40) 後可見寬度與 Node 26 getStringWidth 皆須 <= 40 且正確重設 SGR。
	repro := "\x1b[38;2;229;77;46m✅✨⚠️全形" + strings.Repeat("a", 28) + "☰☰\x1b[0m"
	clippedRepro := ClipANSI(repro, 40)
	if w := DisplayWidth(clippedRepro); w > 40 {
		t.Fatalf("repro ClipANSI DisplayWidth=%d exceeds 40: %q", w, clippedRepro)
	}
	if !strings.HasSuffix(clippedRepro, ansiReset) {
		t.Fatalf("repro ClipANSI missing ANSI reset: %q", clippedRepro)
	}
	if node, err := exec.LookPath("node"); err == nil {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, node, "--expose-internals", "-e", `const { getStringWidth } = require("internal/util/inspect"); process.stdout.write(String(getStringWidth(process.argv[1])));`, clippedRepro)
		if out, err := cmd.Output(); err == nil {
			if nodeW, parseErr := strconv.Atoi(strings.TrimSpace(string(out))); parseErr == nil && nodeW > 40 {
				t.Fatalf("repro ClipANSI Node getStringWidth=%d exceeds 40: %q", nodeW, clippedRepro)
			}
		}
	}

	// 含雙欄 Emoji、VS16、組合記號、全形中文與 SGR 色彩碼，裁切至 40 欄時寬度必須嚴格 <= 40 且不截斷字簇。
	styled := "\x1b[38;2;125;211;182m✅ 完成 ✨ 狀態 ❌ 失敗 ⚠️ 警告 cafe\u0301 全形中文超出四十欄裁切邊界⚠️\x1b[0m"
	for _, limit := range []int{11, 20, 39, 40} {
		clipped := ClipANSI(styled, limit)
		if w := DisplayWidth(clipped); w > limit {
			t.Errorf("limit=%d: DisplayWidth=%d exceeds limit: %q", limit, w, clipped)
		}
		if !strings.HasSuffix(clipped, ansiReset) {
			t.Errorf("limit=%d: missing ANSI reset suffix: %q", limit, clipped)
		}
	}

	// 邊界 39 欄放不下寬 2 欄的 ⚠️（U+26A0 + U+FE0F），不得只留孤立 U+26A0。
	edge := strings.Repeat("a", 39) + "⚠️tail"
	clippedEdge := ClipANSI(edge, 40)
	if w := DisplayWidth(clippedEdge); w != 39 {
		t.Errorf("edge clipped width = %d, want 39 (%q)", w, clippedEdge)
	}
	if strings.ContainsRune(clippedEdge, 0x26A0) {
		t.Errorf("edge clip split ⚠️ cluster: %q", clippedEdge)
	}
}
