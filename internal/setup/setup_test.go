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
