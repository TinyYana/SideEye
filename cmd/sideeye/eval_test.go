package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sideeval "github.com/TinyYana/SideEye/internal/eval"
)

// 直接執行 CLI，確認內建 30 份黃金集真的跑過完整管線並滿足三項硬門檻。
func TestEvalCommandGoldenSetJSON(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"eval", "--format", "json"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb.String())
	}
	var report sideeval.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("報表不是合法 JSON：%v", err)
	}
	if report.Total != sideeval.GoldenTotal || len(report.Cases) != sideeval.GoldenTotal {
		t.Fatalf("total = %d, cases = %d", report.Total, len(report.Cases))
	}
	m := report.Metrics
	if m.Precision < sideeval.PrecisionMin || m.HallucinationLeakage != sideeval.HallucinationMax || m.SilenceRate < sideeval.SilenceMin {
		t.Fatalf("metrics = %+v", m)
	}
	if !m.Pass {
		t.Fatalf("整體未通過：%+v", m)
	}
	for _, c := range report.Cases {
		if !c.Pass {
			t.Errorf("%s：%s", c.ID, c.Failure)
		}
	}
}

func TestEvalCommandTextFormat(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"eval"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb.String())
	}
	text := out.String()
	for _, want := range []string{"Precision", "幻覺漏出率", "靜默率", "PASS"} {
		if !strings.Contains(text, want) {
			t.Fatalf("輸出缺少 %q：\n%s", want, text)
		}
	}
}

func TestEvalCommandCustomDataset(t *testing.T) {
	dir := t.TempDir()
	dataset := `{
		"id": "tiny-normal",
		"category": "normal",
		"source": "codex",
		"cwd": "shop-api",
		"events": [
			{"type": "prompt_submit", "prompt": "hello"},
			{"type": "turn_stop", "append": [{"type": "response_item", "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "hello"}]}}]}
		],
		"script": {},
		"expect": {"outcome": "silent"}
	}`
	if err := os.WriteFile(filepath.Join(dir, "tiny.json"), []byte(dataset), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"eval", "--dataset", dir}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "案例：1") {
		t.Fatalf("自訂資料集沒有被使用：\n%s", out.String())
	}
}

func TestEvalCommandReportsUnknownFlag(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"eval", "--nope"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("exit = %d, stderr = %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "nope") {
		t.Fatalf("stderr 沒有指出未知 flag：%q", errb.String())
	}
}

func TestEvalCommandReportsDatasetPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	var out, errb bytes.Buffer
	if code := run([]string{"eval", "--dataset", missing}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("exit = %d, stderr = %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), missing) {
		t.Fatalf("stderr 沒有顯示使用者傳入的路徑：%q", errb.String())
	}
	if strings.Contains(errb.String(), "讀取資料集 .") {
		t.Fatalf("stderr 仍以 . 當資料集名稱：%q", errb.String())
	}
}

func TestEvalCommandRejectsBadInput(t *testing.T) {
	cases := [][]string{
		{"eval", "--format", "yaml"},
		{"eval", "--dataset", filepath.Join(t.TempDir(), "missing")},
		{"eval", "--nope"},
		{"eval", "--case-timeout", "0s"},
	}
	for _, args := range cases {
		var out, errb bytes.Buffer
		if code := run(args, strings.NewReader(""), &out, &errb); code != 2 {
			t.Errorf("%v: exit = %d, want 2", args, code)
		}
	}
}

// eval 建立暫存工作目錄失敗時，os.MkdirTemp 的 PathError 帶 TMPDIR；輸出只能是固定診斷。
func TestEvalTempDirFailureNeverEchoesPath(t *testing.T) {
	const sentinel = "SENTINEL-EVAL-TMPDIR"
	bad := filepath.Join(t.TempDir(), sentinel, "missing")
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, bad)
	}
	if _, probe := os.MkdirTemp("", "x-*"); probe == nil || !strings.Contains(probe.Error(), sentinel) {
		t.Skipf("這個平台的 MkdirTemp 不使用 TMPDIR：%v", probe)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"eval"}, strings.NewReader(""), &out, &errb); code != 1 {
		t.Fatalf("exit = %d, stderr = %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "eval_tempdir_error") || strings.Contains(errb.String()+out.String(), sentinel) {
		t.Fatalf("stderr = %q", errb.String())
	}
}

// SIDEEYE_HOME 是一般檔案時，啟動路徑載入 env 檔的警告不得帶出實際路徑；doctor 與 eval --live 共用同一個載入點。
func TestBackendEnvStatFailureNeverEchoesHomePath(t *testing.T) {
	const sentinel = "SENTINEL-HOME-FILE-CMD"
	file := filepath.Join(t.TempDir(), sentinel)
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(file, "env")); os.IsNotExist(err) {
		t.Skip("platform reports a missing env below a regular file")
	}
	assertBackendEnvWarning(t, file, sentinel)
}

func TestBackendEnvDirectoryNeverEchoesHomePath(t *testing.T) {
	const sentinel = "SENTINEL-HOME-DIR-CMD"
	home := filepath.Join(t.TempDir(), sentinel)
	if err := os.MkdirAll(filepath.Join(home, "env"), 0o700); err != nil {
		t.Fatal(err)
	}
	assertBackendEnvWarning(t, home, sentinel)
}

func assertBackendEnvWarning(t *testing.T, home, sentinel string) {
	t.Helper()
	t.Setenv("SIDEEYE_HOME", home)
	var errb bytes.Buffer
	backendEnv(&errb)
	if !strings.Contains(errb.String(), "~/.sideeye/env") || strings.Contains(errb.String(), sentinel) {
		t.Fatalf("stderr = %q", errb.String())
	}
}
