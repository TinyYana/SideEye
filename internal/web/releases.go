package web

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const releasesPrefix = "/releases/"

// releaseFiles 是 /releases/ 的硬編碼六檔白名單：四個壓縮包加 SHA256SUMS 與 manifest.json。
// 檔名與型別都不由請求決定；archive 為真的檔案才加 Content-Disposition: attachment。
var releaseFiles = map[string]struct {
	contentType string
	archive     bool
}{
	"sideeye-darwin-arm64.tar.gz": {"application/gzip", true},
	"sideeye-darwin-amd64.tar.gz": {"application/gzip", true},
	"sideeye-windows-amd64.zip":   {"application/zip", true},
	"sideeye-linux-amd64.tar.gz":  {"application/gzip", true},
	"SHA256SUMS":                  {"text/plain; charset=utf-8", false},
	"manifest.json":               {"application/json", false},
}

// releasePlatforms 是 /api/status 與前端共用的平台鍵與壓縮包檔名。
var releasePlatforms = []struct{ key, file string }{
	{"darwin_arm64", "sideeye-darwin-arm64.tar.gz"},
	{"darwin_amd64", "sideeye-darwin-amd64.tar.gz"},
	{"windows_amd64", "sideeye-windows-amd64.zip"},
	{"linux_amd64", "sideeye-linux-amd64.tar.gz"},
}

// ReleaseFile 是單一平台壓縮包的實檢結果。
type ReleaseFile struct {
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
}

// ReleasesAvailable 是 /api/status 的 releases_available 欄位，每次查詢都實檢檔案，不需重啟。
// Available 表示至少一個平台壓縮包在位；Platforms 只含實際存在的平台。
type ReleasesAvailable struct {
	Available bool                   `json:"available"`
	Version   string                 `json:"version,omitempty"`
	Checksums bool                   `json:"checksums"`
	Platforms map[string]ReleaseFile `json:"platforms"`
}

// openRelease 只在 SIDEEYE_WEB_RELEASES_DIR 之內開啟白名單檔名，安全模式同 openMedia：
// os.Root 擋下路徑穿越，Lstat 拒絕符號連結與非一般檔案，最後確認 Open 到的是同一個檔案。
func (s *Server) openRelease(name string) (*os.File, os.FileInfo, bool) {
	if s.cfg.ReleasesDir == "" {
		return nil, nil, false
	}
	if _, ok := releaseFiles[name]; !ok {
		return nil, nil, false
	}
	root, err := os.OpenRoot(s.cfg.ReleasesDir)
	if err != nil {
		return nil, nil, false
	}
	defer root.Close()
	lst, err := root.Lstat(name)
	if err != nil || !lst.Mode().IsRegular() {
		return nil, nil, false
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(lst, st) {
		_ = f.Close()
		return nil, nil, false
	}
	return f, st, true
}

var releaseVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)

// maxManifestBytes 限制 manifest.json 的讀取量；它只用來取版本號。
const maxManifestBytes = 64 << 10

// releaseVersion 讀 manifest.json 的 version；缺檔、過大、非法 JSON 或版本字串不合格都回空字串，不報錯。
func (s *Server) releaseVersion() string {
	f, _, ok := s.openRelease("manifest.json")
	if !ok {
		return ""
	}
	defer f.Close()
	var m struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(f, maxManifestBytes)).Decode(&m); err != nil {
		return ""
	}
	if !releaseVersionRe.MatchString(m.Version) {
		return ""
	}
	return m.Version
}

func (s *Server) releasesAvailable() ReleasesAvailable {
	out := ReleasesAvailable{Platforms: map[string]ReleaseFile{}}
	if s.cfg.ReleasesDir == "" {
		return out
	}
	for _, p := range releasePlatforms {
		if f, st, ok := s.openRelease(p.file); ok {
			_ = f.Close()
			out.Platforms[p.key] = ReleaseFile{Filename: p.file, SizeBytes: st.Size()}
		}
	}
	if f, _, ok := s.openRelease("SHA256SUMS"); ok {
		_ = f.Close()
		out.Checksums = true
	}
	out.Available = len(out.Platforms) > 0
	if out.Available {
		out.Version = s.releaseVersion()
	}
	return out
}

// releaseRoute 在 ServeMux 之前攔截 /releases/ 與兩支安裝腳本，
// 讓含 .. 的路徑直接得到 404 而不是 ServeMux 的 301 清理跳轉。
func (s *Server) releaseRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, releasesPrefix):
			s.handleRelease(w, r)
		case r.URL.Path == "/install.sh", r.URL.Path == "/install.ps1":
			s.handleInstallScript(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func (s *Server) handleRelease(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, releasesPrefix)
	f, st, ok := s.openRelease(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	// 壓縮包可能比一般回應的寫入逾時還大，只替這個 handler 放寬寫入期限
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	meta := releaseFiles[name]
	h := w.Header()
	h.Set("Content-Type", meta.contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	// 發行檔會被覆寫更新，SHA256SUMS 與壓縮包必須同時新鮮，所以每次都重新驗證
	h.Set("Cache-Control", "no-cache")
	if meta.archive {
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// installScripts 是內嵌的一鍵安裝腳本；內容型別固定為純文字，避免瀏覽器當成可執行內容。
var installScripts = map[string]string{
	"/install.sh":  "install/install.sh",
	"/install.ps1": "install/install.ps1",
}

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	f, err := s.assets.Open(installScripts[r.URL.Path])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 256<<10))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}
