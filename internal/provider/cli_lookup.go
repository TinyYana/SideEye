package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// CLISearchPathEnv 供測試與隔離環境顯式覆寫 CLI 搜尋目錄清單（以作業系統路徑分隔符分隔）。
// 設定為空字串時代表不搜尋任何目錄，確保空機測試不會誤抓到宿主機既有的全域 CLI。
const CLISearchPathEnv = "SIDEEYE_CLI_SEARCH_PATH"

// LookupCLI 尋找本機 Coding Agent CLI（omp、claude、codex）。
// 雙擊 .app 或 .exe 啟動時作業系統給的 PATH 常只含系統目錄，因此找不到時會補查常見使用者安裝路徑。
func LookupCLI(name string) (string, error) {
	if override, ok := os.LookupEnv(CLISearchPathEnv); ok {
		return lookupInDirs(name, filepath.SplitList(override), runtime.GOOS, os.Getenv)
	}
	if p, err := exec.LookPath(name); err == nil && filepath.IsAbs(p) {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	return lookupInDirs(name, ExtraSearchDirs(runtime.GOOS, os.Getenv, home), runtime.GOOS, os.Getenv)
}

// ExtraSearchDirs 回傳常見使用者 CLI 安裝目錄（依優先序去重），補足雙擊圖形介面啟動時偏短的 PATH。
func ExtraSearchDirs(goos string, getenv func(string) string, home string) []string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var raw []string
	if goos == "windows" {
		if up := getenv("USERPROFILE"); up != "" {
			home = up
		}
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".cargo", "bin"),
				filepath.Join(home, "scoop", "shims"),
			)
		}
		if appData := getenv("APPDATA"); appData != "" {
			raw = append(raw, filepath.Join(appData, "npm"))
		}
		if localApp := getenv("LOCALAPPDATA"); localApp != "" {
			raw = append(raw,
				filepath.Join(localApp, "pnpm"),
				filepath.Join(localApp, "Programs", "claude"),
				filepath.Join(localApp, "SideEye", "bin"),
			)
		}
		if pf := getenv("ProgramFiles"); pf != "" {
			raw = append(raw, filepath.Join(pf, "nodejs"))
		}
	} else {
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".npm-global", "bin"),
				filepath.Join(home, ".asdf", "shims"),
				filepath.Join(home, ".local", "share", "mise", "shims"),
				filepath.Join(home, ".cargo", "bin"),
				filepath.Join(home, "bin"),
				filepath.Join(home, ".opencode", "bin"),
			)
			if goos == "darwin" {
				raw = append(raw, filepath.Join(home, "Library", "pnpm"))
			} else {
				raw = append(raw, filepath.Join(home, ".local", "share", "pnpm"))
			}
			// nvm 版本目錄：依版本名稱反序找最新
			if matches, err := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin")); err == nil && len(matches) > 0 {
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				raw = append(raw, matches...)
			}
		}
		if goos == "darwin" {
			raw = append(raw, "/opt/homebrew/bin", "/usr/local/bin")
		} else {
			raw = append(raw, "/usr/local/bin", "/usr/bin")
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, d := range raw {
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		key := clean
		if goos == "windows" {
			key = strings.ToLower(clean)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}

func lookupInDirs(name string, dirs []string, goos string, getenv func(string) string) (string, error) {
	if name == "" {
		return "", exec.ErrNotFound
	}
	exts := []string{""}
	if goos == "windows" {
		exts = windowsExts(getenv)
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, name+ext)
			info, err := os.Stat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if goos != "windows" && info.Mode().Perm()&0o111 == 0 {
				continue
			}
			return cand, nil
		}
	}
	return "", exec.ErrNotFound
}

func windowsExts(getenv func(string) string) []string {
	raw := ""
	if getenv != nil {
		raw = getenv("PATHEXT")
	}
	if strings.TrimSpace(raw) == "" {
		return []string{".exe", ".cmd", ".bat", ".com"}
	}
	var out []string
	for _, part := range strings.Split(raw, ";") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{".exe", ".cmd", ".bat", ".com"}
	}
	return out
}
