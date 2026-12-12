package tui

import (
	"fmt"
	"strings"
	"unicode"
)

// WidgetBubble 描述要並排顯示在桌寵旁邊的氣泡內容。
type WidgetBubble struct {
	Kind     string // ""、"notice"、"murmur" 或 "alert"
	Text     string
	Tag      string // "you_should_know" 或 "heads_up"
	Severity string // "low"、"medium" 或 "high"
}

// WidgetOptions 控制終端桌寵並排版面的尺寸、姿態與提示文案。
type WidgetOptions struct {
	Cols      int          // 終端可用欄寬（預設 80）
	Compact   bool         // true 時輸出 1–2 行精簡狀態條
	Mood      string       // calm / side_eye / curious / alert
	Frame     string       // 姿態鍵名，例如 idle_open、idle_blink、talk_open、side_eye、curious、alert
	Working   bool         // 宿主 agent 回合進行中
	Bubble    WidgetBubble // 當前氣泡（Kind 為空表示無氣泡）
	AlertHint string       // 告警氣泡底部提示，例如「輸入 /sideeye 查看證據」
}

// DetailCardData 是終端展開的完整證據卡資料。
type DetailCardData struct {
	Tag          string
	Attribution  string
	Severity     string
	Title        string
	Explain      string
	VerifyAction string
	Evidence     []DetailEvidence
}

// DetailEvidence 是一筆逐字證據。
type DetailEvidence struct {
	Ref   string
	Quote string
}

const (
	ansiReset     = "\x1b[0m"
	ansiBold      = "\x1b[1m"
	ansiDim       = "\x1b[2m"
	ansiTomato    = "\x1b[38;2;229;77;46m"
	ansiAmber     = "\x1b[38;2;245;165;36m"
	ansiCyan      = "\x1b[38;2;56;189;248m"
	ansiMint      = "\x1b[38;2;125;211;182m"
	ansiSlate     = "\x1b[38;2;148;163;184m"
	ansiSlateDark = "\x1b[38;2;100;116;139m"
	ansiInk       = "\x1b[38;2;241;245;249m"
	ansiSoftInk   = "\x1b[38;2;203;213;225m"
)

// RenderWidget 將半塊字符桌寵與左側氣泡／狀態列橫向並排靠右對齊，或在空間不足／精簡模式自動降級成 1–2 行狀態條。
// 回傳的每一行顯示寬度皆保證不超過 cols，且行尾一律重設 ANSI 樣式。
func (p *Pack) RenderWidget(opts WidgetOptions) (lines []string, usedCompact bool) {
	cols := opts.Cols
	if cols <= 0 {
		cols = 80
	}
	frame := p.resolveFrame(opts.Frame, opts.Mood)
	petLines, petW := p.trimmedPoseLines(frame)

	if opts.Compact || cols < petW+6 || len(petLines) == 0 {
		return renderCompactWidget(cols, opts), true
	}

	// 計算左側氣泡或狀態標籤區塊。
	gap := 2
	availLeft := cols - petW - gap - 1 // 保留右側 1 欄餘白
	var leftLines []string
	var leftW int
	var leftTop int

	if opts.Bubble.Kind != "" && strings.TrimSpace(SanitizeTerminalText(opts.Bubble.Text)) != "" {
		if availLeft < 24 {
			return renderCompactWidget(cols, opts), true
		}
		boxMaxW := min(48, availLeft)
		leftLines, leftW = buildBubbleBox(opts.Bubble, opts.AlertHint, boxMaxW)
		// 氣泡垂直置中對齊角色頭肩區（約第 4–12 列），讓視覺焦點落在角色臉旁。
		leftTop = max(1, (len(petLines)-len(leftLines))/2-1)
		if leftTop+len(leftLines) > len(petLines) {
			leftTop = max(0, len(petLines)-len(leftLines))
		}
	} else if availLeft >= 18 {
		tagLine, tagW := standbyTag(opts.Working, opts.Mood)
		if tagW <= availLeft {
			leftLines = []string{tagLine}
			leftW = tagW
			leftTop = max(0, len(petLines)-3)
		}
	}

	totalW := petW
	if leftW > 0 {
		totalW = leftW + gap + petW
	}
	rightPad := 1
	if cols-totalW < rightPad {
		rightPad = 0
	}
	leadSpaces := max(0, cols-totalW-rightPad)
	lead := strings.Repeat(" ", leadSpaces)
	emptyLeft := strings.Repeat(" ", leftW)
	sep := strings.Repeat(" ", gap)
	tailRow := leftTop + len(leftLines)/2
	if len(leftLines) >= 3 {
		tailRow = leftTop + min(len(leftLines)-2, max(1, len(leftLines)/2))
	}

	out := make([]string, len(petLines))
	for i, petRow := range petLines {
		var sb strings.Builder
		sb.WriteString(lead)
		if leftW > 0 {
			li := i - leftTop
			if li >= 0 && li < len(leftLines) {
				sb.WriteString(leftLines[li])
				if opts.Bubble.Kind != "" && i == tailRow {
					sb.WriteString(bubbleBorderColor(opts.Bubble))
					sb.WriteString("▸")
					sb.WriteString(ansiReset)
					sb.WriteString(strings.Repeat(" ", max(0, gap-1)))
				} else {
					sb.WriteString(sep)
				}
			} else {
				sb.WriteString(emptyLeft)
				sb.WriteString(sep)
			}
		}
		sb.WriteString(petRow)
		sb.WriteString(ansiReset)
		out[i] = sb.String()
	}
	return out, false
}

