package tui

import (
	"strings"
)

// SanitizeTerminalText 剝除所有終端逃逸序列（CSI、OSC、DCS/SOS/PM/APC、ESC）與 C0/C1/DEL 控制字元，
// 僅保留一般可印字元與換行（\r\n 正規化為 \n，\t 轉空白，獨立 \r 剝除）。
// 所有來自模型、transcript 或外部設定的文字都必須先經過此函式，再由排版器包上受信任的 SGR 色彩碼。
func SanitizeTerminalText(s string) string {
	return sanitizeTerminal(s, false)
}

// SanitizeTerminalLine 與 SanitizeTerminalText 相同，但會把換行折疊為單一空白，供單行標題與引用使用。
func SanitizeTerminalLine(s string) string {
	return sanitizeTerminal(s, true)
}

func sanitizeTerminal(s string, singleLine bool) string {
	if s == "" {
		return ""
	}
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\x1b':
			i = skipEscapeSeq(rs, i)
		case r == 0x9b: // 8-bit CSI
			i = skipCSIBody(rs, i+1)
		case r == 0x9d || r == 0x90 || r == 0x98 || r == 0x9e || r == 0x9f: // 8-bit OSC/DCS/SOS/PM/APC
			i = skipStringSeqBody(rs, i+1, r == 0x9d)
		case r == '\r':
			if i+1 < len(rs) && rs[i+1] == '\n' {
				i++
				if singleLine {
					b.WriteByte(' ')
				} else {
					b.WriteByte('\n')
				}
			}
		case r == '\n':
			if singleLine {
				b.WriteByte(' ')
			} else {
				b.WriteByte('\n')
			}
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			// 剝除所有 C0、DEL 與 C1 控制字元（含 BEL、BS 等）
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// skipEscapeSeq 從 '\x1b' 的索引開始略過整段終端逃逸序列，回傳最後被消耗的索引。
func skipEscapeSeq(rs []rune, start int) int {
	if start+1 >= len(rs) {
		return start
	}
	next := rs[start+1]
	switch next {
	case '[': // CSI: ESC [ params intermediates final
		return skipCSIBody(rs, start+2)
	case ']': // OSC: ESC ] ... (BEL | ST)
		return skipStringSeqBody(rs, start+2, true)
	case 'P', 'X', '^', '_': // DCS, SOS, PM, APC: ESC <type> ... ST
		return skipStringSeqBody(rs, start+2, false)
	default:
		// nF 序列：ESC <0x20..0x2F>+ <0x30..0x7E>
		if next >= 0x20 && next <= 0x2f {
			j := start + 2
			for j < len(rs) && rs[j] >= 0x20 && rs[j] <= 0x2f {
				j++
			}
			if j < len(rs) && rs[j] >= 0x30 && rs[j] <= 0x7e {
				return j
			}
			return j - 1
		}
		// 兩位元組 ESC 序列（例如 ESC c、ESC 7、ESC 8、ESC ( B）
		if next >= 0x30 && next <= 0x7e {
			return start + 1
		}
		return start
	}
}

func skipCSIBody(rs []rune, i int) int {
	for i < len(rs) && rs[i] >= 0x30 && rs[i] <= 0x3f {
		i++
	}
	for i < len(rs) && rs[i] >= 0x20 && rs[i] <= 0x2f {
		i++
	}
	if i < len(rs) && rs[i] >= 0x40 && rs[i] <= 0x7e {
		return i
	}
	return i - 1
}

func skipStringSeqBody(rs []rune, i int, allowBEL bool) int {
	for i < len(rs) {
		if allowBEL && rs[i] == '\x07' {
			return i
		}
		if rs[i] == 0x9c { // 8-bit ST
			return i
		}
		if rs[i] == '\x1b' && i+1 < len(rs) && rs[i+1] == '\\' {
			return i + 1
		}
		i++
	}
	return len(rs) - 1
}

// ClipANSI 將含 SGR 色彩碼的單行字串安全裁切至可見欄寬不超過 maxW，
// 保留合法 SGR 序列、不切斷寬字元，並在有樣式或裁切時於行尾補齊 ANSI 重設碼。
func ClipANSI(s string, maxW int) string {
	if maxW <= 0 || s == "" {
		return ""
	}
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + len(ansiReset))
	w := 0
	sawSGR := false
	truncated := false

	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '\x1b' {
			if end, ok := matchSGR(rs, i); ok {
				for k := i; k <= end; k++ {
					b.WriteRune(rs[k])
				}
				sawSGR = true
				i = end
				continue
			}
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
		if w+cw > maxW {
			truncated = true
			break
		}
		for k := i; k < next; k++ {
			b.WriteRune(rs[k])
		}
		w += cw
		i = next - 1
	}
	out := b.String()
	if (sawSGR || truncated) && !strings.HasSuffix(out, ansiReset) {
		out += ansiReset
	}
	return out
}

func matchSGR(rs []rune, start int) (int, bool) {
	if start+2 >= len(rs) || rs[start] != '\x1b' || rs[start+1] != '[' {
		return start, false
	}
	j := start + 2
	for j < len(rs) && ((rs[j] >= '0' && rs[j] <= '9') || rs[j] == ';') {
		j++
	}
	if j < len(rs) && rs[j] == 'm' {
		return j, true
	}
	return start, false
}
