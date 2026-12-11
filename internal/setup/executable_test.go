package setup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestQuoteExecutableAndParseBack(t *testing.T) {
	cases := []struct {
		goos       string
		host       hookHost
		path       string
		wantExeArg string // 命令裡 exe 的寫法
		wantBack   string // ExecutableOf 反解結果
	}{
		{"darwin", hostPOSIX, "/opt/dev/.local/bin/sideeye", "/opt/dev/.local/bin/sideeye", "/opt/dev/.local/bin/sideeye"},
		{"linux", hostPOSIX, "/opt/side-eye_1.0/bin/sideeye", "/opt/side-eye_1.0/bin/sideeye", "/opt/side-eye_1.0/bin/sideeye"},
		{"darwin", hostPOSIX, "/opt/dev/My Tools/sideeye", "'/opt/dev/My Tools/sideeye'", "/opt/dev/My Tools/sideeye"},
		{"darwin", hostPOSIX, "/opt/o'brien/bin/sideeye", `'/opt/o'\''brien/bin/sideeye'`, "/opt/o'brien/bin/sideeye"},
		{"linux", hostPOSIX, "/tmp/a$b/`c`/sideeye", "'/tmp/a$b/`c`/sideeye'", "/tmp/a$b/`c`/sideeye"},
		// Windows 的 Codex 用 PowerShell：單引號字串、反斜線照字面，完全沒有 POSIX 語法。
		{"windows", hostPowerShell, `C:\dev\bin\sideeye.exe`, `'C:\dev\bin\sideeye.exe'`, `C:\dev\bin\sideeye.exe`},
		{"windows", hostPowerShell, `C:\Program Files\SideEye\sideeye.exe`, `'C:\Program Files\SideEye\sideeye.exe'`, `C:\Program Files\SideEye\sideeye.exe`},
		{"windows", hostPowerShell, `C:\dev\o'brien\sideeye.exe`, `'C:\dev\o''brien\sideeye.exe'`, `C:\dev\o'brien\sideeye.exe`},
		// 非 Windows 的 Codex 仍是 POSIX。
		{"darwin", hostPowerShell, "/opt/dev/My Tools/sideeye", "'/opt/dev/My Tools/sideeye'", "/opt/dev/My Tools/sideeye"},
	}
	for _, c := range cases {
		cmd := Options{Executable: c.path, GOOS: c.goos}.command(c.host, "emit --source codex --event stop")
		if want := c.wantExeArg + " emit --source codex --event stop"; !strings.HasSuffix(cmd, " "+want) {
			t.Errorf("%s %q：命令 %q 應以 %q 結尾", c.goos, c.path, cmd, want)
		}
		if back, ok := ExecutableOf(cmd); !ok || back != c.wantBack {
			t.Errorf("%s %q：反解得到 %q（ok=%v）", c.goos, c.path, back, ok)
		}
		if c.goos == "windows" && c.host == hostPowerShell {
			if strings.HasPrefix(cmd, ":") || strings.Contains(cmd, `"`) || strings.Contains(cmd, "/dev/null") {
				t.Errorf("PowerShell 命令不該含 POSIX 語法：%s", cmd)
			}
		}
	}
	if exe, ok := ExecutableOf(Options{}.command(hostPOSIX, "emit")); !ok || exe != "sideeye" {
		t.Errorf("裸命令反解 = %q，%v", exe, ok)
	}
	if exe, ok := ExecutableOf(Options{GOOS: "windows"}.command(hostPowerShell, "emit")); !ok || exe != "sideeye" {
		t.Errorf("PowerShell 裸命令反解 = %q，%v", exe, ok)
	}
	for _, other := range []string{"sideeye emit", ": orca-agent-hook-form=2; orca hooks x", `: sideeye-hook-form=1; 'unterminated`, `$null='sideeye-hook-form=1'; & 'unterminated`, `$null='other'; & x`} {
		if _, ok := ExecutableOf(other); ok {
			t.Errorf("%q 不是 SideEye 命令，不該反解", other)
		}
	}
}

