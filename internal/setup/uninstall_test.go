package setup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeRegularInfo struct{}

func (fakeRegularInfo) Name() string       { return "sideeye.exe" }
func (fakeRegularInfo) Size() int64        { return 100 }
func (fakeRegularInfo) Mode() fs.FileMode  { return 0o755 }
func (fakeRegularInfo) ModTime() time.Time { return time.Time{} }
func (fakeRegularInfo) IsDir() bool        { return false }
func (fakeRegularInfo) Sys() any           { return nil }

func TestResolveHookExecutablePrefersSiblingCLIOnWindows(t *testing.T) {
	statFound := func(p string) (os.FileInfo, error) {
		if strings.HasSuffix(p, "sideeye.exe") {
			return fakeRegularInfo{}, nil
		}
		return nil, os.ErrNotExist
	}
	statMissing := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }

	desktop := filepath.Join("pkg", "SideEye-Desktop.exe")
	wantSibling := filepath.Join("pkg", "sideeye.exe")
	if got := resolveHookExecutable(desktop, "windows", statFound); got != wantSibling {
		t.Errorf("Windows 桌面版有同目錄 sideeye.exe 時應優先指向它：got=%q want=%q", got, wantSibling)
	}
	if got := resolveHookExecutable(desktop, "windows", statMissing); got != desktop {
		t.Errorf("找不到 sideeye.exe 時應退回自身：got=%q want=%q", got, desktop)
	}
	macApp := "/Applications/SideEye.app/Contents/MacOS/sideeye"
	if got := resolveHookExecutable(macApp, "darwin", statFound); got != macApp {
		t.Errorf("macOS 應維持解析後的自身路徑：got=%q", got)
	}
}

func TestInspectInstallAndUninstallPreservesOrcaAndUserHooks(t *testing.T) {
	root := t.TempDir()
	codexHome := filepath.Join(root, ".codex")
	claudeHome := filepath.Join(root, ".claude")
	ompHome := filepath.Join(root, ".omp")
	noCLI := func(string) (string, error) { return "", errors.New("not found") }

	// 空機狀態：全未偵測、全未掛載
	empty := InspectHosts(codexHome, claudeHome, ompHome, noCLI)
	for _, h := range empty {
		if h.Detected() || h.Mounted {
			t.Errorf("空機不應偵測到或掛載：%#v", h)
		}
	}

	// 建立 Codex 與 Claude 設定檔，預先塞入 Orca 與使用者自訂欄位
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claudeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ompHome, 0o700); err != nil {
		t.Fatal(err)
	}
	codexSeed := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"orca-hook session_start"}]}],"CustomEvent":[{"hooks":[{"type":"command","command":"my-custom-hook"}]}]}}`
	if err := os.WriteFile(filepath.Join(codexHome, "hooks.json"), []byte(codexSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeSeed := `{"permissions":{"allow":["Bash(git status)"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"orca-claude stop"}]}]}}`
	if err := os.WriteFile(filepath.Join(claudeHome, "settings.json"), []byte(claudeSeed), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := Options{Executable: "/opt/bin/sideeye", GOOS: "darwin"}
	sum, err := InstallDetected(codexHome, claudeHome, ompHome, noCLI, opts)
	if err != nil {
		t.Fatalf("InstallDetected: %v", err)
	}
	if sum.Count != 3 {
		t.Fatalf("三個設定目錄都應掛載：count=%d", sum.Count)
	}

	afterInstall := InspectHosts(codexHome, claudeHome, ompHome, noCLI)
	for _, h := range afterInstall {
		if !h.Mounted {
			t.Errorf("%s 掛載後應為 Mounted=true", h.Label)
		}
	}

	// 解除掛載：只移除 SideEye，100% 保留 Orca 與使用者原有欄位
	unsum, err := Uninstall(codexHome, claudeHome, ompHome, opts)
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if unsum.Count != 3 {
		t.Fatalf("三個宿主皆應解除：count=%d", unsum.Count)
	}

	afterUninstall := InspectHosts(codexHome, claudeHome, ompHome, noCLI)
	for _, h := range afterUninstall {
		if h.Mounted {
			t.Errorf("%s 解除後仍為 Mounted=true", h.Label)
		}
	}

	codexData, err := os.ReadFile(filepath.Join(codexHome, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(codexData), "orca-hook session_start") || !strings.Contains(string(codexData), "my-custom-hook") {
		t.Errorf("Codex 解除掛載遺失了 Orca 或自訂 hook：%s", codexData)
	}
	if strings.Contains(string(codexData), "sideeye-hook-form=1") {
		t.Errorf("Codex 仍殘留 SideEye hook：%s", codexData)
	}

	claudeData, err := os.ReadFile(filepath.Join(claudeHome, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(claudeData, &parsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed["permissions"]; !ok {
		t.Errorf("Claude settings.json 遺失頂層 permissions 欄位：%s", claudeData)
	}
	if !strings.Contains(string(claudeData), "orca-claude stop") {
		t.Errorf("Claude 解除掛載遺失了 Orca hook：%s", claudeData)
	}
	if _, err := os.Stat(OMPExtensionPath(ompHome)); !os.IsNotExist(err) {
		t.Errorf("sideeye-omp.ts 應已移除：%v", err)
	}
}

func TestUninstallMissingHomesLeavesNoFiles(t *testing.T) {
	root := t.TempDir()
	for _, base := range []string{filepath.Join(root, "missing"), root} {
		if _, err := Uninstall(base, base, base, Options{}); err != nil {
			t.Fatal(err)
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatalf("unexpected files %v: %v", entries, err)
		}
	}
}
func TestHookFormatRoundTrip(t *testing.T) {
	for _, indent := range []string{"    ", "\t"} {
		original := "{\r\n" + indent + "\"extra\": {\"nested\":42}\r\n}\r\n"
		home, path := writeSettings(t, original)
		for i, remove := range []bool{true, false, false, true} {
			before := readFile(t, path)
			res, err := SideEyeClaudeHooks(home, remove, Options{Executable: filepath.Join(home, "sideeye")})
			if err != nil {
				t.Fatal(err)
			}
			data := string(readFile(t, path))
			if i%2 == 0 && (res.Changed || data != string(before)) {
				t.Fatal("unexpected rewrite")
			}
			if !strings.HasPrefix(data, "{\r\n"+indent+"\"") || !strings.HasSuffix(data, "}\r\n") || strings.Contains(strings.ReplaceAll(data, "\r\n", ""), "\n") || !strings.Contains(data, "\"nested\"") {
				t.Fatal(data)
			}
		}
	}
}