func (p *Pack) resolveFrame(frame, mood string) string {
	if frame != "" {
		if _, ok := p.Poses[frame]; ok {
			return frame
		}
	}
	if mood != "" {
		if resolved, err := p.ResolveMood(mood); err == nil {
			return resolved
		}
	}
	return "idle_open"
}

// trimmedPoseLines 依全姿態共用水平邊界裁掉左右全空欄，確保各姿態寬度一致且切換表情不左右跳動。
func (p *Pack) trimmedPoseLines(pose string) ([]string, int) {
	rows, err := p.HalfBlockRows(pose)
	if err != nil || len(rows) == 0 {
		return nil, 0
	}
	minX, maxX := p.Width, -1
	for _, grid := range p.Poses {
		for _, row := range grid {
			for x, c := range row {
				if c != "" {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
				}
			}
		}
	}
	if minX > maxX {
		minX, maxX = 0, p.Width-1
	}
	w := maxX - minX + 1
	out := make([]string, len(rows))
	for r, row := range rows {
		var b strings.Builder
		curFG, curBG := "", ""
		for x := minX; x <= maxX; x++ {
			cell := row[x]
			if cell.FG == "" && cell.BG == "" {
				if curFG != "" || curBG != "" {
					b.WriteString(ansiReset)
					curFG, curBG = "", ""
				}
				b.WriteRune(' ')
				continue
			}
			if cell.FG != curFG {
				red, g, bl := parseHex(cell.FG)
				fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm", red, g, bl)
				curFG = cell.FG
			}
			if cell.BG != curBG {
				if cell.BG == "" {
					b.WriteString("\x1b[49m")
				} else {
					red, g, bl := parseHex(cell.BG)
					fmt.Fprintf(&b, "\x1b[48;2;%d;%d;%dm", red, g, bl)
				}
				curBG = cell.BG
			}
			b.WriteRune(cell.Glyph)
		}
		if curFG != "" || curBG != "" {
			b.WriteString(ansiReset)
		}
		out[r] = b.String()
	}
	return out, w
}

func bubbleBorderColor(b WidgetBubble) string {
	switch b.Kind {
	case "alert":
		switch {
		case b.Severity == "high":
			return ansiTomato
		case b.Tag == "you_should_know":
			return ansiCyan
		default:
			return ansiAmber
		}
	case "notice":
		return ansiCyan
	default:
		return ansiMint
	}
}

func alertBadge(b WidgetBubble) string {
	switch {
	case b.Severity == "high":
		return "! 留意"
	case b.Tag == "you_should_know":
		return "◆ 該知道"
	default:
		return "! 留意"
	}
}

