package web

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	diffMaxFiles     = 64
	diffMaxFileBytes = 64 << 10
	diffMaxLines     = 600
	diffContext      = 2
	diffMaxOutput    = 6000
)

// FileDiff 是工作區單一檔案在一輪前後的實際差異（unified 風格，+/- 開頭）。
type FileDiff struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // added | modified | deleted
	Diff string `json:"diff"`
}

// snapshotWorkspace 讀取工作區內小型文字檔的內容，用來在回合前後比對。符號連結與超大檔一律略過。
func snapshotWorkspace(root string) map[string]string {
	snap := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if len(snap) >= diffMaxFiles || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > diffMaxFileBytes {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || !utf8.Valid(data) {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		snap[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return snap
}

// diffSnapshots 比對兩份快照，回傳依路徑排序的差異。
func diffSnapshots(before, after map[string]string) []FileDiff {
	paths := map[string]bool{}
	for p := range before {
		paths[p] = true
	}
	for p := range after {
		paths[p] = true
	}
	sorted := make([]string, 0, len(paths))
	for p := range paths {
		sorted = append(sorted, p)
	}
	sort.Strings(sorted)
	var out []FileDiff
	for _, p := range sorted {
		b, hadB := before[p]
		a, hadA := after[p]
		if hadB && hadA && a == b {
			continue
		}
		kind := "modified"
		switch {
		case !hadB:
			kind = "added"
		case !hadA:
			kind = "deleted"
		}
		out = append(out, FileDiff{Path: p, Kind: kind, Diff: unifiedDiff(p, b, a)})
	}
	return out
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// unifiedDiff 以 LCS 產生精簡的逐行差異；太大的檔案只給摘要，避免 O(n*m) 失控。
func unifiedDiff(path, before, after string) string {
	a, b := splitDiffLines(before), splitDiffLines(after)
	header := fmt.Sprintf("--- a/%s\n+++ b/%s\n", path, path)
	if len(a) > diffMaxLines || len(b) > diffMaxLines {
		return header + fmt.Sprintf("@@ 檔案較大，略過逐行比對（%d 行 → %d 行） @@", len(a), len(b))
	}
	// LCS 長度表。
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	type line struct {
		op   byte
		text string
	}
	var all []line
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			all = append(all, line{' ', a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			all = append(all, line{'-', a[i]})
			i++
		default:
			all = append(all, line{'+', b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		all = append(all, line{'-', a[i]})
	}
	for ; j < len(b); j++ {
		all = append(all, line{'+', b[j]})
	}
	// 只保留變更行與前後 diffContext 行上下文。
	keep := make([]bool, len(all))
	for idx, l := range all {
		if l.op == ' ' {
			continue
		}
		for k := max(0, idx-diffContext); k <= min(len(all)-1, idx+diffContext); k++ {
			keep[k] = true
		}
	}
	var sb strings.Builder
	sb.WriteString(header)
	skipped := false
	for idx, l := range all {
		if !keep[idx] {
			skipped = true
			continue
		}
		if skipped {
			sb.WriteString("@@ … @@\n")
			skipped = false
		}
		sb.WriteByte(l.op)
		sb.WriteString(l.text)
		sb.WriteByte('\n')
	}
	return clipRunes(strings.TrimRight(sb.String(), "\n"), diffMaxOutput)
}