// Windows 的 Codex 與 Claude Code 都不假設有 Git Bash：兩邊都是 PowerShell 語法，反斜線保留，
// Claude 的項目另外明講 shell=powershell；重複安裝冪等，--remove 精準移除。
func TestInstallWindowsHooksPowerShellAndRemove(t *testing.T) {
	for _, exe := range []string{`C:\dev\bin\sideeye.exe`, `C:\Program Files\SideEye\sideeye.exe`} {
		opts := Options{Executable: exe, GOOS: "windows"}
		dir := t.TempDir()
		for i := 0; i < 2; i++ { // 第二次必須完全不改動檔案
			rc, err := SideEyeCodexHooks(dir, false, opts)
			if err != nil {
				t.Fatal(err)
			}
			rl, err := SideEyeClaudeHooks(dir, false, opts)
			if err != nil {
				t.Fatal(err)
			}
			if i == 1 && (rc.Changed || rl.Changed) {
				t.Fatalf("第二次安裝應冪等：codex=%v claude=%v", rc.Changed, rl.Changed)
			}
		}
		codex, err := InstalledHooks(filepath.Join(dir, "hooks.json"))
		if err != nil || len(codex["Stop"]) != 1 || !strings.Contains(codex["Stop"][0], `& '`+exe+`' emit --source codex`) {
			t.Fatalf("Codex 應為 PowerShell 形式且保留反斜線：%v %v", codex, err)
		}
		claude, err := InstalledHooks(filepath.Join(dir, "settings.json"))
		if err != nil || len(claude["SessionEnd"]) != 1 {
			t.Fatalf("Claude hooks：%v %v", claude, err)
		}
		for ev, cmds := range claude {
			c := cmds[0]
			if !strings.HasPrefix(c, HookFormPrefixPS) || !strings.Contains(c, `& '`+exe+`' emit --source claude`) || strings.Contains(c, "/dev/null") || strings.Contains(c, "|| true") {
				t.Fatalf("Claude %s 在 Windows 不該含 POSIX 語法：%s", ev, c)
			}
			if got, ok := ExecutableOf(c); !ok || got != exe {
				t.Fatalf("反解 %q ok=%v", got, ok)
			}
		}
		raw := string(readFile(t, filepath.Join(dir, "settings.json")))
		if strings.Count(raw, `"shell": "powershell"`) != 5 {
			t.Fatalf("5 個 Claude hook 都應明講 shell=powershell：\n%s", raw)
		}
		if _, err := SideEyeCodexHooks(dir, true, opts); err != nil {
			t.Fatal(err)
		}
		if _, err := SideEyeClaudeHooks(dir, true, opts); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"hooks.json", "settings.json"} {
			if left, _ := InstalledHooks(filepath.Join(dir, f)); len(left) != 0 {
				t.Errorf("%s 移除後仍有 SideEye hook：%v", f, left)
			}
		}
	}
}

// 同一個 settings.json 從 POSIX 形式升級成 Windows 形式（與反向）會原地改寫，不重複、不殘留 shell 欄位。
func TestClaudeHookShellFieldFollowsPlatformOnUpgrade(t *testing.T) {
	dir := t.TempDir()
	posix := Options{Executable: "/opt/dev/bin/sideeye", GOOS: "linux"}
	win := Options{Executable: `C:\dev\sideeye.exe`, GOOS: "windows"}
	if _, err := SideEyeClaudeHooks(dir, false, posix); err != nil {
		t.Fatal(err)
	}
	if raw := string(readFile(t, filepath.Join(dir, "settings.json"))); strings.Contains(raw, `"shell"`) {
		t.Fatalf("POSIX 形式不該有 shell 欄位：\n%s", raw)
	}
	if res, err := SideEyeClaudeHooks(dir, false, win); err != nil || !res.Changed {
		t.Fatalf("升級應改寫：%+v %v", res, err)
	}
	h, _ := InstalledHooks(filepath.Join(dir, "settings.json"))
	if n := len(h["Stop"]); n != 1 || !strings.HasPrefix(h["Stop"][0], HookFormPrefixPS) {
		t.Fatalf("升級後應只有一筆 PowerShell 形式：%v", h["Stop"])
	}
	if _, err := SideEyeClaudeHooks(dir, false, posix); err != nil {
		t.Fatal(err)
	}
	raw := string(readFile(t, filepath.Join(dir, "settings.json")))
	if strings.Contains(raw, `"shell"`) || strings.Contains(raw, HookFormPrefixPS) {
		t.Fatalf("改回 POSIX 後不該殘留 PowerShell 形式或 shell 欄位：\n%s", raw)
	}
}