func buildBubbleBox(b WidgetBubble, hint string, maxBoxW int) ([]string, int) {
	border := bubbleBorderColor(b)
	innerMax := max(12, maxBoxW-4) // 2 邊框 + 2 內距
	cleanText := strings.TrimSpace(SanitizeTerminalText(b.Text))
	bodyLines := wrapText(cleanText, innerMax)
	if len(bodyLines) == 0 {
		bodyLines = []string{""}
	}
	if len(bodyLines) > 5 {
		bodyLines = append(bodyLines[:4], truncateWidth(bodyLines[4], max(4, innerMax-1))+"…")
	}

	var hintLines []string
	cleanHint := strings.TrimSpace(SanitizeTerminalText(hint))
	if b.Kind == "alert" && cleanHint != "" {
		hintLines = wrapText(cleanHint, innerMax)
		if len(hintLines) > 2 {
			hintLines = hintLines[:2]
		}
	}

	// 計算實際最窄但舒服的氣泡內寬。
	contentW := 0
	for _, l := range bodyLines {
		if w := DisplayWidth(l); w > contentW {
			contentW = w
		}
	}
	for _, l := range hintLines {
		if w := DisplayWidth(l); w > contentW {
			contentW = w
		}
	}
	headerLabel := ""
	if b.Kind == "alert" {
		headerLabel = alertBadge(b)
		if w := DisplayWidth(headerLabel) + 4; w > contentW {
			contentW = w
		}
	}
	innerW := min(innerMax, max(16, contentW))
	boxW := innerW + 4

	var out []string
	if headerLabel != "" {
		labelSpan := " " + headerLabel + " "
		dashes := max(1, innerW+2-1-DisplayWidth(labelSpan))
		out = append(out, border+"╭─"+ansiBold+labelSpan+ansiReset+border+strings.Repeat("─", dashes)+"╮"+ansiReset)
	} else {
		out = append(out, border+"╭"+strings.Repeat("─", innerW+2)+"╮"+ansiReset)
	}

	textStyle := ansiInk
	if b.Kind == "alert" {
		textStyle = ansiBold + ansiInk
	}
	for _, l := range bodyLines {
		pad := max(0, innerW-DisplayWidth(l))
		out = append(out, border+"│ "+ansiReset+textStyle+l+ansiReset+strings.Repeat(" ", pad)+border+" │"+ansiReset)
	}
	if len(hintLines) > 0 {
		out = append(out, border+"├"+strings.Repeat("─", innerW+2)+"┤"+ansiReset)
		for _, l := range hintLines {
			pad := max(0, innerW-DisplayWidth(l))
			out = append(out, border+"│ "+ansiReset+ansiSlate+l+ansiReset+strings.Repeat(" ", pad)+border+" │"+ansiReset)
		}
	}
	out = append(out, border+"╰"+strings.Repeat("─", innerW+2)+"╯"+ansiReset)
	return out, boxW
}

func standbyTag(working bool, mood string) (string, int) {
	switch {
	case working || mood == "side_eye":
		txt := "SideEye 旁聽中…"
		return ansiMint + "● " + ansiReset + ansiSlate + txt + ansiReset, 2 + DisplayWidth(txt)
	default:
		txt := "SideEye 待命"
		return ansiSlateDark + "○ " + txt + ansiReset, 2 + DisplayWidth(txt)
	}
}

func renderCompactWidget(cols int, opts WidgetOptions) []string {
	face := "(◉_◉)"
	faceColor := ansiMint
	switch {
	case opts.Bubble.Kind == "alert":
		face = "(!_!)"
		faceColor = bubbleBorderColor(opts.Bubble)
	case opts.Working || opts.Mood == "side_eye":
		face = "(¬_¬)"
		faceColor = ansiCyan
	case opts.Frame == "idle_blink":
		face = "(-_-)"
		faceColor = ansiSlate
	}

	prefixPlain := "SideEye " + face + " "
	prefixW := DisplayWidth(prefixPlain)
	avail := max(8, cols-prefixW-1)

	msg := "待命中，有偷懶會提醒"
	msgStyle := ansiSlate
	if opts.Working && opts.Bubble.Kind == "" {
		msg = "旁聽回合中…"
		msgStyle = ansiSoftInk
	}
	cleanBubble := strings.TrimSpace(SanitizeTerminalLine(opts.Bubble.Text))
	if opts.Bubble.Kind != "" && cleanBubble != "" {
		msg = cleanBubble
		if opts.Bubble.Kind == "alert" {
			msg = alertBadge(opts.Bubble) + " " + msg
			msgStyle = ansiBold + ansiInk
		} else {
			msgStyle = ansiInk
		}
	}
	line1 := ClipANSI(ansiSlateDark+"SideEye "+ansiReset+faceColor+face+ansiReset+" "+msgStyle+truncateWidth(msg, avail)+ansiReset, cols)
	cleanHint := strings.TrimSpace(SanitizeTerminalLine(opts.AlertHint))
	if opts.Bubble.Kind == "alert" && cleanHint != "" {
		hint := truncateWidth(cleanHint, max(8, cols-2))
		line2 := ClipANSI("  "+ansiSlate+hint+ansiReset, cols)
		return []string{line1, line2}
	}
	return []string{line1}
}

