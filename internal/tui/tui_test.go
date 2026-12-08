package tui

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func defaultPack(t *testing.T) *Pack {
	t.Helper()
	p, err := LoadDir(filepath.Join("..", "..", "assets", "characters", "default"))
	if err != nil {
		t.Fatalf("LoadDir default tui.json: %v", err)
	}
	return p
}

func TestDefaultTUIPackIntegrityAndPalette(t *testing.T) {
	p := defaultPack(t)
	if p.Width < 28 || p.Width > 32 || p.Height < 28 || p.Height > 32 || p.Height%2 != 0 {
		t.Fatalf("dimensions = %dx%d, want 28-32 cols x even 28-32 rows", p.Width, p.Height)
	}

	total := p.Width * p.Height
	idle := p.Poses["idle_open"]

	transparent := 0
	var hasHair, hasMint, hasAmber, hasSkin, hasHoodie bool
	for y, row := range idle {
		for _, hex := range row {
			if hex == "" {
				transparent++
				continue
			}
			r, g, b := parseHex(hex)
			lum := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
			if lum < 75 && y < 14 {
				hasHair = true
			}
			if int(g) > int(r)+20 && g > 125 && b > 100 && y >= 9 && y <= 14 {
				hasMint = true
			}
			if r > 145 && g > 75 && b < 115 && int(r)-int(b) > 55 && y >= 14 && y <= 18 {
				hasAmber = true
			}
			if r > 200 && g > 165 && b > 140 && y >= 13 && y <= 21 {
				hasSkin = true
			}
			if int(b) > int(g)+8 && r > 90 && y >= 24 {
				hasHoodie = true
			}
		}
	}

	ratio := float64(transparent) / float64(total)
	if ratio < 0.20 || ratio > 0.70 {
		t.Fatalf("transparent ratio = %.2f, want [0.20, 0.70]", ratio)
	}
	if !hasHair || !hasMint || !hasAmber || !hasSkin || !hasHoodie {
		t.Fatalf("missing character palette features: hair=%v mint=%v amber=%v skin=%v hoodie=%v",
			hasHair, hasMint, hasAmber, hasSkin, hasHoodie)
	}

	// 頂部呆毛與底部外套錨點不可為空。
	topPixels := 0
	for _, c := range idle[0] {
		if c != "" {
			topPixels++
		}
	}
	botPixels := 0
	for _, c := range idle[p.Height-1] {
		if c != "" {
			botPixels++
		}
	}
	if topPixels == 0 || botPixels < p.Width/2 {
		t.Fatalf("topPixels=%d botPixels=%d, silhouette anchor looks broken", topPixels, botPixels)
	}
}

func TestDefaultTUIPackPoseAndExpressionDifferences(t *testing.T) {
	p := defaultPack(t)
	idle := p.Poses["idle_open"]

	diffCount := func(a, b [][]string, x0, y0, x1, y1 int) int {
		n := 0
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				if a[y][x] != b[y][x] {
					n++
				}
			}
		}
		return n
	}

	// 每張姿態必須在眼睛（y=14..18）或嘴巴（y=19..20）區域與 idle_open 有實質差異。
	eyeDiffMin := map[string]int{
		"idle_blink": 8,
		"side_eye":   8,
		"curious":    1,
		"smug":       8,
		"alert":      1,
	}
	for pose, minDiff := range eyeDiffMin {
		got := diffCount(idle, p.Poses[pose], 6, 14, 21, 18)
		if got < minDiff {
			t.Fatalf("%s eye region diff vs idle_open = %d, want >= %d", pose, got, minDiff)
		}
	}
	for _, pose := range []string{"talk_open", "side_eye", "curious", "smug", "alert"} {
		got := diffCount(idle, p.Poses[pose], 11, 19, 16, 20)
		if got < 1 {
			t.Fatalf("%s mouth region has no diff vs idle_open", pose)
		}
	}

	// curious 與 alert 不得保留 idle_open 的微笑弧度（y=19 兩側高點 + y=20 嘴角），且 alert 必須為嚴肅嘴型。
	if diffCount(idle, p.Poses["alert"], 11, 19, 16, 20) < 2 {
		t.Fatalf("alert mouth too similar to idle_open smile")
	}
	if diffCount(p.Poses["side_eye"], p.Poses["alert"], 11, 19, 16, 20) != 0 {
		t.Fatalf("alert must share side_eye serious straight mouth")
	}
}

func TestRenderANSIAndMoodResolution(t *testing.T) {
	p := defaultPack(t)
	for _, pose := range RequiredPoses {
		out, err := p.RenderANSI(pose)
		if err != nil {
			t.Fatalf("RenderANSI(%s): %v", pose, err)
		}
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(lines) != p.Height/2 {
			t.Fatalf("%s ANSI lines = %d, want %d", pose, len(lines), p.Height/2)
		}
		for _, want := range []string{"\x1b[38;2;", "\x1b[48;2;", "▀", "▄", "█", "\x1b[0m"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s ANSI output missing %q", pose, want)
			}
		}
	}
	for _, mood := range RequiredMoods {
		out, err := p.RenderMoodANSI(mood)
		if err != nil || out == "" {
			t.Fatalf("RenderMoodANSI(%s) failed: %v", mood, err)
		}
	}
}

func TestParseValidationRejectsMalformedTUI(t *testing.T) {
	validRow := `["#111111","#222222","#333333","#444444","#555555","#666666","#777777","#888888"]`
	var rows []string
	for i := 0; i < 8; i++ {
		rows = append(rows, validRow)
	}
	grid := "[" + strings.Join(rows, ",") + "]"
	base := `{"schema":1,"id":"test","width":8,"height":8,"moods":{"calm":"idle_open","side_eye":"side_eye","curious":"curious","alert":"curious"},"poses":{"idle_open":` + grid + `,"idle_blink":` + grid + `,"talk_open":` + grid + `,"side_eye":` + grid + `,"curious":` + grid + `,"smug":` + grid + `}}`
	if _, err := Parse([]byte(base)); err != nil {
		t.Fatalf("valid 8x8 pack rejected: %v", err)
	}

	cases := map[string]string{
		"unknown field": strings.Replace(base, `"schema":1`, `"schema":1,"extra":true`, 1),
		"odd height":    strings.Replace(base, `"height":8`, `"height":7`, 1),
		"bad hex":       strings.Replace(base, `"#111111"`, `"red"`, 1),
		"missing pose":  strings.Replace(base, `"smug":`+grid, `"other":`+grid, 1),
	}
	for name, raw := range cases {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("case %s should have failed validation (len=%s)", name, strconv.Itoa(len(raw)))
		}
	}
}
