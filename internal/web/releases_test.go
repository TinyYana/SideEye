package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var releaseArchives = []string{
	"sideeye-darwin-arm64.tar.gz",
	"sideeye-darwin-amd64.tar.gz",
	"sideeye-windows-amd64.zip",
	"sideeye-linux-amd64.tar.gz",
}

func releaseBody(name string) []byte {
	return append([]byte("BODY:"+name+":"), bytes.Repeat([]byte("r"), 100)...)
}

func writeReleases(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		data := releaseBody(n)
		if n == "manifest.json" {
			data = []byte(`{"version":"v1.2.3","commit":"abc","files":[]}`)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func newReleasesServer(t *testing.T, dir string) *Server {
	t.Helper()
	srv, err := NewServer(Config{ReleasesDir: dir})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func TestReleasesServeWhitelistWithRangeAndHeaders(t *testing.T) {
	dir := t.TempDir()
	all := append([]string{"SHA256SUMS", "manifest.json"}, releaseArchives...)
	writeReleases(t, dir, all...)
	srv := newReleasesServer(t, dir)

	wantType := map[string]string{
		"sideeye-darwin-arm64.tar.gz": "application/gzip",
		"sideeye-darwin-amd64.tar.gz": "application/gzip",
		"sideeye-linux-amd64.tar.gz":  "application/gzip",
		"sideeye-windows-amd64.zip":   "application/zip",
		"SHA256SUMS":                  "text/plain; charset=utf-8",
		"manifest.json":               "application/json",
	}
	for _, name := range all {
		rec := doMedia(srv, http.MethodGet, "/releases/"+name, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", name, rec.Code)
		}
		body, _ := os.ReadFile(filepath.Join(dir, name))
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Errorf("GET %s body mismatch", name)
		}
		if got := rec.Header().Get("Content-Type"); got != wantType[name] {
			t.Errorf("%s Content-Type = %q, want %q", name, got, wantType[name])
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s missing nosniff", name)
		}
		disp := rec.Header().Get("Content-Disposition")
		isArchive := strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".zip")
		if isArchive && disp != `attachment; filename="`+name+`"` {
			t.Errorf("%s Content-Disposition = %q", name, disp)
		}
		if !isArchive && disp != "" {
			t.Errorf("%s should not be an attachment, got %q", name, disp)
		}
		head := doMedia(srv, http.MethodHead, "/releases/"+name, nil)
		if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Length") != itoa(len(body)) {
			t.Errorf("HEAD %s = %d body %d length %q", name, head.Code, head.Body.Len(), head.Header().Get("Content-Length"))
		}
	}

	name := "sideeye-linux-amd64.tar.gz"
	body := releaseBody(name)
	rec := doMedia(srv, http.MethodGet, "/releases/"+name, map[string]string{"Range": "bytes=5-14"})
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", rec.Code)
	}
	if got, want := rec.Header().Get("Content-Range"), "bytes 5-14/"+itoa(len(body)); got != want {
		t.Errorf("Content-Range = %q, want %q", got, want)
	}
	if !bytes.Equal(rec.Body.Bytes(), body[5:15]) || rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("range body = %q, Accept-Ranges = %q", rec.Body.Bytes(), rec.Header().Get("Accept-Ranges"))
	}
	if rec := doMedia(srv, http.MethodPost, "/releases/"+name, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}