// RenderDetailCard 將訊號證據渲染為終端圓角盒線卡片，供 sideeye tui 展開檢視使用。
func RenderDetailCard(data DetailCardData, cols int) []string {
	if cols < 28 {
		cols = 28
	}
	cardW := min(cols-2, 78)
	innerW := cardW - 4
	border := bubbleBorderColor(WidgetBubble{Kind: "alert", Tag: data.Tag, Severity: data.Severity})
	badge := alertBadge(WidgetBubble{Kind: "alert", Tag: data.Tag, Severity: data.Severity})
	attr := attributionLabel(data.Attribution)

	var out []string
	head := " " + badge + " "
	if attr != "" {
		head += ansiReset + ansiSlate + attr + " "
	}
	headW := DisplayWidth(head)
	dashes := max(1, innerW+2-1-headW)
	out = append(out, border+"╭─"+ansiBold+head+ansiReset+border+strings.Repeat("─", dashes)+"╮"+ansiReset)

	writeRow := func(style, text string) {
		pad := max(0, innerW-DisplayWidth(text))
		out = append(out, border+"│ "+ansiReset+style+text+ansiReset+strings.Repeat(" ", pad)+border+" │"+ansiReset)
	}
	writeBlank := func() {
		out = append(out, border+"│ "+strings.Repeat(" ", innerW)+" │"+ansiReset)
	}

	for _, l := range wrapText(strings.TrimSpace(SanitizeTerminalText(data.Title)), innerW) {
		writeRow(ansiBold+ansiInk, l)
	}
	if exp := strings.TrimSpace(SanitizeTerminalText(data.Explain)); exp != "" {
		writeBlank()
		for _, l := range wrapText(exp, innerW) {
			writeRow(ansiSoftInk, l)
		}
	}
	if v := strings.TrimSpace(SanitizeTerminalText(data.VerifyAction)); v != "" {
		writeBlank()
		writeRow(ansiCyan+ansiBold, "怎麼查證")
		for _, l := range wrapText(v, innerW) {
			writeRow(ansiInk, l)
		}
	}
	if len(data.Evidence) > 0 {
		writeBlank()
		writeRow(ansiSlate+ansiBold, "逐字證據")
		for _, ev := range data.Evidence {
			ref := strings.TrimSpace(SanitizeTerminalLine(ev.Ref))
			if ref != "" {
				writeRow(ansiMint, "  ["+truncateWidth(ref, max(4, innerW-4))+"]")
			}
			for _, l := range wrapText(strings.TrimSpace(SanitizeTerminalText(ev.Quote)), max(8, innerW-4)) {
				writeRow(ansiSoftInk, "  "+l)
			}
		}
	}
	out = append(out, border+"├"+strings.Repeat("─", innerW+2)+"┤"+ansiReset)
	footer := "[1/a] 歸檔   [2/i] 忽略   [3/k] 原本就知道   [4/f] 誤報   [Enter] 收合"
	for _, l := range wrapText(footer, innerW) {
		writeRow(ansiSlate, l)
	}
	out = append(out, border+"╰"+strings.Repeat("─", innerW+2)+"╯"+ansiReset)
	return out
}

func attributionLabel(attr string) string {
	switch attr {
	case "user":
		return "使用者決定"
	case "main_agent":
		return "主 Agent 決定"
	case "shared":
		return "雙方共同決定"
	default:
		return strings.TrimSpace(SanitizeTerminalLine(attr))
	}
}

// DisplayWidth 計算字串在終端中的可見欄寬（略過 ANSI 逃逸序列，寬字元與 Emoji 計 2 欄，零寬修飾字元計 0 欄）。
func DisplayWidth(s string) int {
	rs := []rune(s)
	w := 0
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '\x1b' {
			i = skipEscapeSeq(rs, i)
			continue
		}
		if r == 0x9b {
			i = skipCSIBody(rs, i+1)
			continue
		}
		if r == 0x9d || r == 0x90 || r == 0x98 || r == 0x9e || r == 0x9f {
			i = skipStringSeqBody(rs, i+1, r == 0x9d)
			continue
		}
		if isControlRune(r) {
			continue
		}
		next, cw := nextDisplayCluster(rs, i)
		w += cw
		i = next - 1
	}
	return w
}

