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
	"strings"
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
				if strings.HasPrefix(h.Command, HookFormPrefix) {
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
		if strings.HasPrefix(h.Command, HookFormPrefix) {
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

func TestCodexPreservesSymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles-hooks.json")
	if err := os.WriteFile(target, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "hooks.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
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
	if !bytes.Contains(got, []byte(HookFormPrefix)) {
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
	if err := os.Symlink(filepath.Join(dir, "missing.json"), link); err != nil {
		t.Fatal(err)
	}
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
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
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

	// 建立假的可執行 sideeye 腳本，每次被 spawn 時追加一行紀錄檔。
	spawnLog := filepath.Join(dir, "spawns.log")
	fakeBin := filepath.Join(dir, "fake-sideeye.sh")
	script := "#!/bin/sh\necho \"$@\" >> \"" + spawnLog + "\"\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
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
		cmd := exec.CommandContext(ctx, node, "--experimental-strip-types", runner)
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
			"SIDEEYE_BIN="+fakeBin,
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
}
