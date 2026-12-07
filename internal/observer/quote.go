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
	gitDiffTemplateLine  = regexp.MustCompile(`^(?:diff --git(?:\s|$)|index(?:\s|$)|---(?:\s|$)|\+\+\+(?:\s|$)|@@(?:\s|$))`)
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
			if gitDiffTemplateLine.MatchString(strings.TrimSpace(line)) {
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
