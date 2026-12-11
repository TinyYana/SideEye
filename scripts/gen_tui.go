//go:build ignore

// 從 assets/characters/default 的 6 張 512x512 透明差分 PNG 產出同源 28x32（28x16 半塊）結構化字符包 tui.json。
// 先從 6 張原圖實採 10 階平塗調色盤，再經降採樣、去孤立 1px 雜點、區域多數平滑與臉部保護遮罩輸出確定性結果。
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
	"sort"
	"strings"
)

const (
	gridW    = 28
	gridH    = 32
	cropTopY = 44.0
	cropH    = 468.0
	centerX  = 256.0
	packDir  = "assets/characters/default"
	outFile  = "assets/characters/default/tui.json"
)

type rgb struct{ r, g, b uint8 }

type cell struct {
	set bool
	rgb rgb
	bk  string
}

type palette struct {
	hairDark     rgb
	hairEdge     rgb
	mint         rgb
	skin         rgb
	blush        rgb
	white        rgb
	amber        rgb
	dark         rgb
	hoodie       rgb
	hoodieShadow rgb
	alertBadge   rgb
}

type tuiPack struct {
	Schema int                   `json:"schema"`
	ID     string                `json:"id"`
	Width  int                   `json:"width"`
	Height int                   `json:"height"`
	Poses  map[string][][]string `json:"poses"`
	Moods  map[string]string     `json:"moods"`
}

