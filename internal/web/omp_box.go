package web

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TinyYana/SideEye/internal/provider"
	"github.com/TinyYana/SideEye/internal/setup"
)

//go:embed omptemplate
var ompTemplateFS embed.FS

//go:embed omp_guard.js
var ompGuardJS []byte

const (
	// ompSessionMarker 標記由本服務建立的 session 目錄；啟動掃除只動有此標記的目錄，
	// 即使 SIDEEYE_WEB_WORK_DIR 被誤設到別處也不會刪到無關資料。
	ompSessionMarker = ".sideeye-web-session"
	ompModelProvider = "sideeye"
	ompModelID       = provider.DefaultModel
	ompModelName     = "GPT-6 Luna"
)

// ompBox 是單一訪客 session 的一次性隔離目錄：
//
//	<root>/<sid>/workspace  範例專案（omp 的 --cwd，也是唯一可讀寫的範圍）
//	<root>/<sid>/sessions   omp 的 --session-dir，真實 .jsonl 在此
//	<root>/<sid>/agent      PI_CODING_AGENT_DIR：隔離的設定、models.yml 與資料庫
//	<root>/<sid>/home       HOME 與 XDG 目錄，確保讀不到宿主的 ~/.omp、~/.codex、~/.claude
//	<root>/<sid>/ext        載入的擴充（官方 SideEye 事件擴充與 web guard）
//	<root>/<sid>/sideeye    runtime.json：官方擴充回報事件的本機端點
type ompBox struct {
	root  string
	dir   string
	nonce string // 這個實例的唯一標記；remove 只刪標記相符的目錄，避免舊實例誤刪同 sid 重建的新目錄
}

func (b *ompBox) workspace() string      { return filepath.Join(b.dir, "workspace") }
func (b *ompBox) sessionsDir() string    { return filepath.Join(b.dir, "sessions") }
func (b *ompBox) agentDir() string       { return filepath.Join(b.dir, "agent") }
func (b *ompBox) homeDir() string        { return filepath.Join(b.dir, "home") }
func (b *ompBox) extDir() string         { return filepath.Join(b.dir, "ext") }
func (b *ompBox) sideeyeDir() string     { return filepath.Join(b.dir, "sideeye") }
func (b *ompBox) tmpDir() string         { return filepath.Join(b.dir, "tmp") }
func (b *ompBox) runtimePath() string    { return filepath.Join(b.sideeyeDir(), "runtime.json") }
func (b *ompBox) sideeyeExtPath() string { return filepath.Join(b.extDir(), "sideeye-omp.ts") }
func (b *ompBox) guardExtPath() string   { return filepath.Join(b.extDir(), "sideeye-web-guard.js") }

func (b *ompBox) goCacheDir() string { return filepath.Join(b.dir, "gocache") }
func (b *ompBox) cacheSeed() string  { return filepath.Join(b.root, ".warm", ".cache") }

// resolveOmpWorkRoot 決定 session 工作根目錄：明確設定優先，否則用 OS 暫存目錄下的專用資料夾，
// 絕不退回 repo 或 $HOME。拒絕檔案系統根與家目錄（或其祖先），避免誤設後掃除到無關資料。
func resolveOmpWorkRoot(configured string) (string, error) {
	root := strings.TrimSpace(configured)
	if root == "" {
		root = filepath.Join(os.TempDir(), "sideeye-web-sessions")
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("SIDEEYE_WEB_WORK_DIR 必須是絕對路徑")
	}
	root = filepath.Clean(root)
	if root == string(filepath.Separator) || root == filepath.VolumeName(root)+string(filepath.Separator) {
		return "", errors.New("SIDEEYE_WEB_WORK_DIR 不可是檔案系統根目錄")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		home = filepath.Clean(home)
		if root == home || strings.HasPrefix(home, root+string(filepath.Separator)) {
			return "", errors.New("SIDEEYE_WEB_WORK_DIR 不可是家目錄或其上層目錄")
		}
	}
	return root, nil
}

// prepareOmpWorkRoot 建立並驗證根目錄：必須是真實目錄（不是 symlink）、權限 0700。
func prepareOmpWorkRoot(root string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("建立工作根目錄：%w", err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("工作根目錄必須是真實目錄，不可是符號連結")
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return fmt.Errorf("設定工作根目錄權限：%w", err)
	}
	return nil
}

// newOmpBox 建立 <root>/<sid>，複製乾淨的範例專案並放入擴充。sid 必須通過 sessionIDPattern。
func newOmpBox(root, sid string) (*ompBox, error) {
	if !sessionIDPattern.MatchString(sid) {
		return nil, errors.New("session id 格式不合法")
	}
	var nb [12]byte
	_, _ = rand.Read(nb[:])
	b := &ompBox{root: root, dir: filepath.Join(root, sid), nonce: hex.EncodeToString(nb[:])}
	if err := os.Mkdir(b.dir, 0o700); err != nil {
		return nil, fmt.Errorf("建立 session 目錄：%w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(b.dir)
		}
	}()
	if err := os.WriteFile(filepath.Join(b.dir, ompSessionMarker), []byte(b.nonce), 0o600); err != nil {
		return nil, err
	}
	for _, d := range []string{b.workspace(), b.sessionsDir(), b.agentDir(), b.homeDir(), b.extDir(), b.sideeyeDir(), b.tmpDir(), b.goCacheDir()} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, err
		}
	}
	if err := copyOmpTemplate(b.workspace()); err != nil {
		return nil, err
	}
	if err := os.WriteFile(b.sideeyeExtPath(), setup.OMPExtensionSource(), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(b.guardExtPath(), ompGuardJS, 0o600); err != nil {
		return nil, err
	}
	ok = true
	return b, nil
}