func isControlRune(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

// wideRuneRanges 依 Node 26 getStringWidth 全 Unicode（0x0020..0x10FFFF）校準後的 2 欄碼位區間（已排序供二分搜尋）。
var wideRuneRanges = [][2]rune{
	{0x1100, 0x115f}, {0x231a, 0x231b}, {0x2329, 0x232a}, {0x23e9, 0x23ec},
	{0x23f0, 0x23f0}, {0x23f3, 0x23f3}, {0x25fd, 0x25fe}, {0x2614, 0x2615},
	{0x2630, 0x2637}, {0x2648, 0x2653}, {0x267f, 0x267f}, {0x268a, 0x268f},
	{0x2693, 0x2693}, {0x26a1, 0x26a1}, {0x26aa, 0x26ab}, {0x26bd, 0x26be},
	{0x26c4, 0x26c5}, {0x26ce, 0x26ce}, {0x26d4, 0x26d4}, {0x26ea, 0x26ea},
	{0x26f2, 0x26f3}, {0x26f5, 0x26f5}, {0x26fa, 0x26fa}, {0x26fd, 0x26fd},
	{0x2705, 0x2705}, {0x270a, 0x270b}, {0x2728, 0x2728}, {0x274c, 0x274c},
	{0x274e, 0x274e}, {0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797},
	{0x27b0, 0x27b0}, {0x27bf, 0x27bf}, {0x2b1b, 0x2b1c}, {0x2b50, 0x2b50},
	{0x2b55, 0x2b55}, {0x2e80, 0x2e99}, {0x2e9b, 0x2ef3}, {0x2f00, 0x2fd5},
	{0x2ff0, 0x303e}, {0x3041, 0x3096}, {0x3099, 0x30ff}, {0x3105, 0x312f},
	{0x3131, 0x318e}, {0x3190, 0x31e5}, {0x31ef, 0x321e}, {0x3220, 0x3247},
	{0x3250, 0xa48c}, {0xa490, 0xa4c6}, {0xa960, 0xa97c}, {0xac00, 0xd7a3},
	{0xf900, 0xfaff}, {0xfe10, 0xfe19}, {0xfe30, 0xfe52}, {0xfe54, 0xfe66},
	{0xfe68, 0xfe6b}, {0xff01, 0xff60}, {0xffe0, 0xffe6}, {0x16fe0, 0x16fe4},
	{0x16ff0, 0x16ff6}, {0x17000, 0x18cd5}, {0x18cff, 0x18d1e}, {0x18d80, 0x18df2},
	{0x1aff0, 0x1aff3}, {0x1aff5, 0x1affb}, {0x1affd, 0x1affe}, {0x1b000, 0x1b122},
	{0x1b132, 0x1b132}, {0x1b150, 0x1b152}, {0x1b155, 0x1b155}, {0x1b164, 0x1b167},
	{0x1b170, 0x1b2fb}, {0x1d15e, 0x1d15f}, {0x1d1bb, 0x1d1bc}, {0x1d300, 0x1d356},
	{0x1d360, 0x1d376}, {0x1f004, 0x1f004}, {0x1f0cf, 0x1f0cf}, {0x1f18e, 0x1f18e},
	{0x1f191, 0x1f19a}, {0x1f1e6, 0x1f202}, {0x1f210, 0x1f23b}, {0x1f240, 0x1f248},
	{0x1f250, 0x1f251}, {0x1f260, 0x1f265}, {0x1f300, 0x1f320}, {0x1f32d, 0x1f335},
	{0x1f337, 0x1f37c}, {0x1f37e, 0x1f393}, {0x1f3a0, 0x1f3ca}, {0x1f3cf, 0x1f3d3},
	{0x1f3e0, 0x1f3f0}, {0x1f3f4, 0x1f3f4}, {0x1f3f8, 0x1f43e}, {0x1f440, 0x1f440},
	{0x1f442, 0x1f4fc}, {0x1f4ff, 0x1f53d}, {0x1f54b, 0x1f54e}, {0x1f550, 0x1f567},
	{0x1f57a, 0x1f57a}, {0x1f595, 0x1f596}, {0x1f5a4, 0x1f5a4}, {0x1f5fb, 0x1f64f},
	{0x1f680, 0x1f6c5}, {0x1f6cc, 0x1f6cc}, {0x1f6d0, 0x1f6d2}, {0x1f6d5, 0x1f6d8},
	{0x1f6dc, 0x1f6df}, {0x1f6eb, 0x1f6ec}, {0x1f6f4, 0x1f6fc}, {0x1f7e0, 0x1f7eb},
	{0x1f7f0, 0x1f7f0}, {0x1f90c, 0x1f93a}, {0x1f93c, 0x1f945}, {0x1f947, 0x1f9ff},
	{0x1fa70, 0x1fa7c}, {0x1fa80, 0x1fa8a}, {0x1fa8e, 0x1fac6}, {0x1fac8, 0x1fac8},
	{0x1facd, 0x1fadc}, {0x1fadf, 0x1faea}, {0x1faef, 0x1faf8}, {0x20000, 0x2fffd},
	{0x30000, 0x3fffd},
}

func isZeroWidthRune(r rune) bool {
	if isControlRune(r) {
		return true
	}
	// 與 Node 26 getStringWidth 對齊：這些 Mn/Cf 碼位在終端計為 1 或 2 欄，不得吞成零寬。
	if r == 0x00ad || (r >= 0x302a && r <= 0x302d) || (r >= 0x3099 && r <= 0x309a) || r == 0x16fe4 {
		return false
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r)
}

func isTripleWidthRune(r rune) bool {
	return (r >= 0x1d160 && r <= 0x1d164) || (r >= 0x1d1bd && r <= 0x1d1c0)
}

func isWideRune(r rune) bool {
	if r < 0x1100 || r > 0x3fffd {
		return false
	}
	lo, hi := 0, len(wideRuneRanges)-1
	for lo <= hi {
		mid := int(uint(lo+hi) >> 1)
		rng := wideRuneRanges[mid]
		if r < rng[0] {
			hi = mid - 1
		} else if r > rng[1] {
			lo = mid + 1
		} else {
			return true
		}
	}
	return false
}

// nextDisplayCluster 讀取從 start 開始的一個可見字簇（基底字元加上緊隨的零寬修飾／變體選擇器），
// 回傳下一個 rune 索引與該字簇的終端欄寬。後接 U+FE0F（VS16）的符號採保守 2 欄。
func nextDisplayCluster(rs []rune, start int) (next int, width int) {
	r := rs[start]
	if isZeroWidthRune(r) {
		return start + 1, 0
	}
	w := 1
	switch {
	case isTripleWidthRune(r):
		w = 3
	case isWideRune(r):
		w = 2
	}
	j := start + 1
	for j < len(rs) && !isControlRune(rs[j]) && isZeroWidthRune(rs[j]) {
		if rs[j] == 0xFE0F && w == 1 {
			w = 2
		}
		j++
	}
	return j, w
}

func wrapText(s string, maxW int) []string {
	if maxW <= 0 {
		return nil
	}
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		rs := []rune(para)
		var cur strings.Builder
		curW := 0
		for i := 0; i < len(rs); {
			if isControlRune(rs[i]) {
				i++
				continue
			}
			next, cw := nextDisplayCluster(rs, i)
			if curW+cw > maxW && curW > 0 {
				out = append(out, strings.TrimRight(cur.String(), " "))
				cur.Reset()
				curW = 0
				if next == i+1 && rs[i] == ' ' {
					i = next
					continue
				}
			}
			for k := i; k < next; k++ {
				cur.WriteRune(rs[k])
			}
			curW += cw
			i = next
		}
		if cur.Len() > 0 {
			out = append(out, strings.TrimRight(cur.String(), " "))
		}
	}
	return out
}

func truncateWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if DisplayWidth(s) <= maxW {
		return s
	}
	if maxW == 1 {
		return "…"
	}
	rs := []rune(s)
	var b strings.Builder
	w := 0
	for i := 0; i < len(rs); {
		if isControlRune(rs[i]) {
			i++
			continue
		}
		next, cw := nextDisplayCluster(rs, i)
		if w+cw > maxW-1 {
			break
		}
		for k := i; k < next; k++ {
			b.WriteRune(rs[k])
		}
		w += cw
		i = next
	}
	b.WriteRune('…')
	return b.String()
}
