package web

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOmpGuardExtension 用 node 直接跑 omp_guard.js 的政策與 run_tests：路徑穿越、符號連結逃逸、URL、
// 隱藏路徑寫入、工具白名單、go 原始碼匯入白名單、環境從零組起、硬性逾時。沒有 node 或 go 時跳過。
func TestOmpGuardExtension(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("沒有 node，略過 omp guard 擴充測試")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("沒有 go，略過 omp guard 擴充測試")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// run_tests 有 15s 硬上限；2 核 CI 上用空白 GOCACHE 從零編譯標準庫會撞到。先在寬鬆期限內預熱，
	// 再讓 node 測試用同一份快取，只量「已溫熱」下的政策與逾時行為（逾時情境本身由 node 測試獨立驗證）。
	cache := warmGuardGoCache(ctx, t, goBin)
	cmd := exec.CommandContext(ctx, node, "omp_guard_test.mjs")
	cmd.Dir = "."
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
		"GUARD_TEST_GOCACHE=" + cache,
		"GUARD_TEST_GO=" + goBin,
		"GUARD_TEST_GO_PATH=" + filepath.Dir(goBin) + ":/usr/bin:/bin",
		"TMPDIR=" + t.TempDir(),
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node guard test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "guard ok") {
		t.Fatalf("unexpected output: %s", out)
	}
}

// warmGuardGoCache 回傳已編譯好範例專案測試的 GOCACHE：優先用主機的 go env GOCACHE（本機重跑幾乎零成本），
// 取不到才退回測試暫存目錄。預熱使用與 prewarm()、run_tests 相同的 ompGoTestEnv，快取鍵因此一致。
func warmGuardGoCache(ctx context.Context, t *testing.T, goBin string) string {
	t.Helper()
	cache := t.TempDir()
	if out, err := exec.CommandContext(ctx, goBin, "env", "GOCACHE").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); filepath.IsAbs(p) && p != "off" {
			cache = p
		}
	}
	proj := t.TempDir()
	if err := copyOmpTemplate(proj); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, goBin, "test", "-count=1", "-timeout=60s", "./...")
	cmd.Dir = proj
	cmd.Env = ompGoTestEnv(filepath.Dir(goBin)+":/usr/bin:/bin", home, cache, filepath.Join(home, "gopath"))
	// 範例專案刻意有一個失敗的測試：結果不重要，只要把快取填滿；但工具鏈本身壞掉要讓測試明確失敗。
	if out, err := cmd.CombinedOutput(); err != nil && !strings.Contains(string(out), "FAIL") {
		t.Fatalf("預熱 go test 失敗：%v\n%s", err, out)
	}
	return cache
}

// 預熱用的環境與 omp_guard.js 的 run_tests 環境，影響編譯快取命中的變數必須逐項相同，否則預熱的快取會整批失效。
func TestOmpPrewarmEnvMatchesGuardTestEnv(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("沒有 node")
	}
	abs, err := filepath.Abs("omp_guard.js")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	script := `import(process.argv[1]).then(m => process.stdout.write(JSON.stringify(m.testEnv({SIDEEYE_WEB_GO_PATH: "/g:/usr/bin:/bin"}))))`
	cmd := exec.CommandContext(ctx, node, "-e", script, abs)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node 取得 guard testEnv 失敗：%v", err)
	}
	var guardEnv map[string]string
	if err := json.Unmarshal(out, &guardEnv); err != nil {
		t.Fatalf("解析 guard testEnv：%v\n%s", err, out)
	}
	prewarm := map[string]string{}
	for _, kv := range ompGoTestEnv("/g:/usr/bin:/bin", "/h", "/c", "/p") {
		k, v, _ := strings.Cut(kv, "=")
		prewarm[k] = v
	}
	for _, k := range []string{"PATH", "GOFLAGS", "CGO_ENABLED", "GOTOOLCHAIN", "GO111MODULE", "GOPROXY", "GOSUMDB"} {
		if g, p := guardEnv[k], prewarm[k]; g == "" || g != p {
			t.Errorf("%s: guard=%q prewarm=%q（快取鍵變數必須一致）", k, g, p)
		}
	}
}
