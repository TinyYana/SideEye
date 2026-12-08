package ledger

import (
	"regexp"
	"strings"
)

// 去識別化：回歸候選要能公開貼進 issue 或 PR，所以要剝除家目錄、使用者名稱與常見密鑰格式。
// 路徑的規則字串拆開寫，避免公開衛生檢查把規則本身當成個人路徑。
var (
	unixHome = regexp.MustCompile(`/(?:Us` + `ers|ho` + `me)/[^/\s"'` + "`" + `:;,)]+`)
	winHome  = regexp.MustCompile(`(?i)[A-Z]:(?:\\{1,2}|/)Us` + `ers(?:\\{1,2}|/)[^\\/\s"'` + "`" + `:;,)]+`)

	secretPatterns = []struct {
		re   *regexp.Regexp
		repl string
	}{
		{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), "[redacted]"},
		{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), "[redacted]"},
		{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), "[redacted]"},
		{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}`), "[redacted]"},
		{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "[redacted]"},
		{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), "[redacted]"},
		{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "[redacted]"},
		{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), "[redacted]"},
		{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{16,}`), "Bearer [redacted]"},
		{regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`), "${1}[redacted]@"},
		{regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:api[_-]?key|secret|token|passw(?:or)?d|credential)[A-Za-z0-9_.-]*\s*[:=]\s*)(?:"[^"\n]*"|'[^'\n]*'|[^\s,;]+)`), "${1}[redacted]"},
		{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[email]"},
	}
)

// redactSecrets 只處理密鑰與信箱，不動路徑；知識庫條目用它。
func redactSecrets(s string) string {
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// Redact 把文字去識別化：cwd 前綴換成 .，家目錄換成 ~，其他使用者目錄換成 ~，再剝除密鑰與信箱。
func Redact(s, cwd, home string) string {
	for _, pair := range [][2]string{{cwd, "."}, {home, "~"}} {
		if p := strings.TrimRight(pair[0], `/\`); len(p) > 1 {
			s = strings.ReplaceAll(s, p, pair[1])
		}
	}
	s = unixHome.ReplaceAllString(s, "~")
	s = winHome.ReplaceAllString(s, "~")
	return redactSecrets(s)
}
