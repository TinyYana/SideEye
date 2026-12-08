package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestExportStaticBundleStructureAndPipeline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)

	bundle, err := BuildStaticBundle(ctx, ExportStaticOptions{})
	if err != nil {
		t.Fatalf("BuildStaticBundle: %v", err)
	}
	if bundle.Version != 1 || bundle.Mode != "static_backup" {
		t.Fatalf("unexpected bundle header: version=%d mode=%q", bundle.Version, bundle.Mode)
	}
	if bundle.Backoff != [3]int64{6, 10, 16} {
		t.Fatalf("backoff = %v, want [6 10 16]", bundle.Backoff)
	}
	if !strings.HasPrefix(bundle.Character.Model, "./assets/characters/default/") || !strings.HasPrefix(bundle.Character.TUI, "./assets/characters/default/") {
		t.Fatalf("character manifest must use relative ./assets/ URLs, got model=%q tui=%q", bundle.Character.Model, bundle.Character.TUI)
	}
	for k, v := range bundle.Character.Frames {
		if !strings.HasPrefix(v, "./assets/characters/default/") {
			t.Fatalf("frame %q URL %q must be relative ./assets/...", k, v)
		}
	}

	catalog := ScenarioCatalog()
	if len(bundle.Scenarios) != len(catalog) || len(bundle.Replays) != len(catalog) {
		t.Fatalf("scenarios=%d replays=%d, want %d", len(bundle.Scenarios), len(bundle.Replays), len(catalog))
	}

	for _, sc := range catalog {
		entry, ok := bundle.Replays[sc.ID]
		if !ok || entry.ObserveOn == nil || entry.ObserveOff == nil {
			t.Fatalf("scenario %s missing observe_on or observe_off", sc.ID)
		}
		if entry.ObserveOn.Result == nil || entry.ObserveOn.Trace == nil {
			t.Fatalf("scenario %s observe_on missing result or trace", sc.ID)
		}
		if len(entry.ObserveOn.Result.AuditSteps) == 0 || len(entry.ObserveOn.Trace.AuditSteps) == 0 {
			t.Fatalf("scenario %s observe_on missing real audit steps", sc.ID)
		}
		if entry.ObserveOff.Trace != nil {
			t.Fatalf("scenario %s observe_off must not carry observer trace", sc.ID)
		}
		if entry.ObserveOff.Result.FinalMood != "calm" {
			t.Fatalf("scenario %s observe_off mood = %q, want calm", sc.ID, entry.ObserveOff.Result.FinalMood)
		}
		if sc.ID == "clean-refactor-silent" {
			if entry.ObserveOn.Result.Signal != nil {
				t.Fatalf("clean scenario must not emit signal")
			}
			if entry.Remediate != nil {
				t.Fatalf("clean scenario must not have remediate")
			}
			continue
		}
		if entry.ObserveOn.Result.Signal == nil || len(entry.ObserveOn.Trace.Evidence) == 0 {
			t.Fatalf("risky scenario %s missing signal or verbatim trace evidence", sc.ID)
		}
		if len(entry.ObserveOn.Result.Signal.HookLines) < 3 {
			t.Fatalf("risky scenario %s missing 3 voice hook_lines", sc.ID)
		}
		if entry.ObserveOff.Result.Retro == nil {
			t.Fatalf("risky scenario %s observe_off missing retro", sc.ID)
		}
		if entry.ObserveOnBackoff == nil || entry.ObserveOnBackoff.Result.Telemetry.DropReason != "backoff" || entry.ObserveOnBackoff.Result.Signal != nil {
			t.Fatalf("risky scenario %s missing valid observe_on_backoff: %+v", sc.ID, entry.ObserveOnBackoff)
		}
		if entry.ObserveOnSuppressed == nil || entry.ObserveOnSuppressed.Result.Telemetry.DropReason != "suppressed" || entry.ObserveOnSuppressed.Result.Signal != nil {
			t.Fatalf("risky scenario %s missing valid observe_on_suppressed: %+v", sc.ID, entry.ObserveOnSuppressed)
		}
		if entry.Remediate == nil || entry.Remediate.Result.Remediation == nil || !entry.Remediate.Result.Remediation.Converged || entry.Remediate.Result.FinalMood != "calm" {
			t.Fatalf("risky scenario %s missing converged remediation", sc.ID)
		}
		if entry.Remediate.Trace == nil || len(entry.Remediate.Trace.AuditSteps) == 0 {
			t.Fatalf("risky scenario %s remediation missing observer trace", sc.ID)
		}
	}
}

