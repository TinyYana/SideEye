package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/lockfile"
)

const fixture = `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": ": orca-agent-hook-form=1; orca hooks session-start", "timeout": 10}]}
    ],
    "UserPromptSubmit": [
      {"hooks": [{"type": "command", "command": ": orca-agent-hook-form=2; orca hooks prompt", "timeout": 10}]}
    ],
    "Stop": [
      {"hooks": [
        {"type": "command", "command": "other-sideeye emit --source codex", "timeout": 10},
        {"type": "command", "command": "sideeye emit --source codex --event stop", "timeout": 10}
      ]}
    ],
    "PreToolUse": [
      {"hooks": [{"type": "command", "command": ": orca-agent-hook-form=1; orca hooks pre-tool", "timeout": 10}]}
    ]
  },
  "otherKey": {"nested": [1, 2, 3]}
}`

func writeHooks(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func decode(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCodexInstallIsIdempotentAndNonDestructive(t *testing.T) {
	path := writeHooks(t, fixture)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := SideEyeCodexHooks(filepath.Dir(path), false, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Changed || first.Backup != path+".sideeye.bak" {
		t.Fatalf("first = %+v", first)
	}
	backup, err := os.ReadFile(first.Backup)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backup, original) {
		t.Fatal("backup is not the original bytes")
	}
	once, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	second, err := SideEyeCodexHooks(filepath.Dir(path), false, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if second.Changed {
		t.Fatalf("second install changed the file: %+v", second)
	}
	twice, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(once, twice) {
		t.Fatal("second install produced different bytes")
	}

	// 既有 Orca 各版與第三方命令一個不少，順序不變。
	var top map[string]json.RawMessage
	if err := json.Unmarshal(twice, &top); err != nil {
		t.Fatal(err)
	}
	var hooks map[string][]struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(top["hooks"], &hooks); err != nil {
		t.Fatal(err)
	}
	if got := hooks["SessionStart"][0].Hooks[0].Command; !strings.Contains(got, "orca-agent-hook-form=1") {
		t.Errorf("SessionStart orca command = %q", got)
	}
	if got := hooks["UserPromptSubmit"][0].Hooks[0].Command; !strings.Contains(got, "orca-agent-hook-form=2") {
		t.Errorf("UserPromptSubmit orca command = %q", got)
	}
	if got := hooks["Stop"][0].Hooks[0].Command; got != "other-sideeye emit --source codex" {
		t.Errorf("third-party command = %q", got)
	}
	if len(hooks["PreToolUse"]) != 1 {
		t.Errorf("PreToolUse was modified: %+v", hooks["PreToolUse"])
	}
	sideEye := 0
	for _, ev := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "Stop"} {
		for _, group := range hooks[ev] {
			for _, h := range group.Hooks {
				if hasHookPrefix(h.Command) {
					sideEye++
				}
			}
		}
	}
	if sideEye != 4 {
		t.Fatalf("installed %d SideEye hooks, want 4", sideEye)
	}
}

func TestCodexRemoveRestoresSemantics(t *testing.T) {
	path := writeHooks(t, fixture)
	original := decode(t, []byte(fixture))
	if _, err := SideEyeCodexHooks(filepath.Dir(path), false, Options{}); err != nil {
		t.Fatal(err)
	}
	res, err := SideEyeCodexHooks(filepath.Dir(path), true, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("remove reported no change")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decode(t, after), original) {
		t.Fatalf("remove did not restore original semantics:\n%s", after)
	}
}

func TestCodexClaimsOnlyExactPrefix(t *testing.T) {
	fixture := `{"hooks":{
      "Stop":[{"hooks":[
        {"type":"command","command":": sideeye-hook-form=2; sideeye emit --source codex --event stop"},
        {"type":"command","command":"sideeye emit --source codex --event stop"},
        {"type":"command","command":"other-sideeye emit --source codex"}
      ]}]
    }}`
	path := writeHooks(t, fixture)
	if _, err := SideEyeCodexHooks(filepath.Dir(path), false, Options{}); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(installed, &top); err != nil {
		t.Fatal(err)
	}
	groups := top.Hooks["Stop"]
	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2 (existing + appended)", len(groups))
	}
	for _, h := range groups[0].Hooks {
		if hasHookPrefix(h.Command) {
			t.Fatalf("unverifiable prefix was claimed: %q", h.Command)
		}
	}
}

func TestCodexRemoveKeepsMixedGroup(t *testing.T) {
	fixture := `{"hooks":{"Stop":[{"hooks":[
      {"type":"command","command":": sideeye-hook-form=1; sideeye emit --source codex --event stop"},
      {"type":"command","command":"keep-me"}
    ],"matcher":"x"}]}}`
	path := writeHooks(t, fixture)
	if _, err := SideEyeCodexHooks(filepath.Dir(path), true, Options{}); err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(after, &top); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(top["hooks"], []byte(`"keep-me"`)) {
		t.Fatalf("third-party hook lost: %s", top["hooks"])
	}
	if bytes.Contains(top["hooks"], []byte("sideeye-hook-form=1")) {
		t.Fatalf("SideEye hook not removed: %s", top["hooks"])
	}
	if !bytes.Contains(top["hooks"], []byte(`"matcher":"x"`)) {
		t.Fatalf("group fields lost: %s", top["hooks"])
	}
}

func TestCodexInvalidFileAbortsWithoutWrites(t *testing.T) {
	for name, content := range map[string]string{
		"malformed":      `{"hooks":`,
		"hooks not obj":  `{"hooks":[]}`,
		"event not list": `{"hooks":{"Stop":{}}}`,
	} {
		path := writeHooks(t, content)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := SideEyeCodexHooks(filepath.Dir(path), false, Options{}); err == nil {
			t.Errorf("%s accepted", name)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Errorf("%s modified the file", name)
		}
		if _, err := os.Stat(path + ".sideeye.bak"); !os.IsNotExist(err) {
			t.Errorf("%s created a backup", name)
		}
	}
}

func TestCodexCreatesMissingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new-codex-home")
	res, err := SideEyeCodexHooks(dir, false, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Backup != "" {
		t.Fatalf("res = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks.json")); err != nil {
		t.Fatal(err)
	}
}

func TestCodexHomeResolution(t *testing.T) {
	t.Setenv("CODEX_HOME", "/custom/codex")
	if got := CodexHome(); got != "/custom/codex" {
		t.Fatalf("CodexHome = %q", got)
	}
	t.Setenv("CODEX_HOME", "")
	got := CodexHome()
	if !strings.HasSuffix(got, string(filepath.Separator)+".codex") {
		t.Fatalf("default CodexHome = %q", got)
	}
	t.Setenv("OMP_HOME", "/custom/omp")
	if got := OMPHome(); got != "/custom/omp" {
		t.Fatalf("OMPHome = %q", got)
	}
}

func TestOMPExtensionInstallRemove(t *testing.T) {
	home := t.TempDir()
	first, err := SideEyeOMPExtension(home, false)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Changed {
		t.Fatal("first install did not change")
	}
	path := filepath.Join(home, "agent", "extensions", "sideeye-omp.ts")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(content, []byte(OMPMarker)) {
		t.Fatal("missing managed marker")
	}
	if !bytes.Contains(content, []byte(`pi.on("session_start"`)) {
		t.Fatal("extension does not hook session_start")
	}
	for _, want := range [][]byte{
		[]byte("SIDEEYE_HOME"),
		[]byte(`import { request, type IncomingMessage } from "node:http"`),
		[]byte("socketPath"),
		[]byte("ignore_env"),
		[]byte(`agentKind`),
		[]byte("setTimeout"),
		[]byte("req.destroy"),
	} {
		if !bytes.Contains(content, want) {
			t.Errorf("extension missing %q", want)
		}
	}
	second, err := SideEyeOMPExtension(home, false)
	if err != nil {
		t.Fatal(err)
	}
	if second.Changed {
		t.Fatal("second install changed the file")
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, again) {
		t.Fatal("second install produced different bytes")
	}
	res, err := SideEyeOMPExtension(home, true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("remove reported no change")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("extension still exists: %v", err)
	}
}

func TestOMPRefusesForeignFile(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "agent", "extensions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sideeye-omp.ts")
	if err := os.WriteFile(path, []byte("// someone else's extension\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SideEyeOMPExtension(home, false); err == nil {
		t.Fatal("foreign file overwritten")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "// someone else's extension\n" {
		t.Fatal("foreign file modified")
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		const errorPrivilegeNotHeld = syscall.Errno(1314) // Windows ERROR_PRIVILEGE_NOT_HELD
		if runtime.GOOS == "windows" && errors.Is(err, errorPrivilegeNotHeld) {
			t.Skipf("windows symlink privilege unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func TestCodexPreservesSymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles-hooks.json")
	if err := os.WriteFile(target, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "hooks.json")
	mustSymlink(t, target, link)
	canonical, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	res, err := SideEyeCodexHooks(dir, false, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Backup != link+".sideeye.bak" {
		t.Fatalf("res = %+v, want backup %s", res, link+".sideeye.bak")
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("hooks.json is no longer a symlink: %v err=%v", info, err)
	}
	if resolved, err := filepath.EvalSymlinks(link); err != nil || resolved != canonical {
		t.Fatalf("symlink target changed: %q err=%v", resolved, err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("sideeye-hook-form=1")) {
		t.Fatal("symlink target was not updated")
	}
	if _, err := SideEyeCodexHooks(dir, true, Options{}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decode(t, after), decode(t, []byte(fixture))) {
		t.Fatalf("remove did not restore symlink target semantics: %s", after)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink lost after remove: %v err=%v", info, err)
	}
}

func TestCodexRefusesBrokenSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "hooks.json")
	mustSymlink(t, filepath.Join(dir, "missing.json"), link)
	if _, err := SideEyeCodexHooks(dir, false, Options{}); err == nil {
		t.Fatal("broken symlink accepted")
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("broken symlink modified: %v err=%v", info, err)
	}
}

func TestCodexHonorsOwnershipLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := lockfile.Acquire(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := SideEyeCodexHooks(dir, false, Options{}); err == nil {
		t.Fatal("setup ignored the ownership lock")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, []byte(fixture)) {
		t.Fatal("locked setup modified hooks.json")
	}
}

func TestOMPExtensionPreservesSymlinkTarget(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "agent", "extensions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "managed.ts")
	if err := os.WriteFile(target, []byte(OMPMarker+"\nold\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "sideeye-omp.ts")
	mustSymlink(t, target, link)
	if _, err := SideEyeOMPExtension(home, false); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("extension link lost: %v err=%v", info, err)
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(content, []byte("SIDEEYE_HOME")) {
		t.Fatal("symlink target was not updated")
	}
	if _, err := SideEyeOMPExtension(home, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("remove left symlink: %v", err)
	}
}

func TestOMPIgnoreEnvUsesOnlyFilterSection(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用")
	}
	probeCtx, probeCancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(probeCancel)
	if err := exec.CommandContext(probeCtx, node, "--experimental-strip-types", "-e", "").Run(); err != nil {
		t.Skip("node 不支援 --experimental-strip-types")
	}
	cases := []struct {
		name   string
		config string
		want   []string
	}{
		{
			name:   "other table first",
			config: "[other]\nignore_env = [\"NO\"]\n\n[filter]\nignore_env = [\"YES\", \"ALSO\"]\n\n[third]\nignore_env = [\"NO2\"]\n",
			want:   []string{"YES", "ALSO"},
		},
		{
			name:   "no filter table",
			config: "[other]\nignore_env = [\"NO\"]\n",
			want:   []string{},
		},
		{
			name:   "array of tables leaves filter",
			config: "[filter]\nignore_env = [\"YES\"]\n[[other]]\nignore_env = [\"NO\"]\n",
			want:   []string{"YES"},
		},
		{
			name:   "quoted table and key",
			config: "[\"filter\"]\n\"ignore_env\" = [\"YES\"]\n['other']\n'ignore_env' = [\"NO\"]\n",
			want:   []string{"YES"},
		},
		{
			name:   "comment quotes after array ignored",
			config: "[filter]\nignore_env = [\"YES\"] # \"NO1\" \"NO2\"\n[[other]]\nignore_env = [\"NO3\"]\n",
			want:   []string{"YES"},
		},
		{
			name:   "comment inside array ignored",
			config: "[filter]\nignore_env = [\n  \"YES\", # \"NO\"\n]\n",
			want:   []string{"YES"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "extension.ts"), []byte(ompExtension), 0o600); err != nil {
				t.Fatal(err)
			}
			runner := "const mod = await import(\"./extension.ts\"); process.stdout.write(JSON.stringify(mod.__ignoreNames()))"
			if err := os.WriteFile(filepath.Join(dir, "runner.mjs"), []byte(runner), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			t.Cleanup(cancel)
			cmd := exec.CommandContext(ctx, node, "--experimental-strip-types", "runner.mjs")
			cmd.Dir = dir
			for _, entry := range os.Environ() {
				if strings.HasPrefix(entry, "SIDEEYE_HOME=") || strings.HasPrefix(entry, "SIDEEYE_RUNTIME=") {
					continue
				}
				cmd.Env = append(cmd.Env, entry)
			}
			cmd.Env = append(cmd.Env, "SIDEEYE_HOME="+dir, "SIDEEYE_RUNTIME="+filepath.Join(dir, "runtime.json"))
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("node: %v", err)
			}
			var got []string
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("output %q: %v", out, err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ignore_env = %v, want %v", got, c.want)
			}
		})
	}
}

func TestWriteAtomicVerifiedLeavesTargetOnConflict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	conflict := errors.New("conflict")
	err := writeAtomicVerified(path, []byte("new"), 0o600, func() error { return conflict })
	if !errors.Is(err, conflict) {
		t.Fatalf("err = %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "original" {
		t.Fatalf("target changed: %q err=%v", content, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "hooks.json" {
			continue
		}
		t.Fatalf("temporary artifact left behind: %s", entry.Name())
	}
}

func TestCodexBackupFailurePreservesHooks(t *testing.T) {
	path := writeHooks(t, fixture)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backupDir := path + ".sideeye.bak"
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := SideEyeCodexHooks(filepath.Dir(path), false, Options{})
	if err == nil {
		t.Fatal("setup succeeded despite directory backup path")
	}
	if res.Changed {
		t.Fatalf("res.Changed = true after backup failure: %+v", res)
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(after, before) {
		t.Fatal("hooks.json changed despite backup failure")
	}
	if info, statErr := os.Stat(backupDir); statErr != nil || !info.IsDir() {
		t.Fatalf("backup directory was changed: %v err=%v", info, statErr)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
}

// Web 體驗殼用 -e 掛載的原始碼必須與 sideeye setup 安裝的是同一份，並且帶 transcript_path。
func TestOMPExtensionSourceMatchesInstalledAndCarriesTranscriptPath(t *testing.T) {
	home := t.TempDir()
	if _, err := SideEyeOMPExtension(home, false); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(home, "agent", "extensions", "sideeye-omp.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if string(installed) != string(OMPExtensionSource()) {
		t.Fatal("OMPExtensionSource differs from the installed extension")
	}
	if !strings.Contains(string(installed), "transcript_path") || !strings.Contains(string(installed), "getSessionFile") {
		t.Fatal("extension must report transcript_path from getSessionFile")
	}
}

func TestOMPExtensionInjectsExecutableAndHasWidgetGuards(t *testing.T) {
	home := t.TempDir()
	res, err := SideEyeOMPExtension(home, false, Options{Executable: "/opt/bin/sideeye"})
	if err != nil || !res.Changed {
		t.Fatalf("install with executable: res=%+v err=%v", res, err)
	}
	installed, err := os.ReadFile(filepath.Join(home, "agent", "extensions", "sideeye-omp.ts"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(installed)
	for _, want := range []string{
		`const SIDEEYE_BIN_DEFAULT = "/opt/bin/sideeye"`,
		`setWidget`,
		`registerCommand`,
		`/v1/tui-state`,
		`/v1/feedback`,
		`SIDEEYE_OMP_WIDGET`,
		`hasUI !== true`,
		`delete childEnv.SIDEEYE_IGNORE`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("installed OMP extension missing %q", want)
		}
	}
	// 同路徑重跑應冪等。
	again, err := SideEyeOMPExtension(home, false, Options{Executable: "/opt/bin/sideeye"})
	if err != nil || again.Changed {
		t.Fatalf("second install should be idempotent: res=%+v err=%v", again, err)
	}
}

func TestOMPExtensionRuntimeGuardsCooldownClippingAndSanitize(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用")
	}
	probeCtx, probeCancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(probeCancel)
	if err := exec.CommandContext(probeCtx, node, "--experimental-strip-types", "-e", "").Run(); err != nil {
		t.Skip("node 不支援 --experimental-strip-types")
	}

	dir := t.TempDir()
	extPath := filepath.Join(dir, "extension.ts")
	if err := os.WriteFile(extPath, []byte(ompExtension), 0o600); err != nil {
		t.Fatal(err)
	}

	// 以 Node 執行 serve 測試腳本，保留實際 spawn 行為。
	spawnLog := filepath.Join(dir, "spawns.log")
	if err := os.WriteFile(filepath.Join(dir, "serve"), []byte(`require("node:fs").appendFileSync("spawns.log","serve\n")`), 0600); err != nil {
		t.Fatal(err)
	}

	runNode := func(t *testing.T, code string, extraEnv ...string) string {
		t.Helper()
		runner := filepath.Join(dir, "runner.mjs")
		if err := os.WriteFile(runner, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, node, "--experimental-strip-types", "--expose-internals", runner)
		cmd.Dir = dir
		for _, entry := range os.Environ() {
			if strings.HasPrefix(entry, "SIDEEYE_") {
				continue
			}
			cmd.Env = append(cmd.Env, entry)
		}
		cmd.Env = append(cmd.Env,
			"SIDEEYE_HOME="+dir,
			"SIDEEYE_RUNTIME="+filepath.Join(dir, "runtime.json"),
			"SIDEEYE_BIN="+node,
		)
		cmd.Env = append(cmd.Env, extraEnv...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("node failed: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// 1. 四種非互動／背景／忽略情境：mounted === 0 且 spawned === 0。
	t.Run("non-interactive and subagent filtering", func(t *testing.T) {
		_ = os.Remove(spawnLog)
		out := runNode(t, `
import ext from "./extension.ts";
function runCase(ctx, envOverride = {}) {
  const saved = {};
  for (const [k, v] of Object.entries(envOverride)) {
    saved[k] = process.env[k];
    if (v === undefined) delete process.env[k];
    else process.env[k] = v;
  }
  const handlers = {};
  let mounted = 0;
  ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
  const wrappedCtx = {
    ...ctx,
    ui: {
      setWidget(_id, factory) { if (factory) mounted++; },
      notify() {},
    },
  };
  handlers.session_start?.({}, wrappedCtx);
  for (const [k, v] of Object.entries(saved)) {
    if (v === undefined) delete process.env[k];
    else process.env[k] = v;
  }
  return mounted;
}
const results = {
  json: runCase({ mode: "json", hasUI: false }),
  ignoreEnv: runCase({ mode: "tui", hasUI: true }, { SIDEEYE_IGNORE: "1" }),
  rpcWithUI: runCase({ mode: "rpc", hasUI: true }),
  rpcUI: runCase({ mode: "rpc-ui", hasUI: true }),
  subAgentWithUI: runCase({ mode: "tui", hasUI: true, agent: { kind: "sub" } }),
  bgAgentWithUI: runCase({ mode: "tui", hasUI: true, agent: { kind: "background" } }),
  internalAgent: runCase({ mode: "tui", hasUI: true, agent: { kind: "internal" } }),
};
await new Promise((r) => setTimeout(r, 120));
process.stdout.write(JSON.stringify(results));
`)
		var res map[string]int
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("parse output %q: %v", out, err)
		}
		for k, v := range res {
			if v != 0 {
				t.Errorf("case %s mounted=%d, want 0", k, v)
			}
		}
		if data, err := os.ReadFile(spawnLog); err == nil && len(bytes.TrimSpace(data)) > 0 {
			t.Fatalf("filtered modes must not spawn sideeye serve, got log: %q", string(data))
		}
	})

	// 2. 連續 3 次 session_start 只 spawn 1 次；session_start 隨即 session_shutdown 則 spawn 0 次。
	t.Run("spawn cooldown and shutdown cancellation", func(t *testing.T) {
		_ = os.Remove(spawnLog)
		runNode(t, `
import ext from "./extension.ts";
const handlers = {};
ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
const ctx = { mode: "tui", hasUI: true, ui: { setWidget() {}, notify() {} } };
handlers.session_start({}, ctx);
handlers.session_shutdown({}, ctx);
await new Promise((r) => setTimeout(r, 200));
`)
		if data, err := os.ReadFile(spawnLog); err == nil && len(bytes.TrimSpace(data)) > 0 {
			t.Fatalf("shutdown right after session_start must cancel spawn, got: %q", string(data))
		}

		_ = os.Remove(spawnLog)
		runNode(t, `
import ext from "./extension.ts";
const handlers = {};
ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
const ctx = { mode: "tui", hasUI: true, ui: { setWidget() {}, notify() {} } };
handlers.session_start({}, ctx);
handlers.session_start({}, ctx);
handlers.session_start({}, ctx);
await new Promise((r) => setTimeout(r, 350));
handlers.session_shutdown({}, ctx);
`)
		var data []byte
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			var readErr error
			data, readErr = os.ReadFile(spawnLog)
			if readErr == nil && len(bytes.TrimSpace(data)) > 0 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if len(bytes.TrimSpace(data)) == 0 {
			t.Fatalf("expected 1 spawn in log within 2s")
		}
		time.Sleep(150 * time.Millisecond)
		data, err := os.ReadFile(spawnLog)
		if err != nil {
			t.Fatalf("re-read spawn log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) != 1 {
			t.Fatalf("3 rapid session_start spawned %d times, want 1: %q", len(lines), string(data))
		}
	})

	// 3. 動態縮窗 90->40 立即安全裁切、格式清洗與 turn_stop 快速追蹤 murmur。
	t.Run("shrink clipping, terminal sanitize, and turn_stop murmur burst", func(t *testing.T) {
		out := runNode(t, `
import http from "node:http";
import { writeFileSync } from "node:fs";
import ext, { __ansiDisplayWidth, __formatFindingBrief } from "./extension.ts";

let phase = 0;
const token = "t".repeat(40);
const server = http.createServer((req, res) => {
  if (req.url === "/v1/health") {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: true }));
    return;
  }
  if (req.url?.startsWith("/v1/tui-state")) {
    res.writeHead(200, { "content-type": "application/json" });
    if (phase === 0) {
      const longLine = "\x1b[38;2;229;77;46m" + "SideEye 中文超長測試列".repeat(4) + "\x1b[0m";
      res.end(JSON.stringify({ rev: 1, lines: [longLine] }));
    } else {
      res.end(JSON.stringify({ rev: 2, lines: ["\x1b[38;2;125;211;182m回合點評 OK\x1b[0m"], bubble: { kind: "murmur", text: "回合點評 OK" } }));
    }
    return;
  }
  res.writeHead(204);
  res.end();
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const addr = server.address();
writeFileSync(process.env.SIDEEYE_RUNTIME, JSON.stringify({ version: 1, addr: "127.0.0.1:" + addr.port, token }), { mode: 0o600 });

const handlers = {};
let widget = null;
ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
const ctx = {
  mode: "tui",
  hasUI: true,
  ui: {
    setWidget(_id, factory) { if (factory) widget = factory({ requestRender() {} }); },
    notify() {},
  },
};
handlers.session_start({}, ctx);
await new Promise((r) => setTimeout(r, 120));

// 90 -> 40 縮窗：立即裁切每行可見寬度 <= 40 且尾端重設 ANSI。
const shrunk = widget.render(40);
const shrunkWidths = shrunk.map((l) => __ansiDisplayWidth(l));
const allReset = shrunk.every((l) => l.endsWith("\x1b[0m"));

// turn_stop（agent_end）後 200ms 才出現 murmur，快速追蹤輪詢（+350ms）應在 6 秒待機輪詢前抓到。
handlers.agent_end({}, ctx);
setTimeout(() => { phase = 1; }, 150);
await new Promise((r) => setTimeout(r, 550));
const afterBurst = widget.render(80).join("\n");

// 終端注入清洗檢查。
const brief = __formatFindingBrief({
  tag: "heads_up",
  title: "標題\x1b]52;c;cHduZWQ=\x07\x1b[2J",
  explain_md: "說明\r覆寫\x07\x08\u009b31m紅",
  verify_action: "git diff\x1b[H",
  evidence: [{ ref: "STEP 1\x1b[31m", quote: "引文\x1b]0;evil\x07安全" }],
});

handlers.session_shutdown({}, ctx);
server.close();
process.stdout.write(JSON.stringify({ shrunkWidths, allReset, caughtMurmur: afterBurst.includes("回合點評 OK"), brief }));
`)
		var got struct {
			ShrunkWidths []int  `json:"shrunkWidths"`
			AllReset     bool   `json:"allReset"`
			CaughtMurmur bool   `json:"caughtMurmur"`
			Brief        string `json:"brief"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("parse output %q: %v", out, err)
		}
		if len(got.ShrunkWidths) == 0 || got.ShrunkWidths[0] > 40 || !got.AllReset {
			t.Fatalf("shrink render failed: widths=%v allReset=%v", got.ShrunkWidths, got.AllReset)
		}
		if !got.CaughtMurmur {
			t.Fatalf("turn_stop burst failed to catch murmur within 550ms")
		}
		for _, forbidden := range []string{"\x1b", "\x07", "\x08", "\r", "\u009b", "cHduZWQ", "evil"} {
			if strings.Contains(got.Brief, forbidden) {
				t.Fatalf("formatFindingBrief leaked %q in %q", forbidden, got.Brief)
			}
		}
	})

	// 4. 含 ✅、✨、❌、⚠️、☰☰、全形中文與 SGR 色彩碼經 render(40) 裁切後，
	// 以 Node 26 internal/util/inspect getStringWidth 實測嚴格 <= 40，且全碼位寬度不低估。
	t.Run("wide emoji clipping strictly within 40 cols", func(t *testing.T) {
		out := runNode(t, `
import http from "node:http";
import { writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { stripVTControlCharacters } from "node:util";
import ext, { __ansiDisplayWidth, __clipAnsiLine } from "./extension.ts";

const require = createRequire(import.meta.url);
const { getStringWidth } = require("internal/util/inspect");

// 全碼位校準檢查：確保 0x0020..0x3FFFF（與 0xE0000..0xE01EF）絕無低估 Node 26 getStringWidth。
let underestimates = 0;
for (let cp = 0x0020; cp <= 0x3ffff; cp++) {
  if (cp >= 0xd800 && cp <= 0xdfff) continue;
  if (cp >= 0x7f && cp <= 0x9f) continue;
  const ch = String.fromCodePoint(cp);
  if (__ansiDisplayWidth(ch) < getStringWidth(ch)) underestimates++;
}
for (let cp = 0xe0000; cp <= 0xe01ef; cp++) {
  const ch = String.fromCodePoint(cp);
  if (__ansiDisplayWidth(ch) < getStringWidth(ch)) underestimates++;
}

const sampleLines = [
  "\x1b[38;2;125;211;182m" + "✅".repeat(25) + "\x1b[0m",
  "\x1b[38;2;245;165;36m✅ 測試 ✨ 通過 ❌ 失敗 ⚠️ 警告 全形中文超長內容超出四十欄寬度\x1b[0m",
  "\x1b[1m" + "a".repeat(39) + "⚠️overflow\x1b[0m",
  "\x1b[38;2;56;189;248m" + "a".repeat(39) + "✅overflow\x1b[0m",
  "\x1b[38;2;229;77;46mcafe\u0301 ✅ ✨ ❌ ⚠️ 1\ufe0f\u20e3 全形中文測試文字再長一點點\x1b[0m",
  "\x1b[38;2;229;77;46m✅✨⚠️全形" + "a".repeat(28) + "☰☰\x1b[0m",
];

const token = "t".repeat(40);
const server = http.createServer((req, res) => {
  if (req.url === "/v1/health") {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: true }));
    return;
  }
  if (req.url?.startsWith("/v1/tui-state")) {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ rev: 1, mood: "calm", lines: sampleLines }));
    return;
  }
  res.writeHead(204);
  res.end();
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const addr = server.address();
writeFileSync(process.env.SIDEEYE_RUNTIME, JSON.stringify({ version: 1, addr: "127.0.0.1:" + addr.port, token }), { mode: 0o600 });

const handlers = {};
let widget = null;
ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
const ctx = {
  mode: "tui",
  hasUI: true,
  ui: {
    setWidget(_id, factory) { if (factory) widget = factory({ requestRender() {} }); },
    notify() {},
  },
};
handlers.session_start({}, ctx);
await new Promise((r) => setTimeout(r, 120));

const rendered = widget.render(40);
const extWidths = rendered.map((l) => __ansiDisplayWidth(l));
const nodeWidths = rendered.map((l) => getStringWidth(l));
const allReset = rendered.every((l) => l.endsWith("\x1b[0m"));
const edgeNoOrphanWarn = !stripVTControlCharacters(rendered[2]).includes("\u26a0");
const directWidthCheck = {
  check: __ansiDisplayWidth("✅"),
  sparkle: __ansiDisplayWidth("✨"),
  cross: __ansiDisplayWidth("❌"),
  warn: __ansiDisplayWidth("⚠️"),
  trigram: __ansiDisplayWidth("☰"),
  clippedCheck: getStringWidth(__clipAnsiLine("✅".repeat(25), 40)),
  clippedRepro: getStringWidth(rendered[5]),
};

handlers.session_shutdown({}, ctx);
server.close();
process.stdout.write(JSON.stringify({ underestimates, extWidths, nodeWidths, allReset, edgeNoOrphanWarn, directWidthCheck }));
`)
		var got struct {
			Underestimates   int   `json:"underestimates"`
			ExtWidths        []int `json:"extWidths"`
			NodeWidths       []int `json:"nodeWidths"`
			AllReset         bool  `json:"allReset"`
			EdgeNoOrphanWarn bool  `json:"edgeNoOrphanWarn"`
			DirectWidthCheck struct {
				Check        int `json:"check"`
				Sparkle      int `json:"sparkle"`
				Cross        int `json:"cross"`
				Warn         int `json:"warn"`
				Trigram      int `json:"trigram"`
				ClippedCheck int `json:"clippedCheck"`
				ClippedRepro int `json:"clippedRepro"`
			} `json:"directWidthCheck"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("parse output %q: %v", out, err)
		}
		if got.Underestimates != 0 {
			t.Fatalf("Unicode width scan found %d underestimates vs Node 26 getStringWidth", got.Underestimates)
		}
		if len(got.ExtWidths) != 6 || len(got.NodeWidths) != 6 || !got.AllReset || !got.EdgeNoOrphanWarn {
			t.Fatalf("unexpected render result: %+v", got)
		}
		for i := range got.ExtWidths {
			if got.ExtWidths[i] > 40 || got.NodeWidths[i] > 40 {
				t.Errorf("line %d exceeded 40 cols: ext=%d node=%d", i, got.ExtWidths[i], got.NodeWidths[i])
			}
		}
		if got.DirectWidthCheck.Check != 2 || got.DirectWidthCheck.Sparkle != 2 || got.DirectWidthCheck.Cross != 2 || got.DirectWidthCheck.Warn != 2 || got.DirectWidthCheck.Trigram != 2 || got.DirectWidthCheck.ClippedCheck > 40 || got.DirectWidthCheck.ClippedRepro > 40 {
			t.Fatalf("direct emoji/trigram width check failed: %+v", got.DirectWidthCheck)
		}
	})

	// 模擬時鐘只控制輪詢。等真實 loopback 請求結束後才前進，避免慢機器讀到舊畫面。
	const waitForHTTP = `
import http from "node:http";
import { syncBuiltinESMExports } from "node:module";
const pending = new Set();
const request = http.request;
http.request = (...args) => {
  const req = request(...args);
  pending.add(req);
  req.once("close", () => pending.delete(req));
  return req;
};
syncBuiltinESMExports();
async function settleIO() {
  do {
    await Promise.all([...pending].map(req => new Promise(resolve => req.once("close", resolve))));
    await new Promise(resolve => setImmediate(resolve));
  } while (pending.size);
}
`

	// 5. turn_stop 後慢速 LLM 在 +8.5s 才產生的 4.5s murmur 必須在 25s 觀察窗內被接住。
	t.Run("turn_stop catches slow LLM murmur at +8.5s", func(t *testing.T) {
		out := runNode(t, waitForHTTP+`
import { writeFileSync } from "node:fs";
import { mock } from "node:test";
import ext from "./extension.ts";


let turnStopAt = 0;
let pollCountAfterMurmur = 0;
const token = "t".repeat(40);
const server = http.createServer((req, res) => {
  if (req.url === "/v1/health") {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: true }));
    return;
  }
  if (req.url?.startsWith("/v1/tui-state")) {
    const now = Date.now();
    const dt = turnStopAt > 0 ? now - turnStopAt : -1;
    res.writeHead(200, { "content-type": "application/json" });
    if (dt >= 8500 && dt < 13000) {
      pollCountAfterMurmur++;
      res.end(JSON.stringify({
        rev: 3,
        mood: "calm",
        lines: ["\x1b[38;2;125;211;182m慢速模型點評捕捉成功\x1b[0m"],
        bubble: { kind: "murmur", text: "慢速模型點評捕捉成功", expires_at: new Date(turnStopAt + 13000).toISOString() },
      }));
      return;
    }
    // 模擬 +1s 時 working 結束造成 rev 變動，但不應提早終止 25s 觀察窗。
    const rev = dt >= 1000 && dt < 8500 ? 2 : 1;
    res.end(JSON.stringify({ rev, mood: "calm", lines: ["\x1b[0m待機\x1b[0m"], bubble: { kind: "" } }));
    return;
  }
  res.writeHead(204);
  res.end();
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const addr = server.address();
writeFileSync(process.env.SIDEEYE_RUNTIME, JSON.stringify({ version: 1, addr: "127.0.0.1:" + addr.port, token }), { mode: 0o600 });

mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_700_000_000_000 });
const handlers = {};
let widget = null;
ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
const ctx = {
  mode: "tui",
  hasUI: true,
  ui: {
    setWidget(_id, factory) { if (factory) widget = factory({ requestRender() {} }); },
    notify() {},
  },
};

handlers.session_start({}, ctx);
await settleIO();

turnStopAt = Date.now();
handlers.agent_end({}, ctx);
await settleIO();

let caughtAtMs = -1;
// 每次步進 100ms（小於 STATE_TIMEOUT_MS=150ms），讓 loopback HTTP 在 timeout 前正常完成。
for (let elapsed = 0; elapsed < 12500; elapsed += 100) {
  mock.timers.tick(100);
  await settleIO();
  const rendered = widget.render(80).join("\n");
  if (rendered.includes("慢速模型點評捕捉成功")) {
    caughtAtMs = Date.now() - turnStopAt;
    break;
  }
}

handlers.session_shutdown({}, ctx);
mock.timers.reset();
server.close();
process.stdout.write(JSON.stringify({ caughtAtMs, pollCountAfterMurmur }));
`)
		var got struct {
			CaughtAtMs           int `json:"caughtAtMs"`
			PollCountAfterMurmur int `json:"pollCountAfterMurmur"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("parse output %q: %v", out, err)
		}
		if got.CaughtAtMs < 8500 || got.CaughtAtMs >= 13000 {
			t.Fatalf("slow LLM +8.5s murmur was not caught in window: %+v", got)
		}
	})

	// 5b. 帶著舊 murmur 進入 turn_stop：+0.8s working 切換與 +2.2s 舊 murmur 過期導致 rev++，
	// 絕不得提早結束 25 秒觀察窗，必須抓到 +8.0s 出現、+12.0s 消失的新 murmur。
	t.Run("turn_stop keeps watch window across old murmur expiry and catches +8.0s new murmur", func(t *testing.T) {
		out := runNode(t, waitForHTTP+`
import { writeFileSync } from "node:fs";
import { mock } from "node:test";
import ext from "./extension.ts";


let turnStopAt = 0;
const token = "t".repeat(40);
const server = http.createServer((req, res) => {
  if (req.url === "/v1/health") {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: true }));
    return;
  }
  if (req.url?.startsWith("/v1/tui-state")) {
    const now = Date.now();
    const dt = turnStopAt > 0 ? now - turnStopAt : -1;
    res.writeHead(200, { "content-type": "application/json" });
    if (dt < 0) {
      res.end(JSON.stringify({
        rev: 1,
        mood: "calm",
        working: true,
        lines: ["\x1b[38;2;125;211;182m上一輪舊碎念\x1b[0m"],
        bubble: { kind: "murmur", text: "上一輪舊碎念" },
      }));
      return;
    }
    if (dt < 800) {
      res.end(JSON.stringify({
        rev: 1,
        mood: "calm",
        working: true,
        lines: ["\x1b[38;2;125;211;182m上一輪舊碎念\x1b[0m"],
        bubble: { kind: "murmur", text: "上一輪舊碎念", expires_at: new Date(turnStopAt + 2200).toISOString() },
      }));
      return;
    }
    if (dt < 2200) {
      // +0.8s working 結束讓 rev++，此時舊 murmur 仍在畫面上。
      res.end(JSON.stringify({
        rev: 2,
        mood: "calm",
        working: false,
        lines: ["\x1b[38;2;125;211;182m上一輪舊碎念\x1b[0m"],
        bubble: { kind: "murmur", text: "上一輪舊碎念", expires_at: new Date(turnStopAt + 2200).toISOString() },
      }));
      return;
    }
    if (dt < 8000) {
      // +2.2s 舊 murmur 過期消失，rev 再次遞增。
      res.end(JSON.stringify({ rev: 3, mood: "calm", lines: ["\x1b[0m待機\x1b[0m"], bubble: { kind: "" } }));
      return;
    }
    if (dt < 12000) {
      // +8.0s 新 murmur 出現，+12.0s 消失。
      res.end(JSON.stringify({
        rev: 4,
        mood: "calm",
        lines: ["\x1b[38;2;125;211;182m本輪新碎念精準捕獲\x1b[0m"],
        bubble: { kind: "murmur", text: "本輪新碎念精準捕獲", expires_at: new Date(turnStopAt + 12000).toISOString() },
      }));
      return;
    }
    res.end(JSON.stringify({ rev: 5, mood: "calm", lines: ["\x1b[0m待機\x1b[0m"], bubble: { kind: "" } }));
    return;
  }
  res.writeHead(204);
  res.end();
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const addr = server.address();
writeFileSync(process.env.SIDEEYE_RUNTIME, JSON.stringify({ version: 1, addr: "127.0.0.1:" + addr.port, token }), { mode: 0o600 });

mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_700_000_000_000 });
const handlers = {};
let widget = null;
ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
const ctx = {
  mode: "tui",
  hasUI: true,
  ui: {
    setWidget(_id, factory) { if (factory) widget = factory({ requestRender() {} }); },
    notify() {},
  },
};

handlers.session_start({}, ctx);
await settleIO();
const hadOldMurmur = widget.render(80).join("\n").includes("上一輪舊碎念");

turnStopAt = Date.now();
handlers.agent_end({}, ctx);
await settleIO();

let caughtAtMs = -1;
for (let elapsed = 0; elapsed < 12000; elapsed += 100) {
  mock.timers.tick(100);
  await settleIO();
  if (widget.render(80).join("\n").includes("本輪新碎念精準捕獲")) {
    caughtAtMs = Date.now() - turnStopAt;
    break;
  }
}

handlers.session_shutdown({}, ctx);
mock.timers.reset();
server.close();
process.stdout.write(JSON.stringify({ hadOldMurmur, caughtAtMs }));
`)
		var got struct {
			HadOldMurmur bool `json:"hadOldMurmur"`
			CaughtAtMs   int  `json:"caughtAtMs"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("parse output %q: %v", out, err)
		}
		if !got.HadOldMurmur || got.CaughtAtMs < 8000 || got.CaughtAtMs >= 12000 {
			t.Fatalf("turn_stop after old murmur expiry failed to catch +8.0s new murmur: %+v", got)
		}
	})

	// 6. 收到 murmur 後服務斷線（直接 render、hide->show 且首次 HTTP 失敗、以及 session_shutdown->session_start 重掛），
	// 20 秒後皆絕不得再吐出過期氣泡。
	t.Run("disconnect clears expired transient murmur cache after 20s", func(t *testing.T) {
		out := runNode(t, waitForHTTP+`
import { unlinkSync, writeFileSync } from "node:fs";
import { mock } from "node:test";
import ext from "./extension.ts";


async function runDisconnectCase(modeKind) {
  const token = "t".repeat(40);
  const server = http.createServer((req, res) => {
    if (req.url === "/v1/health") {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    if (req.url?.startsWith("/v1/tui-state")) {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({
        rev: 1,
        mood: "calm",
        lines: ["\x1b[38;2;125;211;182m斷線前碎念\x1b[0m"],
        bubble: { kind: "murmur", text: "斷線前碎念" },
      }));
      return;
    }
    res.writeHead(204);
    res.end();
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  const addr = server.address();
  writeFileSync(process.env.SIDEEYE_RUNTIME, JSON.stringify({ version: 1, addr: "127.0.0.1:" + addr.port, token }), { mode: 0o600 });

  mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_700_000_000_000 });
  const handlers = {};
  const commands = {};
  let widget = null;
  let renderRequests = 0;
  ext({
    on(name, fn) { handlers[name] = fn; },
    registerCommand(name, spec) { commands[name] = spec; },
  });
  const ctx = {
    mode: "tui",
    hasUI: true,
    ui: {
      setWidget(_id, factory) { widget = factory ? factory({ requestRender() { renderRequests++; } }) : null; },
      notify() {},
    },
  };

  handlers.session_start({}, ctx);
  await settleIO();
  const initialHasMurmur = widget.render(80).join("\n").includes("斷線前碎念");

  if (modeKind === "hide_show") {
    await commands.sideeye.handler("hide", ctx);
  } else if (modeKind === "remount") {
    handlers.session_shutdown({}, ctx);
  }

  // 模擬 sideeye serve 停止。
  await new Promise((r) => server.close(r));
  if (modeKind === "unlink") {
    try { unlinkSync(process.env.SIDEEYE_RUNTIME); } catch {}
  }

  for (let i = 0; i < 4; i++) {
    mock.timers.tick(5000);
    await settleIO();
  }

  if (modeKind === "hide_show") {
    const showPromise = commands.sideeye.handler("show", ctx);
    await settleIO();
    mock.timers.tick(200);
    await settleIO();
    await showPromise;
  } else if (modeKind === "remount") {
    handlers.session_start({}, ctx);
    await settleIO();
    mock.timers.tick(200);
    await settleIO();
  }

  const after20s = widget ? widget.render(80).join("\n") : "";

  handlers.session_shutdown({}, ctx);
  mock.timers.reset();
  return { initialHasMurmur, after20sHasMurmur: after20s.includes("斷線前碎念"), renderRequests };
}

const withUnlink = await runDisconnectCase("unlink");
const withoutUnlink = await runDisconnectCase("http_fail");
const hideShow = await runDisconnectCase("hide_show");
const remount = await runDisconnectCase("remount");
process.stdout.write(JSON.stringify({ withUnlink, withoutUnlink, hideShow, remount }));
`)
		var got struct {
			WithUnlink struct {
				InitialHasMurmur  bool `json:"initialHasMurmur"`
				After20sHasMurmur bool `json:"after20sHasMurmur"`
				RenderRequests    int  `json:"renderRequests"`
			} `json:"withUnlink"`
			WithoutUnlink struct {
				InitialHasMurmur  bool `json:"initialHasMurmur"`
				After20sHasMurmur bool `json:"after20sHasMurmur"`
				RenderRequests    int  `json:"renderRequests"`
			} `json:"withoutUnlink"`
			HideShow struct {
				InitialHasMurmur  bool `json:"initialHasMurmur"`
				After20sHasMurmur bool `json:"after20sHasMurmur"`
				RenderRequests    int  `json:"renderRequests"`
			} `json:"hideShow"`
			Remount struct {
				InitialHasMurmur  bool `json:"initialHasMurmur"`
				After20sHasMurmur bool `json:"after20sHasMurmur"`
				RenderRequests    int  `json:"renderRequests"`
			} `json:"remount"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("parse output %q: %v", out, err)
		}
		if !got.WithUnlink.InitialHasMurmur || got.WithUnlink.After20sHasMurmur {
			t.Fatalf("disconnect with runtime removal failed: %+v", got.WithUnlink)
		}
		if !got.WithoutUnlink.InitialHasMurmur || got.WithoutUnlink.After20sHasMurmur {
			t.Fatalf("disconnect without runtime removal failed: %+v", got.WithoutUnlink)
		}
		if !got.HideShow.InitialHasMurmur || got.HideShow.After20sHasMurmur {
			t.Fatalf("disconnect hide->show failed: %+v", got.HideShow)
		}
		if !got.Remount.InitialHasMurmur || got.Remount.After20sHasMurmur {
			t.Fatalf("disconnect remount failed: %+v", got.Remount)
		}
	})

	// 7. 斷線退避期間以 50 FPS 連續呼叫 render(80) 持續 2 秒（共 100 次），
	// clearStaleCache 不得歸零寬度追蹤，render 額外觸發的 HTTP 請求數必須嚴格為 0，且退避期滿後恢復輪詢。
	t.Run("disconnect 50fps render triggers zero extra HTTP requests", func(t *testing.T) {
		out := runNode(t, waitForHTTP+`
import { writeFileSync } from "node:fs";
import { mock } from "node:test";
import ext from "./extension.ts";


let failMode = false;
let tuiStateHits = 0;
let lastCols = 0;
const token = "t".repeat(40);
const server = http.createServer((req, res) => {
  if (req.url === "/v1/health") {
    res.writeHead(failMode ? 503 : 200, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: !failMode }));
    return;
  }
  if (req.url?.startsWith("/v1/tui-state")) {
    tuiStateHits++;
    const u = new URL(req.url, "http://127.0.0.1");
    lastCols = Number(u.searchParams.get("cols") || 0);
    if (failMode) {
      res.writeHead(503, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: "unavailable" }));
      return;
    }
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ rev: 2, mood: "calm", lines: ["\x1b[0m連線正常\x1b[0m"], bubble: { kind: "" } }));
    return;
  }
  res.writeHead(204);
  res.end();
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const addr = server.address();
writeFileSync(process.env.SIDEEYE_RUNTIME, JSON.stringify({ version: 1, addr: "127.0.0.1:" + addr.port, token }), { mode: 0o600 });

mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_700_000_000_000 });
const handlers = {};
let widget = null;
ext({ on(name, fn) { handlers[name] = fn; }, registerCommand() {} });
const ctx = {
  mode: "tui",
  hasUI: true,
  ui: {
    setWidget(_id, factory) { if (factory) widget = factory({ requestRender() {} }); },
    notify() {},
  },
};

