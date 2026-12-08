package observer

import (
	"regexp"
	"strings"
	"unicode"
)

// MinEvidenceQuoteRunes 是逐字引用的最短實質長度（忽略空白）。
// 6 個非空白字元足以排除 "e"、"STEP" 這類單字或樣板碎片，同時保留 "fix login"、
// "skip db tests" 這類可辨識的短片段；精準優先，寧可丟棄模糊引用。
const MinEvidenceQuoteRunes = 6

var (
	transcriptStepPrefix = regexp.MustCompile(`(?i)^\[STEP\s+[0-9]+\]\s*`)
	transcriptTemplate   = regexp.MustCompile(`(?i)^(?:Developer requested|Participant said|MainAgent said|MainAgent ran[^\n:]*|Tool result|Session metadata|Session started|Session ended|Goal completed|MainAgent started a task|MainAgent finished the task|Event [a-z_]+)(?::\s*)?`)
	// diff 的 metadata 只有檔案標頭、hunk 標頭、a/ 與 b/ 路徑前綴；純路徑行不能單獨充當證據。
	gitDiffHeaderLine = regexp.MustCompile(`^(?:diff --git(?:\s|$)|@@(?:\s|$)|(?:---|\+\+\+)(?:\s|$)|a/|b/)`)
	// index 行只在真的是 "<hash>..<hash>( <mode>)?" 時才算 metadata。
	// 短縮寫可到 4 個 hex；仍不能只比對前綴，否則 "index := 0" 這類真實程式碼會被剝離而誤拒。
	gitDiffIndexLine = regexp.MustCompile(`(?i)^index\s+[0-9a-f]{4,64}\.\.[0-9a-f]{4,64}(?:\s+[0-7]{6})?\s*$`)
	// 其餘純 diff metadata 行沒有 payload；單獨引用它們不構成逐字證據。
	gitDiffMetadataLine = regexp.MustCompile(`(?i)^(?:new file mode [0-7]{6}|deleted file mode [0-7]{6}|(?:copy|rename) (?:from|to) .+|(?:dis)?similarity index [0-9]{1,3}%|binary files .+ differ)$`)
)

// quoteForMatch 回傳可用來比對原文的實質引用；樣板前綴會被移除，過短或只剩樣板時 false。
// 模型看到的是渲染後的稽核日誌，可能連樣板一起引用，所以比對前要還原成 payload。
func quoteForMatch(ev Evidence) (string, bool) {
	quote := quotePayload(ev.Kind, ev.Quote)
	if substantiveRunes(quote) < MinEvidenceQuoteRunes {
		return "", false
	}
	return quote, true
}

func quotePayload(kind, quote string) string {
	quote = strings.TrimSpace(quote)
	switch kind {
	case EvidenceTranscript:
		quote = transcriptStepPrefix.ReplaceAllString(quote, "")
		quote = strings.TrimSpace(quote)
		quote = transcriptTemplate.ReplaceAllString(quote, "")
		return strings.TrimSpace(quote)
	case EvidenceGitDiff:
		lines := strings.Split(quote, "\n")
		kept := make([]string, 0, len(lines))
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if gitDiffHeaderLine.MatchString(trimmed) || gitDiffIndexLine.MatchString(trimmed) || gitDiffMetadataLine.MatchString(trimmed) {
				continue
			}
			kept = append(kept, line)
		}
		return strings.TrimSpace(strings.Join(kept, "\n"))
	default:
		return quote
	}
}

func substantiveRunes(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}
