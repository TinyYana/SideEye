package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestQuoteExecutableAndParseBack(t *testing.T) {
	cases := []struct{ goos, path, want string }{
		{"darwin", "/opt/dev/.local/bin/sideeye", "/opt/dev/.local/bin/sideeye"},
		{"linux", "/opt/side-eye_1.0/bin/sideeye", "/opt/side-eye_1.0/bin/sideeye"},
		{"darwin", "/opt/dev/My Tools/sideeye", "'/opt/dev/My Tools/sideeye'"},
		{"darwin", "/opt/o'brien/bin/sideeye", `'/opt/o'\''brien/bin/sideeye'`},
		{"linux", "/tmp/a$b/`c`/sideeye", "'/tmp/a$b/`c`/sideeye'"},
		{"windows", `C:\dev\bin\sideeye.exe`, `C:\dev\bin\sideeye.exe`},
		{"windows", `C:\Program Files\SideEye\sideeye.exe`, `"C:\Program Files\SideEye\sideeye.exe"`},
	}
	for _, c := range cases {
		got := quoteExecutable(c.path, c.goos)
		if got != c.want {
			t.Errorf("%s %q：引用結果 %s，預期 %s", c.goos, c.path, got, c.want)
		}
		cmd := Options{Executable: c.path, GOOS: c.goos}.command("emit --source codex --event stop")
		if back, ok := ExecutableOf(cmd); !ok || back != c.path {
			t.Errorf("%s %q：反解得到 %q（ok=%v）", c.goos, c.path, back, ok)
		}
	}
	if exe, ok := ExecutableOf(Options{}.command("emit")); !ok || exe != "sideeye" {
		t.Errorf("裸命令反解 = %q，%v", exe, ok)
	}
	for _, other := range []string{"sideeye emit", ": orca-agent-hook-form=2; orca hooks x", `: sideeye-hook-form=1; 'unterminated`} {
		if _, ok := ExecutableOf(other); ok {
			t.Errorf("%q 不是 SideEye 命令，不該反解", other)
		}
	}
}

// 含空白的路徑寫進 hooks.json 後，命令仍以單一個 shell 字呼叫該檔案；dir 與 emit 子命令之後的參數完整保留。
func TestInstallWritesAbsoluteExecutable(t *testing.T) {
	exe := "/opt/dev/My Tools/sideeye"
	opts := Options{Executable: exe, GOOS: "darwin"}
	dir := t.TempDir()
	if _, err := SideEyeCodexHooks(dir, false, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := SideEyeClaudeHooks(dir, false, opts); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"hooks.json", "settings.json"} {
		got := readFile(t, filepath.Join(dir, f))
		if !strings.Contains(string(got), `'/opt/dev/My Tools/sideeye' emit --source`) {
			t.Errorf("%s 缺少引用後的絕對路徑：%s", f, got)
		}
		if strings.Contains(string(got), ": sideeye-hook-form=1; sideeye emit") {
			t.Errorf("%s 不該再有裸命令", f)
		}
	}
}

const upgradeFixture = `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": ": orca-agent-hook-form=2; orca hooks session-start", "timeout": 10}]},
      {"hooks": [{"type": "command", "command": ": sideeye-hook-form=1; sideeye emit --source codex --event session_start", "timeout": 10}]}
    ],
    "Stop": [
      {"hooks": [
        {"type": "command", "command": "my-own-stop-hook", "timeout": 5},
        {"type": "command", "command": ": sideeye-hook-form=1; sideeye emit --source codex --event stop", "timeout": 10}
      ]},
      {"hooks": [{"type": "command", "command": ": sideeye-hook-form=1; sideeye emit --source codex --event stop", "timeout": 10}]}
    ]
  }
}`

type hookEntry struct {
	Command string `json:"command"`
}

