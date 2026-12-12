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

func isZeroWidthRune(r rune) bool {
	if isControlRune(r) {
		return true
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return true
	}
	switch {
	case r >= 0x0300 && r <= 0x036F,
		r >= 0x1AB0 && r <= 0x1AFF,
		r >= 0x1DC0 && r <= 0x1DFF,
		r >= 0x200B && r <= 0x200F,
		r >= 0x202A && r <= 0x202E,
		r >= 0x2060 && r <= 0x206F,
		r >= 0x20D0 && r <= 0x20FF,
		r >= 0xFE00 && r <= 0xFE0F,
		r >= 0xFE20 && r <= 0xFE2F,
		r == 0xFEFF,
		r >= 0xE0100 && r <= 0xE01EF:
		return true
	}
	return false
}

func isWideRune(r rune) bool {
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
		return true
	}
	switch {
	case r >= 0x1100 && r <= 0x115F,
		r >= 0x231A && r <= 0x231B,
		r >= 0x23E9 && r <= 0x23FA,
		r >= 0x25FD && r <= 0x25FE,
		r >= 0x2614 && r <= 0x2615,
		r >= 0x2648 && r <= 0x2653,
		r == 0x267F,
		r == 0x2693,
		r == 0x26A1,
		r >= 0x26AA && r <= 0x26AB,
		r >= 0x26BD && r <= 0x26BE,
		r >= 0x26C4 && r <= 0x26C5,
		r == 0x26CE,
		r == 0x26D4,
		r == 0x26EA,
		r >= 0x26F2 && r <= 0x26F3,
		r == 0x26F5,
		r == 0x26FA,
		r == 0x26FD,
		r == 0x2705,
		r >= 0x270A && r <= 0x270B,
		r == 0x2728,
		r == 0x274C,
		r == 0x274E,
		r >= 0x2753 && r <= 0x2755,
		r == 0x2757,
		r >= 0x2795 && r <= 0x2797,
		r == 0x27B0,
		r == 0x27BF,
		r >= 0x2B1B && r <= 0x2B1C,
		r == 0x2B50,
		r == 0x2B55,
		r >= 0x2E80 && r <= 0x303E,
		r >= 0x3040 && r <= 0x33FF,
		r >= 0x3400 && r <= 0x4DBF,
		r >= 0x4E00 && r <= 0xA4CF,
		r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0xFE10 && r <= 0xFE6F,
		r >= 0xFF01 && r <= 0xFF60,
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F000 && r <= 0x1FAFF,
		r >= 0x20000 && r <= 0x2FFFD,
		r >= 0x30000 && r <= 0x3FFFD:
		return true
	}
	return false
}

// nextDisplayCluster 讀取從 start 開始的一個可見字簇（基底字元加上緊隨的零寬修飾／變體選擇器），
// 回傳下一個 rune 索引與該字簇的終端欄寬。後接 U+FE0F（VS16）的符號計為 2 欄。
func nextDisplayCluster(rs []rune, start int) (next int, width int) {
	r := rs[start]
	if isZeroWidthRune(r) {
		return start + 1, 0
	}
	w := 1
	if isWideRune(r) {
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
