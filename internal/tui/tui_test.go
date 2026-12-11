package tui

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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
			if int(g) > int(r)+20 && g > 125 && b > 100 && y >= 8 && y <= 13 {
				hasMint = true
			}
			if r > 145 && g > 75 && b < 115 && int(r)-int(b) > 55 && y >= 14 && y <= 17 {
				hasAmber = true
			}
			if r > 200 && g > 165 && b > 140 && y >= 12 && y <= 20 {
				hasSkin = true
			}
			if int(b) > int(g)+8 && r > 90 && y >= 20 {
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

	// 頂部呆毛與底部坐姿鞋子錨點不可為空。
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
	if topPixels == 0 || botPixels < 4 {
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

	// 每張姿態必須在眼睛（y=13..16）或嘴巴（y=18..19）區域與 idle_open 有實質差異。
	eyeDiffMin := map[string]int{
		"idle_blink": 8,
		"side_eye":   8,
		"curious":    1,
		"smug":       8,
		"alert":      3,
	}
	for pose, minDiff := range eyeDiffMin {
		got := diffCount(idle, p.Poses[pose], 7, 13, 20, 16)
		if got < minDiff {
			t.Fatalf("%s eye region diff vs idle_open = %d, want >= %d", pose, got, minDiff)
		}
	}
	for _, pose := range []string{"talk_open", "side_eye", "curious", "smug", "alert"} {
		got := diffCount(idle, p.Poses[pose], 11, 18, 16, 19)
		if got < 1 {
			t.Fatalf("%s mouth region has no diff vs idle_open", pose)
		}
	}

	// curious 與 alert 不得保留 idle_open 的微笑弧度，且兩者皆須為與 side_eye 相同的嚴肅一字嘴（y=19 嘴部為乾淨膚色）。
	for _, pose := range []string{"curious", "alert"} {
		if diffCount(idle, p.Poses[pose], 11, 18, 16, 19) < 2 {
			t.Fatalf("%s mouth too similar to idle_open smile", pose)
		}
		if diffCount(p.Poses["side_eye"], p.Poses[pose], 11, 17, 16, 19) != 0 {
			t.Fatalf("%s must share side_eye serious straight mouth", pose)
		}
	}

	// curious 與 alert 不可 896 格完全相同：alert 應於眼部對比與右上角警示徽記做出明確區隔。
	if diffCount(p.Poses["curious"], p.Poses["alert"], 0, 0, p.Width-1, p.Height-1) < 6 {
		t.Fatalf("curious and alert must be visually distinct")
	}
	if diffCount(p.Poses["curious"], p.Poses["alert"], 7, 13, 20, 16) < 3 {
		t.Fatalf("curious and alert eye region must differ")
	}
	for _, y := range []int{3, 4, 6} {
		if got := p.Poses["alert"][y][25]; got != "#e54d2e" {
			t.Fatalf("alert badge at (25,%d) = %q, want #e54d2e", y, got)
		}
	}

	// 髮夾 '<' (21,9;20,10;21,11) 與 '>' (23,9;24,10;23,11) 須清晰且被 col 22 深髮隔開。
	for _, pt := range [][2]int{{21, 9}, {20, 10}, {21, 11}, {23, 9}, {24, 10}, {23, 11}} {
		r, g, b := parseHex(idle[pt[1]][pt[0]])
		if int(g) <= int(r)+20 || g <= 125 || b <= 100 {
			t.Fatalf("hairpin pixel (%d,%d) = %s is not mint", pt[0], pt[1], idle[pt[1]][pt[0]])
		}
	}
	for y := 9; y <= 11; y++ {
		r, g, _ := parseHex(idle[y][22])
		if int(g) > int(r)+15 {
			t.Fatalf("hairpin separator (%d,%d) = %s merged chevrons", 22, y, idle[y][22])
		}
	}

	// idle_open / talk_open / smug 臉頰（y=17, x=9..10 與 x=17..18）不得出現深色雀斑或貓鬚雜點。
	for _, pose := range []string{"idle_open", "talk_open", "smug"} {
		for _, x := range []int{9, 10, 17, 18} {
			r, g, b := parseHex(p.Poses[pose][17][x])
			lum := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
			if lum < 96 {
				t.Fatalf("%s cheek (%d,17) = %s is dark freckle noise (lum=%.1f)", pose, x, p.Poses[pose][17][x], lum)
			}
		}
	}

	// idle_blink 閉眼下方 y=16 (9,16)..(10,16) 與 (17,16)..(18,16) 須為乾淨膚色。
	blink := p.Poses["idle_blink"]
	for _, x := range []int{9, 10, 17, 18} {
		r, g, b := parseHex(blink[16][x])
		lum := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
		if lum < 120 {
			t.Fatalf("idle_blink (%d,16) = %s broke closed-eye smoothness", x, blink[16][x])
		}
	}

	// 最外圈紫黑髮絲應比內層髮色略亮，確保深色終端背景下輪廓可辨。
	edgeX := -1
	for x := 0; x < p.Width; x++ {
		if idle[10][x] != "" {
			edgeX = x
			break
		}
	}
	if edgeX < 0 || edgeX+2 >= p.Width {
		t.Fatalf("could not locate outer hair pixel on row 10")
	}
	edgeR, edgeG, edgeB := parseHex(idle[10][edgeX])
	inR, inG, inB := parseHex(idle[10][edgeX+2])
	edgeLum := 0.299*float64(edgeR) + 0.587*float64(edgeG) + 0.114*float64(edgeB)
	inLum := 0.299*float64(inR) + 0.587*float64(inG) + 0.114*float64(inB)
	if edgeLum <= inLum {
		t.Fatalf("outer hair edge lum %.1f should exceed inner hair lum %.1f", edgeLum, inLum)
	}
}

func TestDefaultTUIPackFlatPaletteDespeckleFaceMaskAndIdempotency(t *testing.T) {
	p := defaultPack(t)
	allPoses := []string{"idle_open", "idle_blink", "talk_open", "side_eye", "curious", "smug", "alert"}
	if p.Width != 28 || p.Height != 32 {
		t.Fatalf("dimensions = %dx%d, want 28x32", p.Width, p.Height)
	}
	for _, pose := range allPoses {
		grid, ok := p.Poses[pose]
		if !ok {
			t.Fatalf("missing pose %q", pose)
		}
		if len(grid) != 32 || len(grid[0]) != 28 {
			t.Fatalf("pose %q grid = %dx%d, want 28x32", pose, len(grid[0]), len(grid))
		}

		// 1. 平塗調色盤上限：常態 <= 10 色，alert <= 11 色。
		colors := make(map[string]bool)
		for y := 0; y < p.Height; y++ {
			for x := 0; x < p.Width; x++ {
				c := grid[y][x]
				if c == "" {
					continue
				}
				colors[c] = true

				// 2. 無孤立 1px 雜點（四鄰皆透明僅允許 alert 右上角驚嘆號下方獨立點 (25,6)）。
				nbr4 := 0
				for _, d := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
					nx, ny := x+d[0], y+d[1]
					if nx >= 0 && nx < p.Width && ny >= 0 && ny < p.Height && grid[ny][nx] != "" {
						nbr4++
					}
				}
				if nbr4 == 0 {
					if !(pose == "alert" && x == 25 && y == 6 && c == "#e54d2e") {
						t.Fatalf("pose %q has isolated 1px speck at (%d,%d) color=%s", pose, x, y, c)
					}
				}
			}
		}
		maxColors := 10
		if pose == "alert" {
			maxColors = 11
		}
		if len(colors) > maxColors {
			t.Fatalf("pose %q has %d unique colors, want <= %d", pose, len(colors), maxColors)
		}

		// 3. 臉部保護區（臉頰與鼻側）不得出現暗雜點。
		for _, x := range []int{9, 10, 11, 12, 16, 17, 18} {
			for _, y := range []int{17, 18, 19} {
				if (x == 9 || x == 18) && y == 19 {
					continue
				}
				r, g, b := parseHex(grid[y][x])
				lum := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
				if lum < 160 {
					t.Fatalf("pose %q face mask pixel (%d,%d) = %s has dark noise (lum=%.1f)", pose, x, y, grid[y][x], lum)
				}
			}
		}
	}

	// 4. idle_open / idle_blink 必須是乾淨 2px 小嘴（(13,19)-(14,19)），y=18 不可留有散落暗點。
	for _, pose := range []string{"idle_open", "idle_blink"} {
		for x := 12; x <= 15; x++ {
			r, g, b := parseHex(p.Poses[pose][18][x])
			if 0.299*float64(r)+0.587*float64(g)+0.114*float64(b) < 160 {
				t.Fatalf("%s (%d,18) should be clean skin above smile, got %s", pose, x, p.Poses[pose][18][x])
			}
		}
		for _, x := range []int{13, 14} {
			r, g, b := parseHex(p.Poses[pose][19][x])
			if 0.299*float64(r)+0.587*float64(g)+0.114*float64(b) >= 96 {
				t.Fatalf("%s (%d,19) should be smile pixel, got %s", pose, x, p.Poses[pose][19][x])
			}
		}
	}

	// 5. gen_tui.go 確定性與冪等檢查：於隔離暫存目錄重跑必須產出逐位元組一致的 tui.json。
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go binary not in PATH")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()
	tmpPackDir := filepath.Join(tmpDir, "assets", "characters", "default")
	if err := os.MkdirAll(tmpPackDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"idle_open.png", "idle_blink.png", "talk_open.png", "side_eye.png", "curious.png", "smug.png"} {
		rawPNG, err := os.ReadFile(filepath.Join(repoRoot, "assets", "characters", "default", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmpPackDir, name), rawPNG, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, goBin, "run", filepath.Join(repoRoot, "scripts", "gen_tui.go"))
	cmd.Dir = tmpDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go run scripts/gen_tui.go failed: %v\n%s", err, string(out))
	}
	gotBytes, err := os.ReadFile(filepath.Join(tmpPackDir, "tui.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantBytes, err := os.ReadFile(filepath.Join(repoRoot, "assets", "characters", "default", "tui.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("tui.json is not byte-for-byte identical to go run scripts/gen_tui.go (got %d bytes, want %d bytes)", len(gotBytes), len(wantBytes))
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