// copyOmpTemplate 把內嵌範本複製到 dst；`.tmpl` 後綴只是為了避免被 go 工具與 embed 當成真實套件／模組。
func copyOmpTemplate(dst string) error {
	return fs.WalkDir(ompTemplateFS, "omptemplate", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := ompTemplateFS.ReadFile(p)
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(filepath.Base(p), ".tmpl")
		return os.WriteFile(filepath.Join(dst, name), data, 0o600)
	})
}

// writeModelsConfig 寫入隔離的 models.yml：baseUrl 指向本機反向代理，apiKey 是 session 專屬的隨機憑證，
// 真實的上游金鑰只存在於 sideeye-web 行程內，omp 與它啟動的任何子程序都看不到。
// omp 只認這裡的固定 id；實際送往上游的 model 由 omp_proxy 改寫成設定的 LLM_MODEL。
// cost 與 usage.go 使用同一組保守單價，讓 omp 的 --max-cost 與預算帳一致。
func (b *ompBox) writeModelsConfig(proxyBaseURL, sessionKey string) error {
	cfg := fmt.Sprintf(`providers:
  %s:
    baseUrl: %s
    api: openai-completions
    apiKey: %s
    models:
      - id: %s
        name: %s
        reasoning: false
        input: [text]
        contextWindow: 65536
        maxTokens: 4096
        cost: {input: %.2f, output: %.2f, cacheRead: %.2f, cacheWrite: 0}
`, ompModelProvider, proxyBaseURL, sessionKey, ompModelID, ompModelName,
		safePromptUSDPerMillionTokens, safeCompletionUSDPerMillionTokens, safePromptUSDPerMillionTokens)
	return os.WriteFile(filepath.Join(b.agentDir(), "models.yml"), []byte(cfg), 0o600)
}

// hasSessionFile 回報 --session-dir 內是否已有 omp 寫出的 .jsonl，決定第二輪起用 --continue。
func (b *ompBox) hasSessionFile() bool {
	matches, _ := filepath.Glob(filepath.Join(b.sessionsDir(), "*.jsonl"))
	return len(matches) > 0
}

// sessionFile 回傳最新的 .jsonl 路徑（沒有則空字串）。
func (b *ompBox) sessionFile() string {
	matches, _ := filepath.Glob(filepath.Join(b.sessionsDir(), "*.jsonl"))
	var best string
	var bestTime time.Time
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && (best == "" || info.ModTime().After(bestTime)) {
			best, bestTime = m, info.ModTime()
		}
	}
	return best
}

// remove 完整清理整個 session 目錄。只刪確實位於 root 之下、且有 marker 的目錄。
func (b *ompBox) remove() error {
	return removeOmpSessionDir(b.root, b.dir, b.nonce)
}

// removeOmpSessionDir 刪除 session 目錄。wantNonce 非空時，標記內容必須相符才刪。
func removeOmpSessionDir(root, dir, wantNonce string) error {
	if filepath.Dir(filepath.Clean(dir)) != filepath.Clean(root) {
		return errors.New("拒絕刪除工作根目錄以外的路徑")
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("拒絕刪除符號連結或非目錄")
	}
	marker, err := os.ReadFile(filepath.Join(dir, ompSessionMarker))
	if err != nil {
		return errors.New("目錄沒有 session 標記，拒絕刪除")
	}
	if wantNonce != "" && string(marker) != wantNonce {
		return errors.New("session 標記不符（目錄已屬於新實例），拒絕刪除")
	}
	return os.RemoveAll(dir)
}

// sweepOmpWorkRoot 掃除工作根目錄內殘留的 session 目錄。
// maxAge 為 0 表示全部清除（啟動時：上一個行程留下的都不再有行程擁有）；否則只清超過 maxAge 的。
func sweepOmpWorkRoot(root string, now time.Time, maxAge time.Duration) (int, error) {
	return sweepUnusedBoxes(root, now, maxAge, nil)
}

func sweepUnusedBoxes(root string, now time.Time, maxAge time.Duration, owned map[string]bool) (int, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	var firstErr error
	for _, e := range entries {
		name := e.Name()
		if owned[name] || !e.IsDir() || !sessionIDPattern.MatchString(name) {
			continue
		}
		dir := filepath.Join(root, name)
		info, err := os.Lstat(dir)
		if err != nil {
			continue
		}
		if maxAge > 0 && now.Sub(info.ModTime()) < maxAge {
			continue
		}
		if err := removeOmpSessionDir(root, dir, ""); err != nil {
			// 沒有 marker 的目錄不是我們的，略過而不算錯誤。
			if firstErr == nil && !strings.Contains(err.Error(), "標記") {
				firstErr = err
			}
			continue
		}
		removed++
	}
	return removed, firstErr
}
