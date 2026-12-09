package web

import (
	"context"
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "omp_guard_test.mjs")
	cmd.Dir = "."
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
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
