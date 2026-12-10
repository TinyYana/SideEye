package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/provider"
)

// isolatedHome 讓測試的資料目錄指向暫存目錄，並清掉會影響後端選擇的環境變數。
func isolatedHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SIDEEYE_HOME", dir)
	for _, k := range []string{provider.APIKeyEnv, provider.BaseURLEnv, provider.ModelEnv, provider.ProviderEnv} {
		t.Setenv(k, "")
	}
	return dir
}

func writeEnvFile(t *testing.T, dir, content string, perm os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, config.EnvFileName)
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
}

func fakeCLIs(t *testing.T, names ...string) {
	t.Helper()
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(name string) (string, error) {
		for _, n := range names {
			if n == name {
				return "/fake/bin/" + name, nil
			}
		}
		return "", errors.New("not found")
	}
}

// config 套件不能引用 provider，env 檔白名單的鍵名在這裡核對與 provider 常數一致。
func TestEnvFileKeysMatchProviderConstants(t *testing.T) {
	dir := isolatedHome(t)
	writeEnvFile(t, dir, strings.Join([]string{
		provider.APIKeyEnv + "=a", provider.BaseURLEnv + "=b", provider.ModelEnv + "=c", provider.ProviderEnv + "=d",
	}, "\n"), 0o600)
	got := config.LoadEnvFile(dir, func(string) string { return "" }, nil)
	for _, k := range []string{provider.APIKeyEnv, provider.BaseURLEnv, provider.ModelEnv, provider.ProviderEnv} {
		if got[k] == "" {
			t.Errorf("白名單缺少 %s", k)
		}
	}
}

func TestSelectBackendReadsEnvFileAndProcessEnvWins(t *testing.T) {
	dir := isolatedHome(t)
	fakeCLIs(t, "omp")
	writeEnvFile(t, dir, "LLM_API_KEY=file-key\nLLM_MODEL=file-model\n", 0o600)
	var warn bytes.Buffer
	b, err := selectBackend(&warn)
	if err != nil || b.Kind != provider.KindHTTP || b.keyFrom != "~/.sideeye/env" {
		t.Fatalf("%+v %v", b, err)
	}
	if got := b.summary(); !strings.Contains(got, "（金鑰來自~/.sideeye/env）") || strings.Contains(got, "file-key") {
		t.Errorf("summary = %q", got)
	}

	t.Setenv(provider.APIKeyEnv, "process-key")
	if b, err = selectBackend(&warn); err != nil || b.keyFrom != "環境變數" {
		t.Fatalf("行程環境應優先：%+v %v", b, err)
	}
	if warn.Len() != 0 {
		t.Errorf("不該有警告：%q", warn.String())
	}
}

func TestSelectBackendLooseEnvFileWarnsAndFallsBackToCLI(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("Windows 沒有 Unix 權限位")
	}
	dir := isolatedHome(t)
	fakeCLIs(t, "claude")
	writeEnvFile(t, dir, "LLM_API_KEY=very-secret-value\n", 0o644)
	var warn bytes.Buffer
	b, err := selectBackend(&warn)
	if err != nil || b.Kind != provider.KindCLI || b.CLI != "claude" {
		t.Fatalf("權限過寬的 env 檔不可被使用：%+v %v", b, err)
	}
	if !strings.Contains(warn.String(), "chmod 600") || strings.Contains(warn.String(), "very-secret-value") {
		t.Errorf("warn = %q", warn.String())
	}
}

func TestEnvFileProviderNeverInjectsDangerousVariables(t *testing.T) {
	dir := isolatedHome(t)
	fakeCLIs(t)
	writeEnvFile(t, dir, "LLM_API_KEY=k\nPATH=/evil\nLD_PRELOAD=/evil.so\n", 0o600)
	oldPath := os.Getenv("PATH")
	if _, err := selectBackend(&bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("PATH") != oldPath || os.Getenv("LD_PRELOAD") == "/evil.so" {
		t.Fatal("env 檔不可改動行程環境")
	}
	if os.Getenv(provider.APIKeyEnv) != "" {
		t.Fatal("env 檔的值只供查詢，不寫回行程環境（避免洩給子程序）")
	}
}

func TestSetupReportsBackend(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, dir string)
		want    string
	}{
		{"偵測到 CLI", func(t *testing.T, _ string) { fakeCLIs(t, "omp") }, "已偵測到本機 omp CLI，免另填 API Key 即可直接啟動 sideeye"},
		{"環境變數金鑰", func(t *testing.T, _ string) { fakeCLIs(t); t.Setenv(provider.APIKeyEnv, "k") }, "已從環境變數載入 API Key"},
		{"env 檔金鑰", func(t *testing.T, dir string) { fakeCLIs(t); writeEnvFile(t, dir, "LLM_API_KEY=k\n", 0o600) }, "已從 ~/.sideeye/env 載入 API Key"},
		{"什麼都沒有", func(t *testing.T, _ string) { fakeCLIs(t) }, "尚未偵測到本機 Agent CLI，可先登入 omp、claude 或 codex，或在 ~/.sideeye/env 設定 LLM_API_KEY"},
		{"不合法設定", func(t *testing.T, _ string) { fakeCLIs(t); t.Setenv(provider.ProviderEnv, "bogus") }, "推理後端：設定不可用"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := isolatedHome(t)
			c.prepare(t, dir)
			var out, errb bytes.Buffer
			if code := run(setupArgs(t.TempDir()), strings.NewReader(""), &out, &errb); code != 0 {
				t.Fatalf("setup exit = %d stderr=%q", code, errb.String())
			}
			if !strings.Contains(out.String(), c.want) {
				t.Fatalf("輸出缺少 %q：\n%s", c.want, out.String())
			}
			if strings.Contains(out.String(), "·") {
				t.Error("輸出不該有中點")
			}
		})
	}
}

func TestSetupRemoveSkipsBackendReport(t *testing.T) {
	isolatedHome(t)
	fakeCLIs(t, "omp")
	var out, errb bytes.Buffer
	if code := run(setupArgs(t.TempDir(), "--remove"), strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if strings.Contains(out.String(), "推理後端") {
		t.Errorf("--remove 不需要後端回報：%q", out.String())
	}
}

func TestVersionFlag(t *testing.T) {
	old := version
	version = "9.9.9-test"
	t.Cleanup(func() { version = old })
	for _, arg := range []string{"version", "--version", "-version"} {
		var out, errb bytes.Buffer
		if code := run([]string{arg}, strings.NewReader(""), &out, &errb); code != 0 {
			t.Fatalf("%s exit = %d", arg, code)
		}
		if strings.TrimSpace(out.String()) != "sideeye 9.9.9-test" {
			t.Errorf("%s 輸出 %q", arg, out.String())
		}
	}
}