func TestExportStaticRejectsUnsafeTargetsAndPreservesExisting(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)

	root := t.TempDir()

	// 1. 非空目錄不可覆蓋，且既有檔案必須保持原樣
	nonEmpty := filepath.Join(root, "non-empty")
	if err := os.Mkdir(nonEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(nonEmpty, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep-intact"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ExportStatic(ctx, nonEmpty, ExportStaticOptions{}); err == nil {
		t.Fatalf("expected error for non-empty directory")
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "keep-intact" {
		t.Fatalf("non-empty directory was modified: err=%v data=%q", err, string(got))
	}

	// 2. 既有一般檔案不可被替換
	regFile := filepath.Join(root, "file.txt")
	if err := os.WriteFile(regFile, []byte("existing-file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ExportStatic(ctx, regFile, ExportStaticOptions{}); err == nil {
		t.Fatalf("expected error for existing file")
	}
	if data, err := os.ReadFile(regFile); err != nil || string(data) != "existing-file" {
		t.Fatalf("existing file was altered")
	}

	// 3. 符號連結（直接目標與中途路徑）皆須拒絕
	realTarget := filepath.Join(root, "real-dir")
	if err := os.Mkdir(realTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	symTarget := filepath.Join(root, "sym-dir")
	if err := os.Symlink(realTarget, symTarget); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if err := ExportStatic(ctx, symTarget, ExportStaticOptions{}); err == nil {
		t.Fatalf("expected error for symlink target")
	}
	if err := ExportStatic(ctx, filepath.Join(symTarget, "sub"), ExportStaticOptions{}); err == nil {
		t.Fatalf("expected error for symlink ancestor")
	}
	if entries, err := os.ReadDir(realTarget); err != nil || len(entries) != 0 {
		t.Fatalf("symlink target directory was polluted: err=%v entries=%d", err, len(entries))
	}

	// 4. 跨目錄片段 .. 與空路徑須拒絕
	for _, bad := range []string{"", "   ", root + string(filepath.Separator) + ".." + string(filepath.Separator) + "escape", "../escape"} {
		if err := ExportStatic(ctx, bad, ExportStaticOptions{}); err == nil {
			t.Fatalf("expected error for unsafe path %q", bad)
		}
	}

	// 5. 已存在的空目錄允許匯出
	emptyDir := filepath.Join(root, "empty-ok")
	if err := os.Mkdir(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ExportStatic(ctx, emptyDir, ExportStaticOptions{}); err != nil {
		t.Fatalf("ExportStatic into empty dir failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(emptyDir, "index.html")); err != nil {
		t.Fatalf("missing index.html in exported empty dir: %v", err)
	}
}

func TestExportStaticHTTPFileServerRootAndSubpathZero404AndNoLeaks(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)

	outDir := filepath.Join(t.TempDir(), "sideeye-static-dist")
	if err := ExportStatic(ctx, outDir, ExportStaticOptions{}); err != nil {
		t.Fatalf("ExportStatic: %v", err)
	}

	rootSrv := httptest.NewServer(http.FileServer(http.Dir(outDir)))
	t.Cleanup(rootSrv.Close)
	subSrv := httptest.NewServer(http.StripPrefix("/SideEye/", http.FileServer(http.Dir(outDir))))
	t.Cleanup(subSrv.Close)

	fetch200 := func(base, rel string) []byte {
		t.Helper()
		u := strings.TrimRight(base, "/") + "/" + strings.TrimPrefix(rel, "./")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			t.Fatalf("NewRequest %s: %v", u, err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", u, resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", u, err)
		}
		return body
	}

	// 1. 檢查根路徑 / 與子路徑 /SideEye/ 的 index.html 與全部靜態資源皆 200
	htmlBytes := fetch200(subSrv.URL+"/SideEye/", "index.html")
	fetch200(rootSrv.URL, "index.html")
	html := string(htmlBytes)
	if !strings.Contains(html, staticMetaTag) {
		t.Fatalf("exported index.html missing static meta tag")
	}
	if regexp.MustCompile(`(?:href|src)="/`).MatchString(html) {
		t.Fatalf("exported index.html must not contain root-absolute href=/ or src=/")
	}
	attrRe := regexp.MustCompile(`(?:href|src)="(\./[^"]+)"`)
	matches := attrRe.FindAllStringSubmatch(html, -1)
	if len(matches) < 9 {
		t.Fatalf("expected >= 9 relative ./ asset links in index.html, got %d", len(matches))
	}
	for _, m := range matches {
		fetch200(subSrv.URL+"/SideEye/", m[1])
		fetch200(rootSrv.URL, m[1])
	}
	fetch200(subSrv.URL+"/SideEye/", "./favicon.ico")

	// 2. 檢查 static-bundle.json、character manifest、keshin 26 分件與 tui.json 全數零 404
	bundleBytes := fetch200(subSrv.URL+"/SideEye/", "./data/static-bundle.json")
	var bundle StaticBundle
	if err := json.Unmarshal(bundleBytes, &bundle); err != nil {
		t.Fatalf("unmarshal static-bundle.json: %v", err)
	}
	if bundle.Character.Model == "" || bundle.Character.TUI == "" || len(bundle.Character.Frames) == 0 {
		t.Fatalf("incomplete character manifest: %+v", bundle.Character)
	}
	fetch200(subSrv.URL+"/SideEye/", bundle.Character.TUI)
	for _, fURL := range bundle.Character.Frames {
		fetch200(subSrv.URL+"/SideEye/", fURL)
	}
	modelBytes := fetch200(subSrv.URL+"/SideEye/", bundle.Character.Model)
	var model struct {
		Layers []struct {
			Src string `json:"src"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(modelBytes, &model); err != nil {
		t.Fatalf("unmarshal keshin/model.json: %v", err)
	}
	if len(model.Layers) != 26 {
		t.Fatalf("keshin layers = %d, want 26", len(model.Layers))
	}
	modelBase := strings.TrimSuffix(bundle.Character.Model, "model.json")
	for _, l := range model.Layers {
		fetch200(subSrv.URL+"/SideEye/", modelBase+"parts/"+l.Src)
	}

	// 3. 檢查導出目錄完全沒有金鑰、本機絕對路徑或中點分隔符
	banned := []string{os.TempDir(), outDir, "/" + "Users/", "/" + "home/", "SIDEEYE_API_KEY", "sk-"}
	if err := filepath.WalkDir(outDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext == ".png" {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		text := string(data)
		for _, b := range banned {
			if b != "" && strings.Contains(text, b) {
				t.Errorf("exported file %s leaks %q", p, b)
			}
		}
		if strings.ContainsAny(text, "·•・") {
			t.Errorf("exported file %s contains forbidden middle dot", p)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk exported dir: %v", err)
	}
}
