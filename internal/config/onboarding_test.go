package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSavePreferencesPreservesFilterAndRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[filter]\nignore_env = [\"KEEP_ME\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SavePreferences(path, "proactive", "gremlin"); err != nil {
		t.Fatalf("SavePreferences: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if strings.Join(got.Filter.IgnoreEnv, ",") != "KEEP_ME" {
		t.Errorf("filter.ignore_env 未保留：%v", got.Filter.IgnoreEnv)
	}
	if got.Preferences.Sensitivity != "proactive" || got.Preferences.Voice != "gremlin" {
		t.Errorf("preferences = %+v", got.Preferences)
	}
	if err := SavePreferences(path, "bad-level", "dry_wit"); err == nil {
		t.Error("不合法的靈敏度應被拒絕")
	}
	if err := SavePreferences(path, "balanced", "bad-voice"); err == nil {
		t.Error("不合法的語氣應被拒絕")
	}
}

func TestParseEnvClipboardSingleAndMultiline(t *testing.T) {
	got, err := ParseEnvClipboard("  sk-proj-test12345678  \n")
	if err != nil || got["LLM_API_KEY"] != "sk-proj-test12345678" || len(got) != 1 {
		t.Fatalf("單行金鑰解析失敗：got=%v err=%v", got, err)
	}

	multi := "# 說明\nexport LLM_API_KEY='sk-multi-9999'\nLLM_BASE_URL=https://api.example.com/v1\nLLM_MODEL=gpt-test\nPATH=/evil\n"
	got, err = ParseEnvClipboard(multi)
	if err != nil {
		t.Fatalf("多行 .env 解析失敗：%v", err)
	}
	if got["LLM_API_KEY"] != "sk-multi-9999" || got["LLM_BASE_URL"] != "https://api.example.com/v1" || got["LLM_MODEL"] != "gpt-test" {
		t.Fatalf("多行解析結果不符：%v", got)
	}
	if _, leaked := got["PATH"]; leaked {
		t.Error("非白名單鍵不得被接受")
	}

	for _, bad := range []string{
		"",
		"   \n  ",
		"line1\nline2",
		"sk-has space",
		"LLM_API_KEY=sk-ok\nLLM_BASE_URL=ftp://bad.example",
		"LLM_MODEL=only-model-no-key",
	} {
		if _, err := ParseEnvClipboard(bad); err == nil {
			t.Errorf("應拒絕非法剪貼簿內容 %q", bad)
		}
	}
}

func TestSaveAndClearEnvFilePermissionsAndSafety(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".sideeye")
	if err := SaveEnvFile(dir, map[string]string{
		"LLM_API_KEY":  "sk-abc123456789",
		"LLM_BASE_URL": "https://api.openai.com/v1",
		"LLM_PROVIDER": "http",
	}); err != nil {
		t.Fatalf("SaveEnvFile: %v", err)
	}
	envPath := filepath.Join(dir, EnvFileName)
	if runtime.GOOS != "windows" {
		st, err := os.Stat(envPath)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("權限應為 0600，實際 %04o", st.Mode().Perm())
		}
	}
	loaded := LoadEnvFile(dir, nil, nil)
	if loaded["LLM_API_KEY"] != "sk-abc123456789" || loaded["LLM_BASE_URL"] != "https://api.openai.com/v1" {
		t.Fatalf("LoadEnvFile = %v", loaded)
	}

	if err := ClearEnvAPIKey(dir); err != nil {
		t.Fatalf("ClearEnvAPIKey: %v", err)
	}
	after := LoadEnvFile(dir, nil, nil)
	if after["LLM_API_KEY"] != "" || after["LLM_PROVIDER"] != "" {
		t.Errorf("清除後不該留存金鑰或 http provider：%v", after)
	}
	if after["LLM_BASE_URL"] != "https://api.openai.com/v1" {
		t.Errorf("既有 LLM_BASE_URL 應保留：%v", after)
	}

	if runtime.GOOS != "windows" {
		linkDir := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(dir, linkDir); err != nil {
			t.Fatal(err)
		}
		if err := SaveEnvFile(linkDir, map[string]string{"LLM_API_KEY": "sk-12345678"}); err == nil {
			t.Error("符號連結目錄應拒絕寫入")
		}
	}
}

func TestMaskAPIKeyNeverLeaksOrUsesMiddleDot(t *testing.T) {
	m := MaskAPIKey("sk-proj-secret1234abcd")
	if m != "sk-****abcd" {
		t.Fatalf("MaskAPIKey = %q, want sk-****abcd", m)
	}
	if strings.Contains(m, "secret") || strings.ContainsAny(m, "·•・") {
		t.Errorf("遮罩不應含原始內容或中圓點：%q", m)
	}
	if MaskAPIKey("short") != "****" {
		t.Errorf("短金鑰應全遮罩：%q", MaskAPIKey("short"))
	}
}

func TestShortMask(t *testing.T) {
	for _, s := range []string{"sk-12345", "12345678901", "sk-123456789", "abcd-123456789", "sk-測試測試測試"} {
		if MaskAPIKey(s) != "****" {
			t.Fatal("partial disclosure")
		}
	}
}
func TestUnsafeEnvNeverReplaced(t *testing.T) {
	for _, s := range []string{"LLM_MODEL=x\nbroken", "LLM_MODEL=\"broken", strings.Repeat("x", maxEnvFileBytes+1)} {
		dir := t.TempDir()
		path := filepath.Join(dir, EnvFileName)
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SaveEnvFile(dir, map[string]string{"LLM_MODEL": "new"}); err == nil {
			t.Fatal("unsafe overwrite")
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != s {
			t.Fatal("file changed")
		}
	}
}
func TestPreferencesPreserveUnknown(t *testing.T) {
	for _, section := range []string{"", "[preferences] # note\r\n  voice = 'mentor'  # keep\r\nunknown=3\r\n"} {
		path := filepath.Join(t.TempDir(), "config.toml")
		original := "# top\r\n" + section + "[other]\r\nvoice='mine'\r\n"
		if err := os.WriteFile(path, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SavePreferences(path, "balanced", "gremlin"); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		want := strings.Replace(original, "'mentor'", "\"gremlin\"", 1)
		if section == "" {
			want += "\r\n[preferences]\r\n"
		}
		if err != nil || !strings.Contains(string(data), "sensitivity = \"balanced\"\r\n") || !strings.HasPrefix(strings.ReplaceAll(string(data), "sensitivity = \"balanced\"\r\n", ""), want) {
			t.Fatalf("%q %v", data, err)
		}
	}
}

func TestSaveRefusesInsecureEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode bits")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, EnvFileName)
	if err := os.WriteFile(path, []byte("LLM_MODEL=keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := SaveEnvFile(dir, map[string]string{"LLM_MODEL": "new"}); err == nil {
		t.Fatal("overwrote insecure file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "LLM_MODEL=keep" {
		t.Fatal("lost original")
	}
}