handlers.session_start({}, ctx);
await settleIO();
const initialRendered = widget.render(80).join("\n");

// 切換為斷線失敗狀態，跑兩輪輪詢觸發 clearStaleCache(true) 並進入 4s 退避。
failMode = true;
mock.timers.tick(5000);
await settleIO();
mock.timers.tick(5000);
await settleIO();
const clearedLines = widget.render(80).length;

// 剛完成第 2 次失敗並排入 4000ms 退避計時器：以 50 FPS（每 20ms）呼叫 render(80) 持續 2 秒（100 次）。
const hitsBefore50FPS = tuiStateHits;
for (let i = 0; i < 100; i++) {
  mock.timers.tick(20);
  await settleIO();
  widget.render(80);
}
const extraHitsFixedWidth = tuiStateHits - hitsBefore50FPS;

// 斷線退避窗內（累計 2000ms..2500ms < 4000ms）變更寬度為 60，也絕不得繞過退避立刻打 HTTP。
for (let i = 0; i < 25; i++) {
  mock.timers.tick(20);
  await settleIO();
  widget.render(60);
}
const extraHitsAfterResize = tuiStateHits - hitsBefore50FPS;

// 恢復服務並前進超過 4000ms 退避期，應由既有輪詢計時器發起恰好 1 次重連並帶上新寬度 60。
failMode = false;
for (let elapsed = 0; elapsed < 1600; elapsed += 100) {
  mock.timers.tick(100);
  await settleIO();
}
const hitsAfterBackoff = tuiStateHits - hitsBefore50FPS;
const recoveredText = widget.render(60).join("\n");