// HookEmit 取出 hook 實際傳給 emit 的來源與事件名；引號損壞或不是 emit 的命令回傳 false。
func TestHookEmitParsesSourceAndEvent(t *testing.T) {
	for _, c := range []struct {
		cmd, source, event string
		ok                 bool
	}{
		{Options{Executable: "/opt/dev/My Tools/sideeye"}.command(hostPOSIX, "emit --source codex --event stop"), "codex", "stop", true},
		{Options{Executable: `C:\Program Files\x\sideeye.exe`, GOOS: "windows"}.command(hostPowerShell, "emit --source claude --event tool_step 2>$null"), "claude", "tool_step", true},
		{Options{}.command(hostPOSIX, "emit --source claude --event session_end 2>/dev/null || true"), "claude", "session_end", true},
		{HookFormPrefix + " '/opt/dev/My Tools/sideeye emit --source codex --event stop", "", "", false},
		{HookFormPrefix + " /opt/dev/sideeye doctor --source codex --event stop", "", "", false},
		{HookFormPrefix + " /opt/dev/sideeye emit --source codex", "", "", false},
		{"sideeye emit --source codex --event stop", "", "", false},
	} {
		src, ev, ok := HookEmit(c.cmd)
		if src != c.source || ev != c.event || ok != c.ok {
			t.Errorf("%q → %q %q %v，預期 %q %q %v", c.cmd, src, ev, ok, c.source, c.event, c.ok)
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
	wantStart := opts.command(hostPOSIX, "emit --source codex --event session_start")
	wantStop := opts.command(hostPOSIX, "emit --source codex --event stop")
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
	if got := commandsOf(t, path, "Stop"); !reflect.DeepEqual(got, []string{"my-own-stop-hook", moved.command(hostPOSIX, "emit --source codex --event stop")}) {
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

// ParseHook 完整切分 argv：尾端引號未閉合是語法錯誤，-- 之後或多餘的參數是結構錯誤，安裝時產生的命令全數通過。
func TestParseHookFullArgvValidation(t *testing.T) {
	for _, o := range []Options{
		{Executable: "/opt/dev/My Tools/sideeye", GOOS: "linux"},
		{Executable: "/opt/o'brien/sideeye", GOOS: "darwin"},
		{Executable: `C:\Program Files\SideEye\sideeye.exe`, GOOS: "windows"},
		{GOOS: "linux"},
	} {
		for _, specs := range [][]hookSpec{o.codexHooks(), o.claudeHooks()} {
			for _, sp := range specs {
				h, err := ParseHook(sp.Command)
				if err != nil || h.Source == "" || h.Event == "" {
					t.Errorf("安裝產生的命令應通過：%q → %+v %v", sp.Command, h, err)
				}
			}
		}
	}
	base := Options{Executable: "/opt/dev/sideeye", GOOS: "linux"}.command(hostPOSIX, "emit --source codex --event stop")
	for name, c := range map[string]struct {
		cmd  string
		want error
	}{
		"尾端單引號未閉合":         {base + " 'oops", ErrHookSyntax},
		"尾端雙引號未閉合":         {base + ` "oops`, ErrHookSyntax},
		"結尾反斜線":            {base + ` \`, ErrHookSyntax},
		"旗標在 -- 之後":        {HookFormPrefix + " /opt/dev/sideeye emit -- --source codex --event stop", ErrHookStructure},
		"事件在 -- 之後":        {HookFormPrefix + " /opt/dev/sideeye emit --source codex -- --event stop", ErrHookStructure},
		"多餘尾段":             {base + " --extra x", ErrHookStructure},
		"順序錯":              {HookFormPrefix + " /opt/dev/sideeye emit --event stop --source codex", ErrHookStructure},
		"不是 emit":          {HookFormPrefix + " /opt/dev/sideeye doctor --source codex --event stop", ErrHookStructure},
		"旗標值是旗標":           {HookFormPrefix + " /opt/dev/sideeye emit --source --event stop", ErrHookStructure},
		"PowerShell 尾端未閉合": {Options{Executable: `C:\dev\sideeye.exe`, GOOS: "windows"}.command(hostPowerShell, "emit --source codex --event stop") + " 'oops", ErrHookSyntax},
		"PowerShell 缺 &":   {HookFormPrefixPS + " 'C:\\dev\\sideeye.exe' emit --source codex --event stop", ErrHookStructure},
		"不是 SideEye":       {"sideeye emit --source codex --event stop", ErrHookStructure},
	} {
		if _, err := ParseHook(c.cmd); !errors.Is(err, c.want) {
			t.Errorf("%s：%q → %v，預期 %v", name, c.cmd, err, c.want)
		}
	}
}

// 未引用的換行、命令分隔符與 shell 控制字元：shell 會把後面的內容當成另一條命令，一律拒絕；
// 引號內的同樣字元是字面值，仍然合法；PowerShell 只放行最開頭的 & 呼叫運算子。
func TestParseHookRejectsUnquotedShellMetacharacters(t *testing.T) {
	good := " /opt/dev/sideeye emit --source codex --event stop"
	for name, tail := range map[string]string{
		"未引用換行":    "\n--extra",
		"未引用 CR":   "\r--extra",
		"分號":       "; rm -rf x",
		"管線":       " | cat",
		"邏輯與":      " && echo hi",
		"背景 &":     " & echo hi",
		"重導向":      " > /tmp/x",
		"輸入重導向":    " < /tmp/x",
		"反引號替換":    " `id`",
		"錢字號展開":    " $HOME",
		"NUL":      "\x00",
		"反斜線續行":    " \\\n",
		"雙引號內命令替換": ` "$(id)"`,
		"雙引號內反引號":  " \"`id`\"",
	} {
		if _, err := ParseHook(HookFormPrefix + good + tail); !errors.Is(err, ErrHookSyntax) {
			t.Errorf("%s：%q 應為語法錯誤，得到 %v", name, tail, err)
		}
	}
	// 引號內的字面值合法。
	if h, err := ParseHook(HookFormPrefix + " '/opt/dev/a;b|c&d$e/sideeye' emit --source codex --event stop"); err != nil || h.Exe != "/opt/dev/a;b|c&d$e/sideeye" {
		t.Errorf("單引號內的特殊字元是字面值：%+v %v", h, err)
	}
	// 固定尾段合法；尾段之前或之後多出的分隔符不合法。
	if _, err := ParseHook(HookFormPrefix + good + " 2>/dev/null || true"); err != nil {
		t.Errorf("安裝時的固定尾段應合法：%v", err)
	}
	if _, err := ParseHook(HookFormPrefix + good + "; echo x 2>/dev/null || true"); !errors.Is(err, ErrHookSyntax) {
		t.Errorf("固定尾段前的分號應拒絕：%v", err)
	}
	// PowerShell：開頭 & 合法，中段未引用的分隔符拒絕。
	ps := HookFormPrefixPS + " & 'C:\\dev\\sideeye.exe' emit --source codex --event stop"
	if _, err := ParseHook(ps); err != nil {
		t.Errorf("PowerShell 的合法命令：%v", err)
	}
	if _, err := ParseHook(ps + " 2>$null"); err != nil {
		t.Errorf("PowerShell 的固定尾段：%v", err)
	}
	for name, tail := range map[string]string{"分號": "; calc", "管線": " | more", "後面的 &": " & calc", "換行": "\ncalc", "子運算式": " $(calc)"} {
		if _, err := ParseHook(ps + tail); !errors.Is(err, ErrHookSyntax) {
			t.Errorf("PowerShell %s 應為語法錯誤：%v", name, err)
		}
	}
}

// NUL 無論在引號內外都拒絕，POSIX 與 PowerShell 兩種形式一樣，而且先於引號解析。
func TestParseHookRejectsNULEvenInsideQuotes(t *testing.T) {
	posix := HookFormPrefix + " '/opt/dev/side\x00eye' emit --source codex --event stop"
	posixArg := HookFormPrefix + " /opt/dev/sideeye emit --source codex --event 'st\x00op'"
	ps := HookFormPrefixPS + " & 'C:\\dev\\side\x00eye.exe' emit --source codex --event stop"
	psArg := HookFormPrefixPS + " & 'C:\\dev\\sideeye.exe' emit --source codex --event 'st\x00op'"
	dq := HookFormPrefix + ` /opt/dev/sideeye emit --source codex --event "st` + "\x00" + `op"`
	for name, c := range map[string]string{"POSIX 單引號內": posix, "POSIX 參數單引號內": posixArg, "PowerShell 單引號內": ps, "PowerShell 參數單引號內": psArg, "雙引號內": dq} {
		if _, err := ParseHook(c); !errors.Is(err, ErrHookSyntax) {
			t.Errorf("%s：含 NUL 應為語法錯誤，得到 %v", name, err)
		}
		if _, ok := ExecutableOf(c); ok {
			t.Errorf("%s：ExecutableOf 不該接受含 NUL 的命令", name)
		}
		if _, _, ok := HookEmit(c); ok {
			t.Errorf("%s：HookEmit 不該接受含 NUL 的命令", name)
		}
	}
}
