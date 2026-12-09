package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var (
	fakeMP4 = append([]byte("\x00\x00\x00\x18ftypmp42"), bytes.Repeat([]byte("v"), 200)...)
	fakePNG = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("p"), 64)...)
)

func newMediaServer(t *testing.T, dir string) *Server {
	t.Helper()
	srv, err := NewServer(Config{MediaDir: dir})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func writeMedia(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		data := fakePNG
		if strings.HasSuffix(n, ".mp4") {
			data = fakeMP4
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func doMedia(srv *Server, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestMediaServesWhitelistWithRangeAndTypes(t *testing.T) {
	dir := t.TempDir()
	writeMedia(t, dir, "native-plugin.mp4", "native-pet.png", "native-card.png")
	srv := newMediaServer(t, dir)

	rec := doMedia(srv, http.MethodGet, "/assets/media/native-plugin.mp4", map[string]string{"Range": "bytes=0-15"})
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", rec.Code)
	}
	if got, want := rec.Header().Get("Content-Range"), "bytes 0-15/"+itoa(len(fakeMP4)); got != want {
		t.Errorf("Content-Range = %q, want %q", got, want)
	}
	if rec.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("missing nosniff or Accept-Ranges: %v", rec.Header())
	}
	if !bytes.Equal(rec.Body.Bytes(), fakeMP4[:16]) {
		t.Errorf("range body = %q", rec.Body.Bytes())
	}

	full := doMedia(srv, http.MethodGet, "/assets/media/native-plugin.mp4", nil)
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), fakeMP4) {
		t.Errorf("full GET status = %d, len = %d", full.Code, full.Body.Len())
	}
	head := doMedia(srv, http.MethodHead, "/assets/media/native-plugin.mp4", nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Length") != itoa(len(fakeMP4)) {
		t.Errorf("HEAD status = %d, body = %d, length = %q", head.Code, head.Body.Len(), head.Header().Get("Content-Length"))
	}
	if cond := doMedia(srv, http.MethodGet, "/assets/media/native-plugin.mp4", map[string]string{"If-Modified-Since": full.Header().Get("Last-Modified")}); cond.Code != http.StatusNotModified {
		t.Errorf("If-Modified-Since status = %d, want 304", cond.Code)
	}

	for _, name := range []string{"native-pet.png", "native-card.png"} {
		rec := doMedia(srv, http.MethodGet, "/assets/media/"+name, nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), fakePNG) {
			t.Errorf("%s status = %d, type = %q", name, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := doMedia(srv, http.MethodPost, "/assets/media/native-pet.png", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestMediaRejectsTraversalOffListAndMissing(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "media")
	if err := os.Mkdir(media, 0o700); err != nil {
		t.Fatal(err)
	}
	writeMedia(t, media, "native-pet.png")
	// 目錄之外與白名單之外的檔案，內容都不得外洩
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeMedia(t, media, "native-card.png")
	if err := os.WriteFile(filepath.Join(media, "other.png"), fakePNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(media, "evil.mp4"), fakeMP4, 0o600); err != nil {
		t.Fatal(err)
	}
	// native-plugin.mp4 是指向目錄外檔案的符號連結
	if err := os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(media, "native-plugin.mp4")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	srv := newMediaServer(t, media)

	for _, target := range []string{
		"/assets/media/native-plugin.mp4", // symlink 逃逸
		"/assets/media/other.png",
		"/assets/media/evil.mp4",
		"/assets/media/native-missing.png",
		"/assets/media/",
		"/assets/media/native-pet.png/",
		"/assets/media/../secret.txt",
		"/assets/media/%2e%2e/secret.txt",
		"/assets/media/%2E%2E%2Fsecret.txt",
		"/assets/media/..%2Fsecret.txt",
		"/assets/media/sub/native-pet.png",
		"/assets/media/NATIVE-PET.PNG",
		"/assets/media/native-pet.png%00",
	} {
		rec := doMedia(srv, http.MethodGet, target, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "TOP-SECRET") {
			t.Errorf("GET %s leaked file content", target)
		}
	}
	// 同樣的白名單檔名以正常路徑仍可取得
	if rec := doMedia(srv, http.MethodGet, "/assets/media/native-pet.png", nil); rec.Code != http.StatusOK {
		t.Errorf("legit file status = %d", rec.Code)
	}

	// 非一般檔案（目錄）也一律 404
	if err := os.Remove(filepath.Join(media, "native-card.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(media, "native-card.png"), 0o700); err != nil {
		t.Fatal(err)
	}
	if rec := doMedia(srv, http.MethodGet, "/assets/media/native-card.png", nil); rec.Code != http.StatusNotFound {
		t.Errorf("directory status = %d, want 404", rec.Code)
	}

	// 未設定目錄一律 404
	unset := newMediaServer(t, "")
	for _, name := range []string{"native-plugin.mp4", "native-pet.png", "native-card.png"} {
		if rec := doMedia(unset, http.MethodGet, "/assets/media/"+name, nil); rec.Code != http.StatusNotFound {
			t.Errorf("unset dir %s = %d, want 404", name, rec.Code)
		}
	}
	// 目錄不存在也是 404，不 500
	missing := newMediaServer(t, filepath.Join(dir, "nope"))
	if rec := doMedia(missing, http.MethodGet, "/assets/media/native-pet.png", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing dir status = %d, want 404", rec.Code)
	}
}

func TestStatusReportsMediaAvailability(t *testing.T) {
	status := func(srv *Server) MediaAvailable {
		t.Helper()
		rec := doMedia(srv, http.MethodGet, "/api/status", nil)
		var body struct {
			Media *MediaAvailable `json:"media_available"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Media == nil {
			t.Fatalf("status has no media_available: %v %s", err, rec.Body.String())
		}
		return *body.Media
	}
	if got := status(newMediaServer(t, "")); got != (MediaAvailable{}) {
		t.Errorf("unset dir = %+v, want all false", got)
	}
	dir := t.TempDir()
	srv := newMediaServer(t, dir)
	if got := status(srv); got != (MediaAvailable{}) {
		t.Errorf("empty dir = %+v, want all false", got)
	}
	writeMedia(t, dir, "native-pet.png", "native-card.png")
	if got := status(srv); got != (MediaAvailable{Pet: true, Card: true}) {
		t.Errorf("screenshots only = %+v", got)
	}
	writeMedia(t, dir, "native-plugin.mp4")
	if got := status(srv); got != (MediaAvailable{Video: true, Pet: true, Card: true}) {
		t.Errorf("all three = %+v", got)
	}
	// 每次查詢實檢：檔案被移走立刻反映，不必重啟
	if err := os.Remove(filepath.Join(dir, "native-plugin.mp4")); err != nil {
		t.Fatal(err)
	}
	if got := status(srv); got.Video {
		t.Errorf("removed video still reported: %+v", got)
	}
}

func TestMediaDirConfig(t *testing.T) {
	cfg, err := ConfigFromEnv(func(k string) string {
		if k == "SIDEEYE_WEB_MEDIA_DIR" {
			return "  /var/lib/sideeye-web/media/ "
		}
		return ""
	})
	if err != nil || cfg.MediaDir != "/var/lib/sideeye-web/media/" {
		t.Fatalf("MediaDir = %q, %v", cfg.MediaDir, err)
	}
	if err := cfg.normalize(); err != nil || cfg.MediaDir != "/var/lib/sideeye-web/media" {
		t.Fatalf("normalized MediaDir = %q, %v", cfg.MediaDir, err)
	}
	rel := Config{MediaDir: "media"}
	if err := rel.normalize(); err == nil {
		t.Error("relative SIDEEYE_WEB_MEDIA_DIR must be rejected")
	}
	// 未設定不影響啟動，check-env 摘要列出狀態
	var out bytes.Buffer
	if err := CheckEnv(func(string) string { return "" }, &out); err != nil || !strings.Contains(out.String(), "media_dir=unset") {
		t.Errorf("check-env unset: %v\n%s", err, out.String())
	}
	dir := t.TempDir()
	writeMedia(t, dir, "native-pet.png")
	out.Reset()
	err = CheckEnv(func(k string) string {
		if k == "SIDEEYE_WEB_MEDIA_DIR" {
			return dir
		}
		return ""
	}, &out)
	if err != nil || !strings.Contains(out.String(), "media_dir=configured (video=false pet=true card=false)") {
		t.Errorf("check-env configured: %v\n%s", err, out.String())
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