handlers.session_shutdown({}, ctx);
mock.timers.reset();
server.close();
process.stdout.write(JSON.stringify({
  initialOK: initialRendered.includes("連線正常"),
  clearedLines,
  extraHitsFixedWidth,
  extraHitsAfterResize,
  hitsAfterBackoff,
  lastCols,
  recoveredOK: recoveredText.includes("連線正常"),
}));
`)
		var got struct {
			InitialOK            bool `json:"initialOK"`
			ClearedLines         int  `json:"clearedLines"`
			ExtraHitsFixedWidth  int  `json:"extraHitsFixedWidth"`
			ExtraHitsAfterResize int  `json:"extraHitsAfterResize"`
			HitsAfterBackoff     int  `json:"hitsAfterBackoff"`
			LastCols             int  `json:"lastCols"`
			RecoveredOK          bool `json:"recoveredOK"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("parse output %q: %v", out, err)
		}
		if !got.InitialOK || got.ClearedLines != 0 {
			t.Fatalf("expected initial render then cleared cache on disconnect: %+v", got)
		}
		if got.ExtraHitsFixedWidth != 0 {
			t.Fatalf("50 FPS render(80) during disconnect triggered %d extra HTTP requests, want 0", got.ExtraHitsFixedWidth)
		}
		if got.ExtraHitsAfterResize != 0 {
			t.Fatalf("width change during disconnect backoff triggered %d extra HTTP requests, want 0", got.ExtraHitsAfterResize)
		}
		if got.HitsAfterBackoff != 1 || got.LastCols != 60 || !got.RecoveredOK {
			t.Fatalf("reconnect after disconnect backoff failed: %+v", got)
		}
	})
}