var poseSources = []struct {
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

func main() {
	images := make(map[string]*image.NRGBA, len(poseSources))
	for _, src := range poseSources {
		im, err := readPNG(filepath.Join(packDir, src.file))
		if err != nil {
			fatal(err)
		}
		images[src.pose] = im
	}

	pal := samplePalette(images)

	grids := make(map[string][][]cell, len(poseSources)+1)
	for _, src := range poseSources {
		g := downsample(images[src.pose])
		despeckleAndMask(g, src.pose)
		sharpenHairpin(g)
		brightenHairOutline(g)
		applyPalette(g, pal)
		grids[src.pose] = g
	}

	// alert 姿態由同源 curious 警戒眼神搭配 side_eye 嚴肅一字嘴組成，再微調為瞳孔收小與右上角 tomato9 小警示徽記，
	// 與 curious（無徽記、大眼）做出明確區隔，且兩者皆保持嚴肅一字嘴、絕不微笑。
	alertGrid := cloneGrid(grids["curious"])
	sideGrid := grids["side_eye"]
	for y := 17; y <= 19; y++ {
		for x := 11; x <= 16; x++ {
			alertGrid[y][x] = sideGrid[y][x]
		}
	}
	sharpenAlertEyesAndBadge(alertGrid, pal)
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

// samplePalette 從 6 張原圖實採 10 階平塗調色盤（另加 alert 專用的 tomato9 #e54d2e）。
func samplePalette(images map[string]*image.NRGBA) palette {
	samples := make(map[string][]rgb)
	var hairpinMint []rgb

	for _, src := range poseSources {
		im := images[src.pose]
		for y := 0; y < 512; y++ {
			for x := 0; x < 512; x++ {
				p := im.NRGBAAt(x, y)
				if p.A < 128 {
					continue
				}
				c := rgb{p.R, p.G, p.B}
				lum := 0.299*float64(p.R) + 0.587*float64(p.G) + 0.114*float64(p.B)
				if int(p.G) > int(p.R)+20 && p.G > 125 && p.B > 100 {
					if y >= 175 && y <= 220 && x >= 330 && x <= 390 {
						hairpinMint = append(hairpinMint, c)
					} else {
						samples["mint"] = append(samples["mint"], c)
					}
					continue
				}
				inFace := x >= 160 && x <= 355 && y >= 215 && y <= 332
				if inFace {
					inMouth := x >= 234 && x <= 280 && y >= 300 && y <= 328
					inEye := x >= 168 && x <= 345 && y >= 235 && y <= 290
					if p.R > 145 && p.G > 75 && p.B < 115 && int(p.R)-int(p.B) > 55 {
						samples["amber"] = append(samples["amber"], c)
					} else if mx, mn := max(p.R, max(p.G, p.B)), min(p.R, min(p.G, p.B)); lum > 228 && mn > 205 && int(mx)-int(mn) < 30 {
						samples["white"] = append(samples["white"], c)
					} else if (inMouth && lum < 170) || (inEye && lum < 60) {
						samples["dark"] = append(samples["dark"], c)
					} else if x >= 172 && x <= 340 && y >= 286 && y <= 316 && p.R > 215 && p.G > 130 && p.G < 205 && p.B > 120 && int(p.R)-int(p.G) > 45 {
						samples["blush"] = append(samples["blush"], c)
					} else if p.R > 200 && p.G > 165 && p.B > 140 {
						samples["skin"] = append(samples["skin"], c)
					}
					continue
				}
				if lum < 80 && y < 340 {
					samples["hair_dark"] = append(samples["hair_dark"], c)
				} else if int(p.B) > int(p.G)+8 && p.R > 90 && y >= 330 {
					if lum >= 118 {
						samples["hoodie"] = append(samples["hoodie"], c)
					} else {
						samples["hoodie_shadow"] = append(samples["hoodie_shadow"], c)
					}
				}
			}
		}
	}

	hairDark := meanRGB(samples["hair_dark"])
	// 外緣紫黑髮絲提亮以維持深色終端（#111113）與網頁暗底剪影可辨度。
	hairEdge := rgb{
		r: uint8(min(255, int(hairDark.r)+36)),
		g: uint8(min(255, int(hairDark.g)+24)),
		b: uint8(min(255, int(hairDark.b)+40)),
	}
	mint := meanRGB(hairpinMint)
	if len(hairpinMint) == 0 {
		mint = meanRGB(samples["mint"])
	}
	blush := meanRGB(samples["blush"])
	if blush == (rgb{}) {
		blush = rgb{0xf4, 0xaa, 0x9c}
	}

	return palette{
		hairDark:     hairDark,
		hairEdge:     hairEdge,
		mint:         mint,
		skin:         meanRGB(samples["skin"]),
		blush:        blush,
		white:        meanRGB(samples["white"]),
		amber:        meanRGB(samples["amber"]),
		dark:         meanRGB(samples["dark"]),
		hoodie:       meanRGB(samples["hoodie"]),
		hoodieShadow: meanRGB(samples["hoodie_shadow"]),
		alertBadge:   rgb{0xe5, 0x4d, 0x2e},
	}
}

func meanRGB(pts []rgb) rgb {
	if len(pts) == 0 {
		return rgb{}
	}
	var sr, sg, sb int
	for _, p := range pts {
		sr += int(p.r)
		sg += int(p.g)
		sb += int(p.b)
	}
	n := len(pts)
	return rgb{uint8(sr / n), uint8(sg / n), uint8(sb / n)}
}

func classifyPixel(r, g, b uint8, x, y int) string {
	lum := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
	if int(g) > int(r)+20 && g > 125 && b > 100 {
		return "mint"
	}
	inFace := x >= 160 && x <= 355 && y >= 215 && y <= 332
	if inFace {
		inMouth := x >= 234 && x <= 280 && y >= 300 && y <= 328
		if r > 145 && g > 75 && b < 115 && int(r)-int(b) > 55 {
			return "amber"
		}
		maxC := max(r, max(g, b))
		minC := min(r, min(g, b))
		if lum > 228 && minC > 205 && int(maxC)-int(minC) < 30 {
			return "white"
		}
		if inMouth && lum < 175 {
			return "mouth"
		}
		if lum < 96 {
			return "dark"
		}
		// 腮紅限制在臉頰內緣，避免把側邊耳輪／髮縫皮膚誤強化成臉頰紅點。
		if x >= 172 && x <= 340 && y >= 286 && y <= 316 && r > 215 && g > 130 && g < 205 && b > 120 && int(r)-int(g) > 45 {
			return "blush"
		}
		if r > 200 && g > 165 && b > 140 {
			return "skin"
		}
	}
	// 鞋子白邊／白底（y >= 445）保留乾淨白色與紫灰陰影，讓全身坐姿小鞋子在 TUI 一眼可辨。
	if y >= 445 {
		maxC := max(r, max(g, b))
		minC := min(r, min(g, b))
		if lum > 210 && minC > 195 && int(maxC)-int(minC) < 32 {
			return "white"
		}
	}
	if lum < 80 {
		return "hair_dark"
	}
	if int(b) > int(g)+6 && r > 85 {
		return "purple"
	}
	if r > 195 && g > 155 && b > 130 {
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
			if gy <= 3 || gy >= 30 {
				thresh = 56.0
			}
			if avgA < thresh || opaque == 0 {
				continue
			}

			// Q 版全身坐姿：眼睛鎖在 gy=13..16、嘴巴鎖在 gy=18..19、帽 T 與拉鍊在 gy=20..28、鞋子在 gy=28..31。
			inEye := gx >= 7 && gx <= 20 && gy >= 13 && gy <= 16
			inMouth := gx >= 12 && gx <= 15 && gy >= 18 && gy <= 19
			hasOpenEye := float64(len(buckets["amber"]))/float64(opaque) >= 0.13 ||
				float64(len(buckets["white"]))/float64(opaque) >= 0.16

			bestBK := ""
			bestScore := -1.0
			for bk, pts := range buckets {
				frac := float64(len(pts)) / float64(opaque)
				w := 1.0
				switch bk {
				case "mint":
					if gy >= 20 && gy <= 25 && frac >= 0.12 {
						w = 4.6
					}
				case "amber":
					if inEye && frac >= 0.12 {
						w = 3.2
					}
				case "white":
					if inEye && frac >= 0.15 {
						w = 2.8
					} else if gy >= 28 && frac >= 0.24 {
						w = 2.2
					}
				case "mouth":
					minMouth := 0.10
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
					if frac >= 0.22 {
						w = 1.8
					}
				}
				sc := frac * w
				if sc > bestScore || (sc == bestScore && bk < bestBK) {
					bestScore = sc
					bestBK = bk
				}
			}

			avg := meanRGB(buckets[bestBK])
			avgLum := 0.299*float64(avg.r) + 0.587*float64(avg.g) + 0.114*float64(avg.b)

			normBK := bestBK
			switch bestBK {
			case "other":
				if gy >= 20 {
					normBK = "hoodie_shadow"
				} else {
					normBK = "skin"
				}
			case "dark":
				inEyeX := (gx >= 8 && gx <= 11) || (gx >= 16 && gx <= 19)
				isEyeLashOrPupil := inEyeX && gy >= 14 && gy <= 16
				isBrow := gy == 13 && ((gx >= 8 && gx <= 11) || (gx >= 16 && gx <= 19))
				if !isEyeLashOrPupil && !isBrow {
					normBK = "hair_dark"
				}
			case "purple":
				if gy <= 19 {
					normBK = "hair_edge"
				} else if avgLum < 124 {
					normBK = "hoodie_shadow"
				} else {
					normBK = "hoodie"
				}
			case "mouth":
				normBK = "dark"
			}

			grid[gy][gx] = cell{set: true, rgb: avg, bk: normBK}
		}
	}
	return grid
}

// despeckleAndMask 執行形態學去噪並套用臉部保護遮罩，確保腮紅柔和對稱、嘴型與閉眼乾淨俐落。
func despeckleAndMask(g [][]cell, pose string) {
	dirs := [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}

	// 1. 移除四鄰皆透明的孤立 1px 不透明雜點。
	for y := 0; y < gridH; y++ {
		for x := 0; x < gridW; x++ {
			if !g[y][x].set {
				continue
			}
			nbr4 := 0
			for _, d := range dirs {
				nx, ny := x+d[0], y+d[1]
				if nx >= 0 && nx < gridW && ny >= 0 && ny < gridH && g[ny][nx].set {
					nbr4++
				}
			}
			if nbr4 == 0 {
				g[y][x] = cell{}
			}
		}
	}

	// 2. 移除頭髮中下段（y=4..19）僅單邊相連的 1px 外突毛刺，保留頭頂呆毛（y<=3）完整。
	for y := 4; y <= 19; y++ {
		for x := 0; x < gridW; x++ {
			c := g[y][x]
			if !c.set || (c.bk != "hair_dark" && c.bk != "hair_edge") {
				continue
			}
			nbr4 := 0
			for _, d := range dirs {
				nx, ny := x+d[0], y+d[1]
				if nx >= 0 && nx < gridW && ny >= 0 && ny < gridH && g[ny][nx].set {
					nbr4++
				}
			}
			if nbr4 <= 1 {
				g[y][x] = cell{}
			}
		}
	}

	// 3. 填補輪廓內部四鄰皆不透明的 1px 透明針孔。
	for y := 1; y < gridH-1; y++ {
		for x := 1; x < gridW-1; x++ {
			if g[y][x].set {
				continue
			}
			counts := make(map[string]int)
			opaqueNbr := 0
			for _, d := range dirs {
				nc := g[y+d[1]][x+d[0]]
				if nc.set {
					opaqueNbr++
					counts[nc.bk]++
				}
			}
			if opaqueNbr == 4 {
				g[y][x] = cell{set: true, bk: topBucket(counts)}
			}
		}
	}

	// 4. 臉部保護遮罩（y=17..19, x=8..19）：清空下臉頰與鼻下殘餘暗點，重繪柔和對稱腮紅與乾淨嘴型。
	for y := 17; y <= 19; y++ {
		for x := 8; x <= 19; x++ {
			if !g[y][x].set {
				continue
			}
			if (x == 8 || x == 19) && g[y][x].bk == "hair_dark" && y != 18 {
				continue
			}
			if x >= 9 && x <= 18 || y == 18 {
				g[y][x].bk = "skin"
			}
		}
	}
	for _, x := range []int{9, 10, 17, 18} {
		if g[17][x].set && g[17][x].bk != "hair_dark" {
			g[17][x].bk = "blush"
		}
	}
	// 確保 idle_blink 閉眼眼線乾淨滑順（y=15 閉眼深線，y=16 乾淨膚色無殘留暗塊），並清除 y=14 上緣孤立雜點。
	if pose == "idle_blink" {
		for _, x := range []int{9, 10, 11, 16, 17, 18} {
			if g[14][x].set && g[14][x].bk != "hair_dark" && g[14][x].bk != "hair_edge" {
				g[14][x].bk = "skin"
			}
			if g[16][x].set {
				g[16][x].bk = "skin"
			}
		}
	}
	// 確保 side_eye / smug 上眼瞼線（y=14）乾淨平滑，不殘留 1px 鋸齒或眉角碎點。
	if pose == "side_eye" {
		for _, x := range []int{9, 10, 11, 16, 17, 18} {
			if g[14][x].set && g[14][x].bk != "hair_dark" && g[14][x].bk != "hair_edge" {
				g[14][x].bk = "skin"
			}
		}
		for _, x := range []int{9, 10, 11, 16, 17, 18} {
			g[15][x] = cell{set: true, bk: "dark"}
		}
	}
	if pose == "smug" {
		for _, x := range []int{9, 10, 11, 16, 17, 18} {
			if g[13][x].set && g[13][x].bk == "dark" {
				g[13][x].bk = "skin"
			}
			if g[14][x].set && g[14][x].bk != "hair_dark" && g[14][x].bk != "hair_edge" {
				g[14][x].bk = "skin"
			}
		}
		for _, x := range []int{9, 10, 11, 16, 17, 18} {
			g[15][x] = cell{set: true, bk: "dark"}
		}
		for _, x := range []int{16, 17, 18} {
			g[16][x] = cell{set: true, bk: "skin"}
		}
	}
	mouths := map[string][][2]int{
		"idle_open":  {{13, 19}, {14, 19}},
		"idle_blink": {{13, 19}, {14, 19}},
		"talk_open":  {{13, 18}, {14, 18}, {13, 19}, {14, 19}},
		"side_eye":   {{13, 18}, {14, 18}},
		"curious":    {{13, 18}, {14, 18}},
		"smug":       {{13, 19}, {14, 19}, {15, 18}},
	}
	for _, pt := range mouths[pose] {
		g[pt[1]][pt[0]] = cell{set: true, bk: "dark"}
	}

	// 5. 頭髮與帽 T 內部區域多數平滑（3x3 majority filter），清除孤立 1px 異色雜點，保護五官、髮夾、呆毛、拉鍊與鞋子。
	orig := cloneGrid(g)
	for y := 4; y < 29; y++ {
		for x := 0; x < gridW; x++ {
			cur := orig[y][x]
			if !cur.set || cur.bk == "mint" || cur.bk == "white" {
				continue
			}
			if x >= 8 && x <= 19 && y >= 13 && y <= 19 {
				continue
			}
			if y >= 21 && y <= 24 && x >= 12 && x <= 15 {
				continue
			}
			isHair := cur.bk == "hair_dark" || cur.bk == "hair_edge"
			isHoodie := cur.bk == "hoodie" || cur.bk == "hoodie_shadow"
			if !isHair && !isHoodie {
				continue
			}
			same4 := 0
			for _, d := range dirs {
				nx, ny := x+d[0], y+d[1]
				if nx >= 0 && nx < gridW && ny >= 0 && ny < gridH && orig[ny][nx].set && orig[ny][nx].bk == cur.bk {
					same4++
				}
			}
			counts := make(map[string]int)
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					if dx == 0 && dy == 0 {
						continue
					}
					nx, ny := x+dx, y+dy
					if nx >= 0 && nx < gridW && ny >= 0 && ny < gridH && orig[ny][nx].set {
						counts[orig[ny][nx].bk]++
					}
				}
			}
			top := topBucket(counts)
			topCnt := counts[top]
			if top == cur.bk {
				continue
			}
			sameDomain := (isHair && (top == "hair_dark" || top == "hair_edge")) ||
				(isHoodie && (top == "hoodie" || top == "hoodie_shadow"))
			if sameDomain && ((same4 == 0 && topCnt >= 4) || (same4 <= 1 && topCnt >= 5)) {
				g[y][x].bk = top
			}
		}
	}
}

