//go:build ignore

// 從 assets/characters/default 的 6 張 512x512 透明差分 PNG 產出同源 28x32（28x16 半塊）結構化字符包 tui.json。
// 用法：go run scripts/gen_tui.go
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
)

const (
	gridW    = 28
	gridH    = 32
	cropTopY = 66.0
	cropH    = 446.0
	centerX  = 256.5
	packDir  = "assets/characters/default"
	outFile  = "assets/characters/default/tui.json"
)

type rgb struct{ r, g, b uint8 }

type cell struct {
	set bool
	rgb rgb
	bk  string
}

type tuiPack struct {
	Schema int                   `json:"schema"`
	ID     string                `json:"id"`
	Width  int                   `json:"width"`
	Height int                   `json:"height"`
	Poses  map[string][][]string `json:"poses"`
	Moods  map[string]string     `json:"moods"`
}

func main() {
	sources := []struct {
		pose string
		file string
	}{
		{"idle_open", "idle_open.png"},
		{"idle_blink", "idle_blink.png"},
		{"talk_open", "talk_open.png"},
		{"side_eye", "side_eye.png"},
		{"curious", "curious.png"},
		{"smug", "smug.png"},
	}

	grids := make(map[string][][]cell, len(sources)+1)
	for _, src := range sources {
		im, err := readPNG(filepath.Join(packDir, src.file))
		if err != nil {
			fatal(err)
		}
		g := downsample(im)
		sharpenHairpin(im, g)
		brightenHairOutline(g)
		grids[src.pose] = g
	}

	// alert 姿態由同源 curious 警戒眼神搭配 side_eye 嚴肅一字嘴組成，再微調為瞳孔收小與右上角 tomato9 小警示徽記，
	// 與 curious（無徽記、圓潤大眼）做出明確區隔，且兩者皆保持嚴肅一字嘴、絕不微笑。
	sideGrid := grids["side_eye"]
	curiousGrid := grids["curious"]
	for y := 18; y <= 20; y++ {
		for x := 11; x <= 16; x++ {
			curiousGrid[y][x] = sideGrid[y][x]
		}
	}
	alertGrid := cloneGrid(curiousGrid)
	sharpenAlertEyesAndBadge(alertGrid)
	grids["alert"] = alertGrid

	poses := make(map[string][][]string, len(grids))
	for name, g := range grids {
		rows := make([][]string, gridH)
		for y := 0; y < gridH; y++ {
			row := make([]string, gridW)
			for x := 0; x < gridW; x++ {
				if g[y][x].set {
					c := g[y][x].rgb
					row[x] = fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b)
				}
			}
			rows[y] = row
		}
		poses[name] = rows
	}

	pack := tuiPack{
		Schema: 1,
		ID:     "default",
		Width:  gridW,
		Height: gridH,
		Poses:  poses,
		Moods: map[string]string{
			"calm":     "idle_open",
			"side_eye": "side_eye",
			"curious":  "curious",
			"alert":    "alert",
			"blink":    "idle_blink",
			"sleep":    "idle_blink",
			"talk":     "talk_open",
			"smug":     "smug",
		},
	}

	raw, err := marshalCompactRows(pack)
	if err != nil {
		fatal(err)
	}
	if err := os.WriteFile(outFile, raw, 0o644); err != nil {
		fatal(err)
	}
	fmt.Printf("generated %s (%d bytes, %dx%d)\n", outFile, len(raw), gridW, gridH)
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "gen_tui: %v\n", err)
	os.Exit(1)
}

func readPNG(path string) (*image.NRGBA, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	nrgba, ok := im.(*image.NRGBA)
	if !ok {
		return nil, fmt.Errorf("%s: expected *image.NRGBA, got %T", path, im)
	}
	if nrgba.Bounds().Dx() != 512 || nrgba.Bounds().Dy() != 512 {
		return nil, fmt.Errorf("%s: expected 512x512, got %v", path, nrgba.Bounds())
	}
	return nrgba, nil
}

func classifyPixel(r, g, b uint8, x, y int) string {
	lum := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
	if int(g) > int(r)+20 && g > 125 && b > 100 {
		return "mint"
	}
	inFace := x >= 145 && x <= 369 && y >= 260 && y <= 360
	if inFace {
		inMouth := x >= 234 && x <= 280 && y >= 334 && y <= 355
		if r > 145 && g > 75 && b < 115 && int(r)-int(b) > 55 {
			return "amber"
		}
		maxC := max(r, max(g, b))
		minC := min(r, min(g, b))
		if lum > 228 && minC > 205 && int(maxC)-int(minC) < 30 {
			return "white"
		}
		if inMouth && lum < 170 {
			return "mouth"
		}
		if lum < 96 {
			return "dark"
		}
		// 腮紅限制在臉頰內緣，避免把側邊耳輪／髮縫皮膚誤強化成臉頰紅點。
		if x >= 175 && x <= 345 && y >= 315 && y <= 345 && r > 215 && g > 130 && g < 205 && b > 120 && int(r)-int(g) > 45 {
			return "blush"
		}
		if r > 200 && g > 165 && b > 140 {
			return "skin"
		}
	}
	if lum < 80 {
		return "hair_dark"
	}
	if int(b) > int(g)+8 && r > 90 {
		return "purple"
	}
	if r > 200 && g > 165 && b > 140 {
		return "skin"
	}
	return "other"
}