func commandsOf(t *testing.T, path, event string) []string {
	t.Helper()
	var top struct {
		Hooks map[string][]struct {
			Hooks []hookEntry `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(readFile(t, path), &top); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, g := range top.Hooks[event] {
		for _, h := range g.Hooks {
			out = append(out, h.Command)
		}
	}
	return out
}

// 舊版裸命令的 SideEye hook 要原地升級成絕對路徑，不能留下新舊兩筆；重複的舊項目一併收掉，
// Orca 與使用者自己的 hook 順序與內容不變，再跑一次不再改動。
func TestUpgradeBareCommandInPlaceWithoutDuplicates(t *testing.T) {
	path := writeHooks(t, upgradeFixture)
	dir := filepath.Dir(path)
	opts := Options{Executable: "/opt/dev/My Tools/sideeye", GOOS: "darwin"}
	res, err := SideEyeCodexHooks(dir, false, opts)
	if err != nil || !res.Changed {
		t.Fatalf("升級應有變更：%+v %v", res, err)
	}
	wantStart := opts.command("emit --source codex --event session_start")
	wantStop := opts.command("emit --source codex --event stop")
	if got := commandsOf(t, path, "SessionStart"); !reflect.DeepEqual(got, []string{": orca-agent-hook-form=2; orca hooks session-start", wantStart}) {
		t.Errorf("SessionStart 應原地升級且 Orca 不動：%q", got)
	}
	if got := commandsOf(t, path, "Stop"); !reflect.DeepEqual(got, []string{"my-own-stop-hook", wantStop}) {
		t.Errorf("Stop 應只剩使用者 hook 與一筆新命令：%q", got)
	}
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse"} {
		if got := commandsOf(t, path, ev); len(got) != 1 {
			t.Errorf("%s 應新增一筆：%q", ev, got)
		}
	}
	before := readFile(t, path)
	again, err := SideEyeCodexHooks(dir, false, opts)
	if err != nil || again.Changed || !reflect.DeepEqual(before, readFile(t, path)) {
		t.Fatalf("第二次安裝應完全不變：%+v %v", again, err)
	}
	// 換路徑（例如重新安裝到別處）也是原地改寫，不新增。
	moved := Options{Executable: "/opt/sideeye/bin/sideeye", GOOS: "darwin"}
	if _, err := SideEyeCodexHooks(dir, false, moved); err != nil {
		t.Fatal(err)
	}
	if got := commandsOf(t, path, "Stop"); !reflect.DeepEqual(got, []string{"my-own-stop-hook", moved.command("emit --source codex --event stop")}) {
		t.Errorf("換路徑後仍只能有一筆：%q", got)
	}
}

// --remove 同時清掉舊版裸命令與新版絕對路徑，Orca 與使用者 hook 一個不少。
func TestRemoveClearsOldAndNewKeepsForeignHooks(t *testing.T) {
	path := writeHooks(t, upgradeFixture)
	dir := filepath.Dir(path)
	if _, err := SideEyeCodexHooks(dir, true, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := commandsOf(t, path, "SessionStart"); !reflect.DeepEqual(got, []string{": orca-agent-hook-form=2; orca hooks session-start"}) {
		t.Errorf("舊版移除後 Orca 要留下：%q", got)
	}
	if got := commandsOf(t, path, "Stop"); !reflect.DeepEqual(got, []string{"my-own-stop-hook"}) {
		t.Errorf("舊版移除後使用者 hook 要留下：%q", got)
	}

	path = writeHooks(t, upgradeFixture)
	dir = filepath.Dir(path)
	if _, err := SideEyeCodexHooks(dir, false, Options{Executable: "/opt/dev/My Tools/sideeye", GOOS: "darwin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := SideEyeCodexHooks(dir, true, Options{}); err != nil {
		t.Fatal(err)
	}
	data := string(readFile(t, path))
	if strings.Contains(data, "sideeye-hook-form=1") || !strings.Contains(data, "orca-agent-hook-form=2") || !strings.Contains(data, "my-own-stop-hook") {
		t.Errorf("新版移除後只該留下第三方 hook：%s", data)
	}
}

func TestResolveExecutableIsAbsolute(t *testing.T) {
	if exe := ResolveExecutable(); exe == "" || !filepath.IsAbs(exe) {
		t.Fatalf("測試執行檔應解析成絕對路徑：%q", exe)
	}
	if _, err := os.Stat(ResolveExecutable()); err != nil {
		t.Fatal(err)
	}
}
