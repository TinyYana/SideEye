package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const e2eVersion = "v9.9.9-e2e"

// installPlatform 回傳目前平台在 install.sh 與打包腳本裡的名稱；不支援的平台回傳空字串。
func installPlatform() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "darwin-arm64"
	case "darwin/amd64":
		return "darwin-amd64"
	case "linux/amd64":
		return "linux-amd64"
	}
	return ""
}

// buildSideEye 以真實打包用的 -ldflags 編出注入版本號的 sideeye。
func buildSideEye(t *testing.T, out string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	t.Cleanup(cancel)
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	cmd := exec.CommandContext(ctx, goBin, "build", "-trimpath", "-ldflags", "-s -w -X main.version="+e2eVersion, "-o", out, "./cmd/sideeye")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build sideeye: %v\n%s", err, b)
	}
}

// packTarGz 照 scripts/package-release.sh 的包內結構組出壓縮包。
func packTarGz(t *testing.T, binPath string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, mode int64, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	bin, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	add("sideeye", 0o755, bin)
	add("QUICKSTART.txt", 0o644, []byte("quickstart"))
	add("THIRD_PARTY_NOTICES.md", 0o644, []byte("notices"))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// cleanInstallEnv 以獨立 HOME 與暫存目錄執行，並拿掉所有會把 setup 指到真實設定目錄的變數。
func cleanInstallEnv(home, tmp string, extra ...string) []string {
	drop := map[string]bool{
		"HOME": true, "TMPDIR": true, "CODEX_HOME": true, "CLAUDE_CONFIG_DIR": true, "OMP_HOME": true,
		"SIDEEYE_HOME": true, "SIDEEYE_BASE_URL": true, "SIDEEYE_INSTALL_DIR": true, "SIDEEYE_SKIP_SETUP": true,
		"LLM_API_KEY": true, "LLM_BASE_URL": true, "LLM_MODEL": true, "LLM_PROVIDER": true,
	}
	var env []string
	for _, kv := range os.Environ() {
		if !drop[strings.SplitN(kv, "=", 2)[0]] {
			env = append(env, kv)
		}
	}
	return append(append(env, "HOME="+home, "TMPDIR="+tmp), extra...)
}

func releaseSums(archive string, data []byte) string {
	sum := sha256.Sum256(data)
	// 前後各放一個其他檔案的條目，確認腳本是依檔名挑條目而不是取第一行
	return strings.Repeat("0", 64) + "  sideeye-other.tar.gz\n" + hex.EncodeToString(sum[:]) + "  " + archive + "\n" + strings.Repeat("1", 64) + "  manifest.json\n"
}

func serveReleases(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(newReleasesServer(t, dir).Handler())
	t.Cleanup(ts.Close)
	return ts
}

func downloadInstallScript(t *testing.T, ts *httptest.Server, dest string) {
	t.Helper()
	resp, err := http.Get(ts.URL + "/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("GET /install.sh = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if err := os.WriteFile(dest, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

// TestInstallShEndToEnd 用真實 sideeye-web handler 提供 install.sh 與 /releases/，
// 以真實打包格式的壓縮包實際執行下載到的腳本：只碰暫存 HOME，不連外網。
func TestInstallShEndToEnd(t *testing.T) {
	platform := installPlatform()
	if platform == "" {
		t.Skipf("install.sh 不支援 %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if testing.Short() {
		t.Skip("-short：略過編譯 sideeye 的端對端安裝測試")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("找不到 sh")
	}
	_, curlErr := exec.LookPath("curl")
	_, wgetErr := exec.LookPath("wget")
	if curlErr != nil && wgetErr != nil {
		t.Skip("找不到 curl 或 wget")
	}

	work := t.TempDir()
	binPath := filepath.Join(work, "sideeye-built")
	buildSideEye(t, binPath)
	archive := "sideeye-" + platform + ".tar.gz"
	good := packTarGz(t, binPath)
	sums := releaseSums(archive, good)

	newReleaseDir := func(name string, data []byte, sumsText string) string {
		dir := filepath.Join(work, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for n, b := range map[string][]byte{archive: data, "SHA256SUMS": []byte(sumsText), "manifest.json": []byte(`{"version":"` + e2eVersion + `"}`)} {
			if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	run := func(ts *httptest.Server, name string, extraEnv ...string) (home, installDir, tmp string, out []byte, err error) {
		home = filepath.Join(work, name+"-home")
		tmp = filepath.Join(work, name+"-tmp")
		installDir = filepath.Join(home, "bin")
		for _, d := range []string{home, tmp} {
			if mkErr := os.MkdirAll(d, 0o700); mkErr != nil {
				t.Fatal(mkErr)
			}
		}
		script := filepath.Join(work, name+"-install.sh")
		downloadInstallScript(t, ts, script)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, sh, script)
		// 結尾斜線也要被去掉；PATH 不含安裝目錄，應印出加入 PATH 的提示
		cmd.Env = cleanInstallEnv(home, tmp, append([]string{"SIDEEYE_BASE_URL=" + ts.URL + "/", "SIDEEYE_INSTALL_DIR=" + installDir}, extraEnv...)...)
		out, err = cmd.CombinedOutput()
		return
	}

	t.Run("positive", func(t *testing.T) {
		ts := serveReleases(t, newReleaseDir("good", good, sums))
		home, installDir, tmp, out, err := run(ts, "pos")
		if err != nil {
			t.Fatalf("install.sh failed: %v\n%s", err, out)
		}
		installed := filepath.Join(installDir, "sideeye")
		st, statErr := os.Stat(installed)
		if statErr != nil || st.Mode().Perm() != 0o755 {
			t.Fatalf("installed binary: %v %v", st, statErr)
		}
		vctx, vcancel := context.WithTimeout(t.Context(), 30*time.Second)
		t.Cleanup(vcancel)
		ver, err := exec.CommandContext(vctx, installed, "--version").CombinedOutput()
		if err != nil || strings.TrimSpace(string(ver)) != "sideeye "+e2eVersion {
			t.Errorf("installed --version = %q, %v", ver, err)
		}
		if !strings.Contains(string(out), "SHA-256 校驗通過") || !strings.Contains(string(out), `export PATH="`+installDir+`:$PATH"`) {
			t.Errorf("output lacks checksum or PATH hint:\n%s", out)
		}
		// sideeye setup 在暫存 HOME 完成
		for _, f := range []string{".codex/hooks.json", ".claude/settings.json"} {
			if _, err := os.Stat(filepath.Join(home, f)); err != nil {
				t.Errorf("setup did not write %s in temp HOME: %v", f, err)
			}
		}
		if left := listNames(t, tmp); len(left) != 0 {
			t.Errorf("temp dir not cleaned: %v", left)
		}
		if names := listNames(t, installDir); len(names) != 1 || names[0] != "sideeye" {
			t.Errorf("install dir has stray files: %v", names)
		}
	})

	t.Run("skip setup", func(t *testing.T) {
		ts := serveReleases(t, newReleaseDir("skip", good, sums))
		home, installDir, _, out, err := run(ts, "skip", "SIDEEYE_SKIP_SETUP=1")
		if err != nil {
			t.Fatalf("install.sh failed: %v\n%s", err, out)
		}
		if _, err := os.Stat(filepath.Join(installDir, "sideeye")); err != nil {
			t.Error(err)
		}
		for _, d := range []string{".codex", ".claude", ".omp"} {
			if _, err := os.Stat(filepath.Join(home, d)); err == nil {
				t.Errorf("SIDEEYE_SKIP_SETUP=1 still wrote %s", d)
			}
		}
	})

	// 防篡改：壓縮包被改一個 byte，必須非零退出、不解壓、不碰既有檔案、不跑 setup
	t.Run("tampered archive", func(t *testing.T) {
		bad := append([]byte(nil), good...)
		bad[len(bad)/2] ^= 0xff
		ts := serveReleases(t, newReleaseDir("bad", bad, sums))
		home := filepath.Join(work, "neg-home")
		installDir := filepath.Join(home, "bin")
		if err := os.MkdirAll(installDir, 0o700); err != nil {
			t.Fatal(err)
		}
		old := []byte("OLD-BINARY")
		if err := os.WriteFile(filepath.Join(installDir, "sideeye"), old, 0o755); err != nil {
			t.Fatal(err)
		}
		_, _, tmp, out, err := run(ts, "neg")
		if err == nil {
			t.Fatalf("tampered archive installed successfully:\n%s", out)
		}
		if !strings.Contains(string(out), "SHA-256") {
			t.Errorf("error does not mention SHA-256:\n%s", out)
		}
		if got, _ := os.ReadFile(filepath.Join(installDir, "sideeye")); !bytes.Equal(got, old) {
			t.Errorf("existing binary was overwritten: %q", got)
		}
		if names := listNames(t, installDir); len(names) != 1 {
			t.Errorf("install dir has stray files: %v", names)
		}
		if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
			t.Error("setup ran after a failed checksum")
		}
		if left := listNames(t, tmp); len(left) != 0 {
			t.Errorf("temp dir not cleaned: %v", left)
		}
	})

	t.Run("missing checksum entry", func(t *testing.T) {
		ts := serveReleases(t, newReleaseDir("noentry", good, strings.Repeat("0", 64)+"  sideeye-other.tar.gz\n"))
		_, installDir, _, out, err := run(ts, "noentry")
		if err == nil || !strings.Contains(string(out), "SHA256SUMS") {
			t.Fatalf("missing entry must fail with a SHA256SUMS message: %v\n%s", err, out)
		}
		if _, err := os.Stat(filepath.Join(installDir, "sideeye")); err == nil {
			t.Error("binary installed without a checksum entry")
		}
	})

	t.Run("server without releases", func(t *testing.T) {
		ts := serveReleases(t, "")
		_, installDir, _, out, err := run(ts, "none")
		if err == nil || !strings.Contains(string(out), "下載失敗") {
			t.Fatalf("404 must fail clearly: %v\n%s", err, out)
		}
		if _, err := os.Stat(installDir); err == nil {
			t.Error("install dir created before a successful download")
		}
	})
}