func downsample(im *image.NRGBA) [][]cell {
	scale := cropH / float64(gridH)
	x0 := centerX - (float64(gridW)/2.0)*scale
	y0 := cropTopY

	grid := make([][]cell, gridH)
	for gy := 0; gy < gridH; gy++ {
		grid[gy] = make([]cell, gridW)
		for gx := 0; gx < gridW; gx++ {
			sx0 := max(0, int(round(x0+float64(gx)*scale)))
			sy0 := max(0, int(round(y0+float64(gy)*scale)))
			sx1 := min(512, max(sx0+1, int(round(x0+float64(gx+1)*scale))))
			sy1 := min(512, max(sy0+1, int(round(y0+float64(gy+1)*scale))))

			buckets := make(map[string][]rgb)
			total := 0
			alphas := 0
			opaque := 0
			for y := sy0; y < sy1; y++ {
				for x := sx0; x < sx1; x++ {
					p := im.NRGBAAt(x, y)
					total++
					alphas += int(p.A)
					if p.A >= 128 {
						opaque++
						bk := classifyPixel(p.R, p.G, p.B, x, y)
						buckets[bk] = append(buckets[bk], rgb{p.R, p.G, p.B})
					}
				}
			}

			avgA := float64(alphas) / float64(total)
			thresh := 112.0
			if gy <= 4 {
				thresh = 56.0
			}
			if avgA < thresh || opaque == 0 {
				continue
			}

			// 眼睛判定嚴格鎖在 gy=14..17，避免下睫毛邊緣落入 gy=18 臉頰造成雀斑／貓鬚錯覺。
			inEye := gx >= 7 && gx <= 20 && gy >= 14 && gy <= 17
			inMouth := gx >= 12 && gx <= 15 && gy >= 19 && gy <= 20
			hasOpenEye := float64(len(buckets["amber"]))/float64(opaque) >= 0.13 ||
				float64(len(buckets["white"]))/float64(opaque) >= 0.16

			bestBK := ""
			bestScore := -1.0
			for bk, pts := range buckets {
				frac := float64(len(pts)) / float64(opaque)
				w := 1.0
				switch bk {
				case "mint":
					// 髮夾（gy=10..12）後續由 sharpenHairpin 統一成清晰 <>，這裡保留外套抽繩薄荷色。
					if gy >= 25 && frac >= 0.14 {
						w = 4.2
					}
				case "amber":
					if frac >= 0.13 {
						w = 3.1
					}
				case "white":
					if frac >= 0.16 {
						w = 2.7
					}
				case "mouth":
					// gy=19 用 0.095 保留一字嘴與微笑兩端，gy=20 用 0.12 收順成細緻弧線避免 2x2 暗塊。
					minMouth := 0.12
					if gy == 19 {
						minMouth = 0.095
					}
					if inMouth && frac >= minMouth {
						w = 12.0
					}
				case "dark":
					if inEye && !hasOpenEye && frac >= 0.14 {
						w = 9.0
					} else if inEye && frac >= 0.24 {
						w = 2.1
					}
				case "blush":
					if frac >= 0.24 {
						w = 1.8
					}
				}
				sc := frac * w
				if sc > bestScore {
					bestScore = sc
					bestBK = bk
				}
			}
			pts := buckets[bestBK]
			var sr, sg, sb int
			for _, p := range pts {
				sr += int(p.r)
				sg += int(p.g)
				sb += int(p.b)
			}
			n := len(pts)
			grid[gy][gx] = cell{
				set: true,
				rgb: rgb{uint8(sr / n), uint8(sg / n), uint8(sb / n)},
				bk:  bestBK,
			}
		}
	}
	return grid
}

// sharpenHairpin 從原圖髮夾區域取樣真實薄荷色票，並於 28x32 格內繪製上緣完整、中間明確分開的 < > 折角。
func sharpenHairpin(im *image.NRGBA, g [][]cell) {
	var sr, sg, sb, n int
	for y := 205; y <= 245; y++ {
		for x := 340; x <= 395; x++ {
			p := im.NRGBAAt(x, y)
			if p.A >= 128 && int(p.G) > int(p.R)+25 && p.G > 130 && p.B > 100 {
				sr += int(p.R)
				sg += int(p.G)
				sb += int(p.B)
				n++
			}
		}
	}
	if n == 0 {
		return
	}
	mint := rgb{uint8(sr / n), uint8(sg / n), uint8(sb / n)}
	coords := [][2]int{
		// 左 '<'（cols 20..21）
		{21, 10}, {20, 11}, {21, 12},
		// 右 '>'（cols 23..24），中間 col 22 保持深髮隔開
		{23, 10}, {24, 11}, {23, 12},
	}
	for _, pt := range coords {
		x, y := pt[0], pt[1]
		if g[y][x].set {
			g[y][x].rgb = mint
			g[y][x].bk = "mint"
		}
	}
}

