package setup

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// 合成脫敏的 settings.json：含未知頂層欄位、第三方 hook 與 matcher。
const claudeFixture = `{
  "permissions": {"allow": ["Bash(go test:*)"], "deny": []},
  "env": {"EXAMPLE": "1"},
  "theme": "dark",
  "mcpServers": {"demo": {"command": "demo-server", "args": ["--x"]}},
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": ": orca-agent-hook-form=1; orca hooks pre-tool", "timeout": 10}]}
    ],
    "PostToolUse": [
      {"matcher": "Edit|Write", "hooks": [{"type": "command", "command": "other-tool fmt", "timeout": 5}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": ": orca-agent-hook-form=1; orca hooks stop", "timeout": 10}]}
    ]
  }
}`

func writeSettings(t *testing.T, content string) (home, path string) {
	t.Helper()
	home = t.TempDir()
	path = filepath.Join(home, "settings.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, path
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestClaudeInstallPreservesEverythingAndIsIdempotent(t *testing.T) {
	home, path := writeSettings(t, claudeFixture)
	first, err := SideEyeClaudeHooks(home, false, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Changed || first.Path != path || first.Backup != path+".sideeye.bak" {
		t.Fatalf("first = %+v", first)
	}
	if string(readFile(t, path+".sideeye.bak")) != claudeFixture {
		t.Fatal(".sideeye.bak 必須是原檔內容")
	}
	after := decode(t, readFile(t, path)).(map[string]any)
	before := decode(t, []byte(claudeFixture)).(map[string]any)
	for _, key := range []string{"permissions", "env", "theme", "mcpServers"} {
		if !reflect.DeepEqual(after[key], before[key]) {
			t.Errorf("頂層欄位 %s 被改動", key)
		}
	}
	hooks := after["hooks"].(map[string]any)
	origHooks := before["hooks"].(map[string]any)
	// 既有項目順序與 matcher 原樣在前，SideEye 群組只在尾端 append。
	for _, event := range []string{"PreToolUse", "PostToolUse", "Stop"} {
		got := hooks[event].([]any)
		orig := origHooks[event].([]any)
		if !reflect.DeepEqual(got[:len(orig)], orig) || len(got) != len(orig)+boolInt(event != "PreToolUse") {
			t.Errorf("%s = %v", event, got)
		}
	}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "Stop", "SessionEnd"} {
		if !strings.Contains(string(readFile(t, path)), "--source claude --event "+eventFlag(event)) {
			t.Errorf("缺少 %s 的 SideEye hook", event)
		}
	}
	if _, ok := hooks["SubagentStop"]; ok {
		t.Error("SubagentStop 只在 adapter 對應，不可安裝")
	}

	installed := readFile(t, path)
	tail, prefix := "2>/dev/null || true", HookFormPrefix
	if runtime.GOOS == "windows" {
		tail, prefix = "2>$null", HookFormPrefixPS
	}
	if !strings.Contains(string(installed), tail) || strings.Contains(string(installed), `\u003e`) {
		t.Error("命令中的 > 不應被 HTML 跳脫")
	}
	if !strings.HasPrefix(string(installed), "{\n  \"") || !strings.HasSuffix(string(installed), "}") {
		t.Errorf("settings.json 應為縮排格式並保留原檔無結尾換行：%.40q", installed)
	}
	second, err := SideEyeClaudeHooks(home, false, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if second.Changed || string(readFile(t, path)) != string(installed) {
		t.Fatalf("重複 setup 必須冪等：%+v", second)
	}
	if n := strings.Count(string(readFile(t, path)), prefix); n != len(Options{}.claudeHooks()) {
		t.Fatalf("SideEye 認領項目 = %d，預期 %d", n, len(Options{}.claudeHooks()))
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func eventFlag(event string) string {
	return map[string]string{
		"SessionStart": "session_start", "UserPromptSubmit": "prompt_submit", "PostToolUse": "tool_step",
		"Stop": "stop", "SessionEnd": "session_end",
	}[event]
}

func TestClaudeCommandsAreZeroBlocking(t *testing.T) {
	for _, h := range (Options{GOOS: "windows"}).claudeHooks() {
		if h.Shell != "powershell" || !strings.HasPrefix(h.Command, HookFormPrefixPS+" & ") || !strings.HasSuffix(h.Command, " 2>$null") || strings.Count(h.Command, "&") != 1 {
			t.Errorf("invalid PowerShell command: %s", h.Command)
		}
	}
	for _, h := range (Options{GOOS: "linux"}).claudeHooks() {
		if !strings.HasPrefix(h.Command, HookFormPrefix) || !strings.HasSuffix(h.Command, " 2>/dev/null || true") {
			t.Errorf("%s 命令缺少標記或零阻斷尾巴：%s", h.Event, h.Command)
		}
		if strings.Contains(strings.ReplaceAll(h.Command, "||", ""), "&") {
			t.Errorf("%s 不可背景化（stdin 會被導向 /dev/null）：%s", h.Event, h.Command)
		}
	}
}

func TestClaudeRemoveIsPrecise(t *testing.T) {
	home, path := writeSettings(t, claudeFixture)
	if _, err := SideEyeClaudeHooks(home, false, Options{}); err != nil {
		t.Fatal(err)
	}
	res, err := SideEyeClaudeHooks(home, true, Options{})
	if err != nil || !res.Changed {
		t.Fatalf("remove = %+v, %v", res, err)
	}
	if !reflect.DeepEqual(decode(t, readFile(t, path)), decode(t, []byte(claudeFixture))) {
		t.Fatalf("移除後語意必須等於原檔：%s", readFile(t, path))
	}
	again, err := SideEyeClaudeHooks(home, true, Options{})
	if err != nil || again.Changed {
		t.Fatalf("重複移除 = %+v, %v", again, err)
	}
}

func TestClaudeRemoveKeepsForeignHookInSameGroup(t *testing.T) {
	mixed := `{"hooks":{"Stop":[{"matcher":"x","hooks":[
		{"type":"command","command":"keep-me"},
		{"type":"command","command":"` + Options{}.command(hostPOSIX, "emit --source claude --event stop 2>/dev/null || true") + `"}]}]},"theme":"dark"}`
	home, path := writeSettings(t, mixed)
	if _, err := SideEyeClaudeHooks(home, true, Options{}); err != nil {
		t.Fatal(err)
	}
	want := `{"hooks":{"Stop":[{"matcher":"x","hooks":[{"type":"command","command":"keep-me"}]}]},"theme":"dark"}`
	if !reflect.DeepEqual(decode(t, readFile(t, path)), decode(t, []byte(want))) {
		t.Fatalf("got %s", readFile(t, path))
	}
}

func TestClaudeClaimsOnlyExactPrefix(t *testing.T) {
	lookalike := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo : sideeye-hook-form=1; later"}]}]}}`
	home, path := writeSettings(t, lookalike)
	if _, err := SideEyeClaudeHooks(home, true, Options{}); err != nil {
		t.Fatal(err)
	}
	if string(readFile(t, path)) != lookalike {
		t.Fatal("非前綴的相似字串不可被認領")
	}
}

func TestClaudeInvalidJSONAbortsWithoutWrites(t *testing.T) {
	for name, content := range map[string]string{
		"broken":       `{"hooks": {`,
		"not object":   `[1,2]`,
		"hooks array":  `{"hooks":[]}`,
		"event object": `{"hooks":{"Stop":{}}}`,
	} {
		home, path := writeSettings(t, content)
		for _, remove := range []bool{false, true} {
			if _, err := SideEyeClaudeHooks(home, remove, Options{}); err == nil {
				t.Fatalf("%s remove=%v 應回報錯誤", name, remove)
			}
			if string(readFile(t, path)) != content {
				t.Fatalf("%s 原檔被改動", name)
			}
			if _, err := os.Stat(path + ".sideeye.bak"); !os.IsNotExist(err) {
				t.Fatalf("%s 不應產生備份", name)
			}
		}
	}
}

func TestClaudeCreatesMissingFileAndRemoveIsNoop(t *testing.T) {
	home := filepath.Join(t.TempDir(), "claude")
	res, err := SideEyeClaudeHooks(home, true, Options{})
	if err != nil || res.Changed {
		t.Fatalf("缺檔移除 = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(home, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("移除不應建立檔案")
	}
	res, err = SideEyeClaudeHooks(home, false, Options{})
	if err != nil || !res.Changed || res.Backup != "" {
		t.Fatalf("新建 = %+v, %v", res, err)
	}
	top := decode(t, readFile(t, res.Path)).(map[string]any)
	if len(top["hooks"].(map[string]any)) != len(Options{}.claudeHooks()) {
		t.Fatalf("hooks = %v", top["hooks"])
	}
}

func TestClaudeRejectsEmptyHomeAndResolvesEnv(t *testing.T) {
	if _, err := SideEyeClaudeHooks("", false, Options{}); err == nil {
		t.Fatal("空目錄應被拒絕")
	}
	custom := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", custom)
	if got := ClaudeHome(); got != custom {
		t.Fatalf("ClaudeHome = %q", got)
	}
	fakeHome := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	if got := ClaudeHome(); got != filepath.Join(fakeHome, ".claude") {
		t.Fatalf("ClaudeHome fallback = %q", got)
	}
}
