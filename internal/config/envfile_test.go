package config

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const secretValue = "sk-test-SECRET-VALUE-123"

func writeEnv(t *testing.T, content string, perm os.FileMode) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, EnvFileName)
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
	return dir
}

func noEnv(string) string { return "" }

func TestLoadEnvFileParsesWhitelistedKeys(t *testing.T) {
	dir := writeEnv(t, `# 註解
LLM_API_KEY = "`+secretValue+`"
export LLM_MODEL='my-model'   
LLM_BASE_URL=https://example.test/v1 # 行內註解
LLM_PROVIDER=cli:omp

PATH=/evil
LD_PRELOAD=/evil.so
DYLD_INSERT_LIBRARIES=/evil.dylib
`, 0o600)
	var warn bytes.Buffer
	got := LoadEnvFile(dir, noEnv, &warn)
	want := map[string]string{
		"LLM_API_KEY": secretValue, "LLM_MODEL": "my-model",
		"LLM_BASE_URL": "https://example.test/v1", "LLM_PROVIDER": "cli:omp",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if warn.Len() != 0 {
		t.Errorf("不該有警告：%q", warn.String())
	}
}

func TestLoadEnvFileProcessEnvironmentWins(t *testing.T) {
	dir := writeEnv(t, "LLM_API_KEY=from-file\nLLM_MODEL=from-file\n", 0o600)
	getenv := func(k string) string {
		switch k {
		case "LLM_API_KEY":
			return "from-process"
		case "LLM_MODEL":
			return "  " // 只有空白視為未設定
		}
		return ""
	}
	got := LoadEnvFile(dir, getenv, nil)
	if _, ok := got["LLM_API_KEY"]; ok {
		t.Error("行程環境已設定的鍵不可被檔案補入")
	}
	if got["LLM_MODEL"] != "from-file" {
		t.Errorf("空白的行程環境應被檔案補上：%v", got)
	}
}

func TestLoadEnvFileMissingIsSilent(t *testing.T) {
	var warn bytes.Buffer
	if got := LoadEnvFile(t.TempDir(), noEnv, &warn); got != nil || warn.Len() != 0 {
		t.Fatalf("got %v warn %q", got, warn.String())
	}
	if got := LoadEnvFile(filepath.Join(t.TempDir(), "nope"), noEnv, &warn); got != nil || warn.Len() != 0 {
		t.Fatalf("目錄不存在也應靜默：%v %q", got, warn.String())
	}
	if got := LoadEnvFile("", noEnv, &warn); got != nil || warn.Len() != 0 {
		t.Fatal("空路徑應靜默")
	}
}

func TestLoadEnvFileRejectsLoosePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 沒有 Unix 權限位")
	}
	for _, perm := range []os.FileMode{0o644, 0o640, 0o604, 0o660} {
		dir := writeEnv(t, "LLM_API_KEY="+secretValue+"\n", perm)
		var warn bytes.Buffer
		if got := LoadEnvFile(dir, noEnv, &warn); got != nil {
			t.Errorf("%04o 應拒絕讀取，得到 %v", perm, got)
		}
		msg := warn.String()
		if !strings.Contains(msg, "chmod 600 ~/.sideeye/env") {
			t.Errorf("%04o 的警告缺少 chmod 600 指引：%q", perm, msg)
		}
		if strings.Contains(msg, secretValue) {
			t.Errorf("警告洩漏了值：%q", msg)
		}
	}
}

func TestLoadEnvFileRejectsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 建立符號連結需要特權")
	}
	real := writeEnv(t, "LLM_API_KEY="+secretValue+"\n", 0o600)

	fileLink := t.TempDir()
	if err := os.Symlink(filepath.Join(real, EnvFileName), filepath.Join(fileLink, EnvFileName)); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	if got := LoadEnvFile(fileLink, noEnv, &warn); got != nil || !strings.Contains(warn.String(), "符號連結") {
		t.Errorf("檔案 symlink 應拒絕並警告：%v %q", got, warn.String())
	}

	dirLink := filepath.Join(t.TempDir(), "dot-sideeye")
	if err := os.Symlink(real, dirLink); err != nil {
		t.Fatal(err)
	}
	warn.Reset()
	if got := LoadEnvFile(dirLink, noEnv, &warn); got != nil || !strings.Contains(warn.String(), "符號連結") {
		t.Errorf("目錄 symlink 應拒絕並警告：%v %q", got, warn.String())
	}
	if strings.Contains(warn.String(), secretValue) {
		t.Error("警告洩漏了值")
	}
}

func TestLoadEnvFileRejectsNonRegular(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, EnvFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	if got := LoadEnvFile(dir, noEnv, &warn); got != nil || !strings.Contains(warn.String(), "不是一般檔案") {
		t.Fatalf("目錄應被拒絕：%v %q", got, warn.String())
	}
}

func TestLoadEnvFileMalformedLineWarnsWithoutValue(t *testing.T) {
	dir := writeEnv(t, "this-line-has-"+secretValue+"-and-no-equals\nLLM_MODEL=ok\n", 0o600)
	var warn bytes.Buffer
	got := LoadEnvFile(dir, noEnv, &warn)
	if got["LLM_MODEL"] != "ok" {
		t.Fatalf("其他行仍應載入：%v", got)
	}
	if !strings.Contains(warn.String(), "第 1 行") || strings.Contains(warn.String(), secretValue) {
		t.Fatalf("警告應指出行號且不含內容：%q", warn.String())
	}
}

func TestLoadEnvFileRejectsOversize(t *testing.T) {
	dir := writeEnv(t, "LLM_MODEL="+strings.Repeat("a", maxEnvFileBytes), 0o600)
	var warn bytes.Buffer
	if got := LoadEnvFile(dir, noEnv, &warn); got != nil || !strings.Contains(warn.String(), "超過上限") {
		t.Fatalf("got %v warn %q", got, warn.String())
	}
}

// 公開 Web 殼只讀行程環境變數：它的依賴樹不得包含本套件，否則 ~/.sideeye/env 有機會被它讀到。
func TestWebShellDoesNotDependOnConfig(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("找不到 go 工具")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	out, err := exec.CommandContext(ctx, "go", "list", "-deps", "github.com/TinyYana/SideEye/cmd/sideeye-web").Output()
	if err != nil {
		t.Skipf("go list 失敗：%v", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if dep == "github.com/TinyYana/SideEye/internal/config" {
			t.Fatal("cmd/sideeye-web 不可引用 internal/config（會讓 Web 殼有機會讀到 ~/.sideeye/env）")
		}
	}
}

// SIDEEYE_HOME 指到一般檔案時，stat 會回 ENOTDIR 的 PathError；警告只能是固定文字，不帶原始 err 與實際路徑。
func TestLoadEnvFileStatFailureNeverEchoesPathOrError(t *testing.T) {
	const sentinel = "SENTINEL-HOME-FILE"
	file := filepath.Join(t.TempDir(), sentinel)
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(file, EnvFileName)); err == nil || os.IsNotExist(err) || !strings.Contains(err.Error(), sentinel) {
		t.Skipf("這個平台不會回傳含路徑的非 NotExist 錯誤：%v", err)
	}
	var warn bytes.Buffer
	if got := LoadEnvFile(file, noEnv, &warn); got != nil {
		t.Fatalf("got %v", got)
	}
	msg := warn.String()
	if !strings.Contains(msg, "已忽略 ~/.sideeye/env：無法檢查檔案狀態") {
		t.Errorf("應有固定診斷：%q", msg)
	}
	if strings.Contains(msg, sentinel) || strings.Contains(msg, "not a directory") || strings.Contains(msg, "lstat") {
		t.Errorf("警告回顯了原始錯誤或路徑：%q", msg)
	}
}