// brightenHairOutline 僅對最外圈紫黑髮絲像素微調提亮約 8–12% 明度，維持深色終端背景（#111113）輪廓對比。
func brightenHairOutline(g [][]cell) {
	isEdge := make([][]bool, gridH)
	for y := 0; y < gridH; y++ {
		isEdge[y] = make([]bool, gridW)
	}
	dirs := [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}
	for y := 0; y < 23; y++ {
		for x := 0; x < gridW; x++ {
			c := g[y][x]
			if !c.set || (c.bk != "hair_dark" && c.bk != "dark" && c.bk != "purple") {
				continue
			}
			for _, d := range dirs {
				nx, ny := x+d[0], y+d[1]
				if nx < 0 || nx >= gridW || ny < 0 || ny >= gridH || !g[ny][nx].set {
					isEdge[y][x] = true
					break
				}
			}
		}
	}
	for y := 0; y < 23; y++ {
		for x := 0; x < gridW; x++ {
			if !isEdge[y][x] {
				continue
			}
			c := g[y][x].rgb
			g[y][x].rgb = rgb{
				r: uint8(min(255, int(c.r)+24)),
				g: uint8(min(255, int(c.g)+16)),
				b: uint8(min(255, int(c.b)+28)),
			}
		}
	}
}

func cloneGrid(src [][]cell) [][]cell {
	out := make([][]cell, len(src))
	for i := range src {
		out[i] = append([]cell(nil), src[i]...)
	}
	return out
}

// sharpenAlertEyesAndBadge 讓 alert（Lv.3）呈現警覺聚焦眼神（收小瞳孔對比＋清晰眼白）與頭頂右上角語意色小驚嘆號（#e54d2e）。
func sharpenAlertEyesAndBadge(g [][]cell) {
	// 從同源眼睛取出真實眼白（col 8）與深瞳色（col 9），凝聚成對稱聚焦瞳孔＋清晰眼白對比。
	eyeWhite := g[17][8].rgb
	pupil := g[16][9].rgb
	// 左眼 (8..11) 與右眼 (16..19) 對稱收緊瞳孔並放大眼白留空：W W # A 與 W # A W。
	g[16][8] = cell{set: true, rgb: eyeWhite, bk: "white"}
	g[16][9] = cell{set: true, rgb: eyeWhite, bk: "white"}
	g[16][10] = cell{set: true, rgb: pupil, bk: "dark"}
	g[16][16] = cell{set: true, rgb: eyeWhite, bk: "white"}
	g[16][17] = cell{set: true, rgb: pupil, bk: "dark"}
	g[16][19] = cell{set: true, rgb: eyeWhite, bk: "white"}
	// 頭頂右上方（與髮絲隔開 3 格透明邊）繪製極簡 3px tomato9（#e54d2e）驚嘆號徽記。
	badge := rgb{0xe5, 0x4d, 0x2e}
	for _, y := range []int{3, 4, 6} {
		g[y][25] = cell{set: true, rgb: badge, bk: "alert_badge"}
	}
}

func round(v float64) float64 {
	if v < 0 {
		return v - 0.5
	}
	return v + 0.5
}

func marshalCompactRows(p tuiPack) ([]byte, error) {
	var b strings.Builder
	b.WriteString("{\n")
	b.WriteString(fmt.Sprintf("  \"schema\": %d,\n", p.Schema))
	b.WriteString(fmt.Sprintf("  \"id\": %q,\n", p.ID))
	b.WriteString(fmt.Sprintf("  \"width\": %d,\n", p.Width))
	b.WriteString(fmt.Sprintf("  \"height\": %d,\n", p.Height))

	moodsJSON, err := json.Marshal(p.Moods)
	if err != nil {
		return nil, err
	}
	b.WriteString("  \"moods\": ")
	b.Write(moodsJSON)
	b.WriteString(",\n")

	order := []string{"idle_open", "idle_blink", "talk_open", "side_eye", "curious", "smug", "alert"}
	b.WriteString("  \"poses\": {\n")
	for pi, name := range order {
		rows := p.Poses[name]
		b.WriteString(fmt.Sprintf("    %q: [\n", name))
		for ri, row := range rows {
			rj, err := json.Marshal(row)
			if err != nil {
				return nil, err
			}
			b.WriteString("      ")
			b.Write(rj)
			if ri < len(rows)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString("    ]")
		if pi < len(order)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("  }\n}\n")
	return []byte(b.String()), nil
}
