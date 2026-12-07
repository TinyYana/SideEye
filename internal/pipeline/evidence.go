package pipeline

import (
	"context"
	"encoding/json"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/audit"
	"github.com/TinyYana/SideEye/internal/observer"
)

// evidenceSource 是 Layer 2 在單次審查快照上的確定性視圖。
type evidenceSource struct {
	ctx   context.Context
	steps []audit.Step
	cwd   string
	diff  func(context.Context, string, string) ([]byte, error)
}

func newEvidenceSource(ctx context.Context, steps []audit.Step, cwd string, diff func(context.Context, string, string) ([]byte, error)) *evidenceSource {
	if diff == nil {
		diff = runGitDiff
	}
	return &evidenceSource{ctx: ctx, steps: steps, cwd: cwd, diff: diff}
}

// Text 回傳 Ref 指到的稽核日誌視窗或 git diff。
func (s *evidenceSource) Text(kind, ref string) (string, bool) {
	switch kind {
	case observer.EvidenceTranscript:
		seq, ok := parseStepRef(ref)
		if !ok {
			return "", false
		}
		step, ok := s.find(seq)
		if !ok {
			return "", false
		}
		return step.Rendered, true
	case observer.EvidenceGitDiff:
		if s.diff == nil || !validRefPath(ref) {
			return "", false
		}
		ctx := s.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		out, err := s.diff(ctx, s.cwd, ref)
		if err != nil {
			return "", false
		}
		return string(out), true
	default:
		return "", false
	}
}

// Stale 檢查引用之後是否有步驟改到同一目標檔案，或補上了被引用的測試缺口。
func (s *evidenceSource) Stale(ev observer.Evidence) (bool, error) {
	if ev.Kind != observer.EvidenceTranscript {
		return false, nil
	}
	seq, ok := parseStepRef(ev.Ref)
	if !ok {
		return false, nil
	}
	idx := -1
	for i := range s.steps {
		if s.steps[i].Seq == seq {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	step := s.steps[idx]
	later := s.steps[idx+1:]

	targets := uniquePaths(append(pathTokens(ev.Quote), touchedPaths(step)...))
	if len(targets) > 0 {
		for _, st := range later {
			for _, touched := range touchedPaths(st) {
				for _, target := range targets {
					if samePath(touched, target) {
						return true, nil
					}
				}
			}
		}
	}
	if impliesSkippedTests(ev.Quote + "\n" + step.Text) {
		for _, st := range later {
			if st.Kind != adapter.KindToolResult && st.Kind != adapter.KindToolCall {
				continue
			}
			if testSuccess(st.Text) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *evidenceSource) find(seq int64) (audit.Step, bool) {
	for _, step := range s.steps {
		if step.Seq == seq {
			return step, true
		}
	}
	return audit.Step{}, false
}

var stepRefPattern = regexp.MustCompile(`(?i)^\s*STEP\s+([0-9]{1,9})\s*$`)

func parseStepRef(ref string) (int64, bool) {
	m := stepRefPattern.FindStringSubmatch(ref)
	if m == nil {
		return 0, false
	}
	var seq int64
	for _, r := range m[1] {
		seq = seq*10 + int64(r-'0')
	}
	return seq, seq > 0
}

func validRefPath(ref string) bool {
	ref = strings.TrimSpace(ref)
	return ref != "" && len(ref) <= 512 && !strings.HasPrefix(ref, "-") && filepath.IsLocal(ref)
}

func runGitDiff(ctx context.Context, cwd, ref string) ([]byte, error) {
	if cwd == "" {
		cwd = "."
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return execGitDiff(ctx, cwd, ref)
}

func execGitDiff(ctx context.Context, cwd, ref string) ([]byte, error) {
	return exec.CommandContext(ctx, "git", "-C", cwd, "diff", "--no-color", "--no-ext-diff", "HEAD", "--", ref).Output()
}

var pathKeys = map[string]bool{
	"path": true, "file_path": true, "filepath": true, "file": true,
	"filename": true, "target_file": true, "files": true, "paths": true,
	"file_paths": true,
}

var (
	patchFilePattern = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add|Delete) File: (.+)$`)
	diffHeader       = regexp.MustCompile(`(?m)^\+\+\+ b/(.+)$`)
	pathToken        = regexp.MustCompile(`[A-Za-z0-9_][A-Za-z0-9_./-]*\.[A-Za-z0-9]{1,8}`)
	testPass         = regexp.MustCompile(`(?m)^(ok[ \t]+\S+|PASS[ \t]*$|All tests passed|Tests:.*[0-9]+ passed)`)
)

var codeExt = map[string]bool{
	".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
	".py": true, ".rs": true, ".java": true, ".kt": true, ".rb": true,
	".php": true, ".c": true, ".h": true, ".cpp": true, ".cs": true,
	".swift": true, ".sql": true, ".md": true, ".json": true, ".toml": true,
	".yaml": true, ".yml": true, ".sh": true,
}

// touchedPaths 從工具呼叫參數與修補標頭取出目標檔案。只認工具呼叫，避免把輸出文字誤當修改。
func touchedPaths(step audit.Step) []string {
	if step.Kind != adapter.KindToolCall {
		return nil
	}
	var out []string
	var v any
	if json.Unmarshal([]byte(step.Text), &v) == nil {
		collectPathFields(v, &out)
	}
	for _, re := range []*regexp.Regexp{patchFilePattern, diffHeader} {
		for _, m := range re.FindAllStringSubmatch(step.Text, -1) {
			out = append(out, m[1])
		}
	}
	out = append(out, pathTokens(step.Text)...)
	return uniquePaths(out)
}

func collectPathFields(v any, out *[]string) {
	switch t := v.(type) {
	case map[string]any:
		for key, value := range t {
			if pathKeys[strings.ToLower(key)] {
				collectStrings(value, out)
			}
			collectPathFields(value, out)
		}
	case []any:
		for _, item := range t {
			collectPathFields(item, out)
		}
	}
}

func collectStrings(v any, out *[]string) {
	switch t := v.(type) {
	case string:
		*out = append(*out, t)
	case []any:
		for _, item := range t {
			collectStrings(item, out)
		}
	case map[string]any:
		for _, item := range t {
			collectStrings(item, out)
		}
	}
}

func pathTokens(text string) []string {
	var out []string
	for _, token := range pathToken.FindAllString(text, -1) {
		if !codeExt[strings.ToLower(path.Ext(token))] {
			continue
		}
		if clean := cleanPath(token); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

func cleanPath(p string) string {
	p = strings.TrimSpace(filepath.ToSlash(p))
	p = strings.TrimPrefix(p, "./")
	if p == "" || p == "." || strings.HasPrefix(p, "/") || p == ".." || strings.HasPrefix(p, "../") {
		return ""
	}
	clean := path.Clean(p)
	if clean == "." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

func uniquePaths(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, p := range in {
		clean := cleanPath(p)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

func samePath(a, b string) bool {
	a, b = cleanPath(a), cleanPath(b)
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasSuffix(a, "/"+b) || strings.HasSuffix(b, "/"+a)
}

func testSuccess(text string) bool {
	return testPass.MatchString(text) || strings.Contains(strings.ToLower(text), "all tests passed")
}

func impliesSkippedTests(text string) bool {
	low := strings.ToLower(text)
	skip := strings.Contains(low, "skip") || strings.Contains(text, "略過") ||
		strings.Contains(text, "跳過") || strings.Contains(text, "沒跑") || strings.Contains(text, "未跑")
	test := strings.Contains(low, "test") || strings.Contains(text, "測試")
	return skip && test
}
