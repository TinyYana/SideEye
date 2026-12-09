package web

import (
	"net/http"
	"os"
	"strings"
	"time"
)

const mediaPrefix = "/assets/media/"

// mediaFiles 是實機影片與截圖的硬編碼白名單，檔名與型別都不由請求決定。
var mediaFiles = map[string]string{
	"native-plugin.mp4": "video/mp4",
	"native-pet.png":    "image/png",
	"native-card.png":   "image/png",
}

// MediaAvailable 是 /api/status 的 media_available 欄位，每次查詢都實檢檔案，不需重啟。
type MediaAvailable struct {
	Video bool `json:"video"`
	Pet   bool `json:"pet"`
	Card  bool `json:"card"`
}

// openMedia 只在 SIDEEYE_WEB_MEDIA_DIR 之內開啟白名單檔名：
// os.Root 擋下路徑穿越與逃出根目錄的符號連結，Lstat 再拒絕根目錄內的符號連結，最後確認是同一個一般檔案。
func (s *Server) openMedia(name string) (*os.File, os.FileInfo, bool) {
	if s.cfg.MediaDir == "" {
		return nil, nil, false
	}
	if _, ok := mediaFiles[name]; !ok {
		return nil, nil, false
	}
	root, err := os.OpenRoot(s.cfg.MediaDir)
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

func (s *Server) mediaAvailable() MediaAvailable {
	has := func(name string) bool {
		f, _, ok := s.openMedia(name)
		if ok {
			_ = f.Close()
		}
		return ok
	}
	return MediaAvailable{Video: has("native-plugin.mp4"), Pet: has("native-pet.png"), Card: has("native-card.png")}
}

// mediaRoute 在 ServeMux 之前攔截 /assets/media/，讓含 .. 的路徑也直接得到 404 而不是 ServeMux 的 301 清理跳轉。
func (s *Server) mediaRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, mediaPrefix) {
			s.handleMedia(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, mediaPrefix)
	f, st, ok := s.openMedia(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	// 影片可能比一般回應的寫入逾時還久，ServeContent 之外只替這個 handler 放寬寫入期限
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	h := w.Header()
	h.Set("Content-Type", mediaFiles[name])
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "public, max-age=300")
	http.ServeContent(w, r, name, st.ModTime(), f)
}
