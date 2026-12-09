package web

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func checkEnvWith(t *testing.T, env map[string]string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := CheckEnv(func(k string) string { return env[k] }, &out)
	return out.String(), err
}

func TestCheckEnvReportsOmpAndWorkDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 權限語意")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "omp")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "state", "sessions") // 尚未建立：只檢查最近上層可寫，且不得建立
	base := map[string]string{"SIDEEYE_API_KEY": "sk-test-never-print", "SIDEEYE_WEB_USAGE_STATE_PATH": filepath.Join(dir, "usage.json")}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}

	t.Run("ready", func(t *testing.T) {
		out, err := checkEnvWith(t, with("SIDEEYE_WEB_OMP_BIN", bin, "SIDEEYE_WEB_WORK_DIR", work))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"omp_bin=ready (executable)", "work_dir=writable (no symlink)", "mode=live_omp"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
		if strings.Contains(out, "sk-test") || strings.Contains(out, dir) {
			t.Errorf("check-env must not print key or paths:\n%s", out)
		}
		if _, err := os.Stat(work); !os.IsNotExist(err) {
			t.Errorf("check-env must not create the work dir (err=%v)", err)
		}
	})
	t.Run("unset_falls_back", func(t *testing.T) {
		out, err := checkEnvWith(t, with("SIDEEYE_WEB_WORK_DIR", work))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "omp_bin=unset (will run in replay fallback)") || !strings.Contains(out, "mode=replay_fallback") {
			t.Errorf("unexpected output:\n%s", out)
		}
	})
	t.Run("not_executable_falls_back", func(t *testing.T) {
		plain := filepath.Join(dir, "plain")
		if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := checkEnvWith(t, with("SIDEEYE_WEB_OMP_BIN", plain, "SIDEEYE_WEB_WORK_DIR", work))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "omp_bin=unusable (will run in replay fallback)") || !strings.Contains(out, "mode=replay_fallback") || !strings.Contains(out, "WARN:") {
			t.Errorf("unexpected output:\n%s", out)
		}
	})
	t.Run("symlink_work_dir_rejected", func(t *testing.T) {
		real := filepath.Join(dir, "real")
		if err := os.Mkdir(real, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(real, link); err != nil {
			t.Skip("無法建立 symlink")
		}
		out, err := checkEnvWith(t, with("SIDEEYE_WEB_OMP_BIN", bin, "SIDEEYE_WEB_WORK_DIR", link))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "work_dir=unusable") || !strings.Contains(out, "mode=replay_fallback") {
			t.Errorf("symlink work dir must degrade:\n%s", out)
		}
	})
	t.Run("relative_work_dir_invalid", func(t *testing.T) {
		out, err := checkEnvWith(t, with("SIDEEYE_WEB_OMP_BIN", bin, "SIDEEYE_WEB_WORK_DIR", "relative/dir"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "work_dir=invalid") || !strings.Contains(out, "mode=replay_fallback") {
			t.Errorf("relative work dir must degrade:\n%s", out)
		}
	})
}