func topBucket(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	best := ""
	bestN := -1
	for _, k := range keys {
		if counts[k] > bestN {
			bestN = counts[k]
			best = k
		}
	}
	return best
}

// sharpenHairpin 於 28x32 格內繪製上緣完整、中間明確分開的薄荷綠 < > 折角（對齊新全身 Q 版頭上右側髮夾）。
func sharpenHairpin(g [][]cell) {
	coords := [][2]int{
		// 左 '<'（cols 20..21）
		{21, 9}, {20, 10}, {21, 11},
		// 右 '>'（cols 23..24），中間 col 22 保持深髮隔開
		{23, 9}, {24, 10}, {23, 11},
	}
	for _, pt := range coords {
		x, y := pt[0], pt[1]
		if g[y][x].set {
			g[y][x].bk = "mint"
		}
	}
	for y := 9; y <= 11; y++ {
		if g[y][22].set {
			g[y][22].bk = "hair_dark"
		}
	}
}

// brightenHairOutline 將最外圈紫黑髮絲標記為亮化髮緣色階，維持深色終端與網頁暗底輪廓對比。
func brightenHairOutline(g [][]cell) {
	isEdge := make([][]bool, gridH)
	for y := 0; y < gridH; y++ {
		isEdge[y] = make([]bool, gridW)
	}
	dirs := [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}
	for y := 0; y < 21; y++ {
		for x := 0; x < gridW; x++ {
			c := g[y][x]
			if !c.set || (c.bk != "hair_dark" && c.bk != "hair_edge") {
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
	for y := 0; y < 21; y++ {
		for x := 0; x < gridW; x++ {
			if isEdge[y][x] {
				g[y][x].bk = "hair_edge"
			}
		}
	}
}

func applyPalette(g [][]cell, pal palette) {
	m := map[string]rgb{
		"hair_dark":     pal.hairDark,
		"hair_edge":     pal.hairEdge,
		"mint":          pal.mint,
		"skin":          pal.skin,
		"blush":         pal.blush,
		"white":         pal.white,
		"amber":         pal.amber,
		"dark":          pal.dark,
		"hoodie":        pal.hoodie,
		"hoodie_shadow": pal.hoodieShadow,
	}
	for y := 0; y < gridH; y++ {
		for x := 0; x < gridW; x++ {
			if !g[y][x].set {
				continue
			}
			c, ok := m[g[y][x].bk]
			if !ok {
				fatal(fmt.Errorf("unknown bucket %q at (%d,%d)", g[y][x].bk, x, y))
			}
			g[y][x].rgb = c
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
func sharpenAlertEyesAndBadge(g [][]cell, pal palette) {
	// 左眼 (9..11) 與右眼 (16..18) 在 y=15..16 對稱收緊瞳孔並放大眼白留空，嚴格鎖在眼眶內不溢到髮絲。
	g[15][9] = cell{set: true, rgb: pal.white, bk: "white"}
	g[15][10] = cell{set: true, rgb: pal.dark, bk: "dark"}
	g[15][11] = cell{set: true, rgb: pal.white, bk: "white"}
	g[16][9] = cell{set: true, rgb: pal.white, bk: "white"}
	g[16][10] = cell{set: true, rgb: pal.amber, bk: "amber"}
	g[16][11] = cell{set: true, rgb: pal.amber, bk: "amber"}

	g[15][16] = cell{set: true, rgb: pal.white, bk: "white"}
	g[15][17] = cell{set: true, rgb: pal.dark, bk: "dark"}
	g[15][18] = cell{set: true, rgb: pal.white, bk: "white"}
	g[16][16] = cell{set: true, rgb: pal.amber, bk: "amber"}
	g[16][17] = cell{set: true, rgb: pal.amber, bk: "amber"}
	g[16][18] = cell{set: true, rgb: pal.white, bk: "white"}
	// 頭頂右上方（與髮絲隔開透明邊）繪製極簡 3px tomato9（#e54d2e）驚嘆號徽記。
	for _, y := range []int{3, 4, 6} {
		g[y][25] = cell{set: true, rgb: pal.alertBadge, bk: "alert_badge"}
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