func TestReleasesRejectTraversalOffListSymlinkAndUnset(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "releases")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeReleases(t, dir, "SHA256SUMS", "sideeye-linux-amd64.tar.gz")
	if err := os.WriteFile(filepath.Join(base, "secret.txt"), []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"other.tar.gz", "install.sh", "SHA256SUMS.sig", "manifest.json.bak"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("OFFLIST"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "secret.txt"), filepath.Join(dir, "sideeye-darwin-arm64.tar.gz")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// 目錄內的符號連結（指向另一個白名單檔）同樣拒絕
	if err := os.Symlink("SHA256SUMS", filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	// 白名單檔名是目錄
	if err := os.Mkdir(filepath.Join(dir, "sideeye-windows-amd64.zip"), 0o700); err != nil {
		t.Fatal(err)
	}
	srv := newReleasesServer(t, dir)

	for _, target := range []string{
		"/releases/sideeye-darwin-arm64.tar.gz", // symlink 逃逸
		"/releases/manifest.json",               // symlink 到白名單檔
		"/releases/sideeye-windows-amd64.zip",   // 目錄
		"/releases/sideeye-darwin-amd64.tar.gz", // 白名單內但不存在
		"/releases/other.tar.gz",
		"/releases/install.sh",
		"/releases/SHA256SUMS.sig",
		"/releases/manifest.json.bak",
		"/releases/",
		"/releases/SHA256SUMS/",
		"/releases/../secret.txt",
		"/releases/%2e%2e/secret.txt",
		"/releases/%2E%2E%2Fsecret.txt",
		"/releases/..%2Fsecret.txt",
		"/releases/sub/SHA256SUMS",
		"/releases/%2fSHA256SUMS",
		"/releases/sha256sums",
		"/releases/SHA256SUMS%00",
		"/releases/../install.sh",
	} {
		rec := doMedia(srv, http.MethodGet, target, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "TOP-SECRET") || strings.Contains(rec.Body.String(), "OFFLIST") {
			t.Errorf("GET %s leaked file content", target)
		}
	}
	if rec := doMedia(srv, http.MethodGet, "/releases/SHA256SUMS", nil); rec.Code != http.StatusOK {
		t.Errorf("legit file status = %d", rec.Code)
	}

	// 未設定、目錄不存在都是 404，不 500
	for _, s := range []*Server{newReleasesServer(t, ""), newReleasesServer(t, filepath.Join(base, "nope"))} {
		for _, name := range []string{"SHA256SUMS", "manifest.json", releaseArchives[0]} {
			if rec := doMedia(s, http.MethodGet, "/releases/"+name, nil); rec.Code != http.StatusNotFound {
				t.Errorf("unset or missing dir %s = %d, want 404", name, rec.Code)
			}
		}
	}
}

func TestStatusReportsReleasesAvailability(t *testing.T) {
	status := func(srv *Server) ReleasesAvailable {
		t.Helper()
		rec := doMedia(srv, http.MethodGet, "/api/status", nil)
		var body struct {
			Releases *ReleasesAvailable `json:"releases_available"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Releases == nil {
			t.Fatalf("status has no releases_available: %v %s", err, rec.Body.String())
		}
		return *body.Releases
	}

	// 無目錄：欄位仍在，一律不可用，platforms 是空物件而不是 null
	rec := doMedia(newReleasesServer(t, ""), http.MethodGet, "/api/status", nil)
	if !strings.Contains(rec.Body.String(), `"releases_available":{"available":false,"checksums":false,"platforms":{}}`) {
		t.Errorf("unset dir status = %s", rec.Body.String())
	}
	dir := t.TempDir()
	srv := newReleasesServer(t, dir)
	if got := status(srv); got.Available || got.Checksums || len(got.Platforms) != 0 {
		t.Errorf("empty dir = %+v", got)
	}

	// 僅部分檔案、沒有 manifest.json：依實際檔案存在與否運作，版本留空
	writeReleases(t, dir, "sideeye-darwin-arm64.tar.gz", "sideeye-windows-amd64.zip")
	got := status(srv)
	if !got.Available || got.Checksums || got.Version != "" || len(got.Platforms) != 2 {
		t.Errorf("partial = %+v", got)
	}
	if f := got.Platforms["darwin_arm64"]; f.Filename != "sideeye-darwin-arm64.tar.gz" || f.SizeBytes != int64(len(releaseBody("sideeye-darwin-arm64.tar.gz"))) {
		t.Errorf("darwin_arm64 = %+v", f)
	}
	if _, ok := got.Platforms["linux_amd64"]; ok {
		t.Errorf("missing platform must be absent: %+v", got.Platforms)
	}

	// 全套含 manifest.json
	writeReleases(t, dir, append([]string{"SHA256SUMS", "manifest.json"}, releaseArchives...)...)
	got = status(srv)
	if !got.Available || !got.Checksums || got.Version != "v1.2.3" || len(got.Platforms) != 4 {
		t.Errorf("full = %+v", got)
	}
	for _, key := range []string{"darwin_arm64", "darwin_amd64", "windows_amd64", "linux_amd64"} {
		if got.Platforms[key].Filename == "" || got.Platforms[key].SizeBytes <= 0 {
			t.Errorf("platform %s = %+v", key, got.Platforms[key])
		}
	}

	// manifest.json 壞掉或版本字串不合格：不報錯，只是沒有版本
	for _, bad := range []string{"not json", `{"version":"<script>"}`, `{"version":""}`, `{"version":123}`} {
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		got = status(srv)
		if !got.Available || got.Version != "" {
			t.Errorf("manifest %q => %+v", bad, got)
		}
	}

	// 每次查詢實檢：檔案被移走立刻反映，不必重啟
	if err := os.Remove(filepath.Join(dir, "sideeye-linux-amd64.tar.gz")); err != nil {
		t.Fatal(err)
	}
	if got = status(srv); len(got.Platforms) != 3 {
		t.Errorf("removed archive still reported: %+v", got.Platforms)
	}
	// 只有 SHA256SUMS 沒有壓縮包：不算可下載
	only := t.TempDir()
	writeReleases(t, only, "SHA256SUMS", "manifest.json")
	if got = status(newReleasesServer(t, only)); got.Available || !got.Checksums {
		t.Errorf("checksums only = %+v", got)
	}
}

func TestReleasesDirConfig(t *testing.T) {
	cfg, err := ConfigFromEnv(func(k string) string {
		if k == "SIDEEYE_WEB_RELEASES_DIR" {
			return "  /var/lib/sideeye-web/releases/ "
		}
		return ""
	})
	if err != nil || cfg.ReleasesDir != "/var/lib/sideeye-web/releases/" {
		t.Fatalf("ReleasesDir = %q, %v", cfg.ReleasesDir, err)
	}
	if err := cfg.normalize(); err != nil || cfg.ReleasesDir != "/var/lib/sideeye-web/releases" {
		t.Fatalf("normalized ReleasesDir = %q, %v", cfg.ReleasesDir, err)
	}
	rel := Config{ReleasesDir: "releases"}
	if err := rel.normalize(); err == nil {
		t.Error("relative SIDEEYE_WEB_RELEASES_DIR must be rejected")
	}
	var out bytes.Buffer
	if err := CheckEnv(func(string) string { return "" }, &out); err != nil || !strings.Contains(out.String(), "releases_dir=unset") {
		t.Errorf("check-env unset: %v\n%s", err, out.String())
	}
	dir := t.TempDir()
	writeReleases(t, dir, "sideeye-linux-amd64.tar.gz", "SHA256SUMS", "manifest.json")
	out.Reset()
	err = CheckEnv(func(k string) string {
		if k == "SIDEEYE_WEB_RELEASES_DIR" {
			return dir
		}
		return ""
	}, &out)
	if err != nil || !strings.Contains(out.String(), "releases_dir=configured (platforms=1 checksums=true version=v1.2.3)") {
		t.Errorf("check-env configured: %v\n%s", err, out.String())
	}
}

func TestInstallScriptsServedAsPlainText(t *testing.T) {
	srv := newReleasesServer(t, "")
	for _, c := range []struct{ path, prefix string }{
		{"/install.sh", "#!/bin/sh\n"},
		{"/install.ps1", "# SideEye"},
	} {
		rec := doMedia(srv, http.MethodGet, c.path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", c.path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("%s Content-Type = %q", c.path, got)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s missing nosniff", c.path)
		}
		if !strings.HasPrefix(rec.Body.String(), c.prefix) {
			t.Errorf("%s body starts %q", c.path, rec.Body.String()[:20])
		}
		head := doMedia(srv, http.MethodHead, c.path, nil)
		if head.Code != http.StatusOK || head.Body.Len() != 0 {
			t.Errorf("HEAD %s = %d body %d", c.path, head.Code, head.Body.Len())
		}
		if rec := doMedia(srv, http.MethodPost, c.path, nil); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want 405", c.path, rec.Code)
		}
	}
	// 其他路徑不會因為腳本路由而多出檔案
	if rec := doMedia(srv, http.MethodGet, "/install/install.sh", nil); rec.Code != http.StatusNotFound {
		t.Errorf("/install/install.sh = %d, want 404", rec.Code)
	}

	// 實際服務的 install.sh 必須是合法 POSIX sh，且沒有 bashism 的常見標記
	script := doMedia(srv, http.MethodGet, "/install.sh", nil).Body.Bytes()
	if sh, err := exec.LookPath("sh"); err == nil {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, sh, "-n")
		cmd.Stdin = bytes.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("sh -n: %v\n%s", err, out)
		}
	}
	for _, bashism := range []string{"[[", "function ", "<<<", "local ", "source "} {
		if strings.Contains(string(script), bashism) {
			t.Errorf("install.sh contains bashism %q", bashism)
		}
	}
}
