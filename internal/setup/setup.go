// Package setup 只在使用者執行 sideeye setup 時寫入 adapter 設定。
// 所有合併都是非破壞式且冪等：不認領的命令一字不動，重複執行不產生變更。
package setup

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/TinyYana/SideEye/internal/lockfile"
)

//go:embed omp_extension.ts
var ompExtension string

// OMPExtensionSource 回傳無硬編碼執行檔路徑的 OMP 擴充原始碼，
// 供公開 Web 體驗殼把它以 -e 載入隔離的 omp 子程序，避免複製出漂移副本。
func OMPExtensionSource() []byte { return RenderOMPExtension(Options{}) }

const ompBinPlaceholder = `const SIDEEYE_BIN_DEFAULT = ""`

// RenderOMPExtension 依 Options.Executable 產生寫入 ~/.omp/agent/extensions/sideeye-omp.ts 的內容。
// 注入解析後的 sideeye 絕對路徑後，互動式 omp 找不到 PATH 時也能自動背景拉起 sideeye serve。
func RenderOMPExtension(opts Options) []byte {
	if opts.Executable == "" {
		return []byte(ompExtension)
	}
	encoded, err := json.Marshal(opts.Executable)
	if err != nil {
		return []byte(ompExtension)
	}
	return []byte(strings.Replace(ompExtension, ompBinPlaceholder, "const SIDEEYE_BIN_DEFAULT = "+string(encoded), 1))
}

// HookFormPrefix 是 SideEye 專屬的穩定識別標記。認領只做前綴完全比對，不做子字串搜尋。
const HookFormPrefix = ": sideeye-hook-form=1;"

// HookFormPrefixPS 是同一個標記的 PowerShell 寫法：`:` 開頭的 POSIX 空命令在 PowerShell 不是合法命令，
// 所以 Windows 上的 Codex hook 改用給變數賦值的形式，一樣只做前綴完全比對。
const HookFormPrefixPS = "$null='sideeye-hook-form=1';"

// hookHost 決定 hook 命令用哪一種 shell 語法。
type hookHost int

const (
	hostPOSIX      hookHost = iota // sh、bash、zsh（macOS 與 Linux 的所有宿主）
	hostPowerShell                 // Windows 上的 Codex 與 Claude Code：不假設有 Git Bash
)

func hasHookPrefix(command string) bool {
	return strings.HasPrefix(command, HookFormPrefix) || strings.HasPrefix(command, HookFormPrefixPS)
}

const hookTimeout = 10

// hookSpec 是一筆要安裝的 hook。Shell 非空時一併寫入 hook 項目的 shell 欄位，明確指定宿主用哪種 shell 執行
// （Windows 的 Claude Code 預設用 Git Bash，沒裝 Git Bash 的環境會失敗，所以明講 powershell）。
type hookSpec struct{ Event, Command, Shell string }

// bareExecutable 是解析不到絕對路徑時的退路：命令列上的 sideeye 要靠宿主的 PATH 找到。
const bareExecutable = "sideeye"

// Options 是 hooks 寫入的選項。
type Options struct {
	// Executable 是寫進 hook 的 sideeye 執行檔路徑；空字串退回裸命令 sideeye。
	// 圖形介面宿主與非互動 shell 的 PATH 常不含 ~/.local/bin，裸命令會靜默失效，
	// 所以 sideeye setup 一律傳 ResolveExecutable 的結果。
	Executable string
	// GOOS 供測試指定引用規則，空字串用 runtime.GOOS。
	GOOS string
}

// ResolveExecutable 回傳目前 sideeye 執行檔的絕對路徑（解開符號連結）；解析不到才回傳空字串。
func ResolveExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if !filepath.IsAbs(exe) {
		return ""
	}
	return exe
}

// ResolveHookExecutable 回傳適合寫入 Agent hooks 的執行檔絕對路徑。
// 在 Windows 上若從無黑窗桌面版（如 SideEye-Desktop.exe）執行，優先指向同資料夾內的 sideeye.exe，
// 找不到時才退回自身；macOS 與 Linux 直接使用解析後的自身路徑。
func ResolveHookExecutable() string {
	return resolveHookExecutable(ResolveExecutable(), runtime.GOOS, os.Stat)
}

func resolveHookExecutable(exe, goos string, stat func(string) (os.FileInfo, error)) string {
	if exe == "" || goos != "windows" {
		return exe
	}
	base := strings.ToLower(filepath.Base(exe))
	if base == "sideeye.exe" {
		return exe
	}
	sibling := filepath.Join(filepath.Dir(exe), "sideeye.exe")
	if info, err := stat(sibling); err == nil && info.Mode().IsRegular() {
		return sibling
	}
	return exe
}

func (o Options) command(host hookHost, args string) string {
	goos := o.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	ps := goos == "windows" && host == hostPowerShell
	exe := bareExecutable
	switch {
	case o.Executable == "":
	case ps:
		exe = quotePowerShell(o.Executable)
	default:
		exe = quoteExecutable(o.Executable)
	}
	if ps {
		return HookFormPrefixPS + " & " + exe + " " + args
	}
	return HookFormPrefix + " " + exe + " " + args
}

// safePath 是不必引用的字元集：一般乾淨路徑維持原樣，不加多餘引號。
var safePath = regexp.MustCompile(`^[A-Za-z0-9_./+:@%=,-]+$`)

// quoteExecutable 讓含空白或特殊字元的路徑在 POSIX shell 的 hook 命令裡仍是單一個字：
// 用單引號包起來；路徑裡的單引號先收尾、補一個跳脫的單引號、再重新開頭。
func quoteExecutable(path string) string {
	if safePath.MatchString(path) {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// quotePowerShell 用單引號字串（不展開變數、反斜線照字面），路徑裡的單引號重複一次來跳脫。
func quotePowerShell(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}

// 解析 hook 命令的兩種錯誤：語法壞掉（引號沒有閉合）與結構不是 SideEye 安裝的那一種。
var (
	ErrHookSyntax    = errors.New("hook 命令語法錯誤：引號沒有閉合，或含未引用的命令分隔符與 shell 控制字元")
	ErrHookStructure = errors.New("hook 命令結構不是 sideeye emit --source <來源> --event <事件>")
)

// ExecutableOf 取出 SideEye hook 命令裡的執行檔（第一個 shell 字）；不是 SideEye 的命令、
// 或整條命令任何一處引號沒有閉合時回傳 ok=false。它是 quoteExecutable 的反向，doctor 靠它檢查 hook 指向的檔案是否還在。
func ExecutableOf(command string) (exe string, ok bool) {
	argv, _, err := hookArgv(command)
	if err != nil || len(argv) == 0 {
		return "", false
	}
	return argv[0], true
}

// HookCommand 是通過完整驗證的 SideEye hook 命令。
type HookCommand struct{ Exe, Source, Event string }

// ParseHook 把整條 hook 命令完整切成 argv 並驗證結構：必須恰為「執行檔 emit --source <來源> --event <事件>」，
// 其後只允許安裝時附的固定尾段（POSIX 的 2>/dev/null || true、PowerShell 的 2>$null）。
// 引號未閉合回傳 ErrHookSyntax；多餘的參數、放錯位置的旗標、-- 之後的旗標一律回傳 ErrHookStructure。
func ParseHook(command string) (HookCommand, error) {
	argv, _, err := hookArgv(command)
	if err != nil {
		return HookCommand{}, err
	}
	if len(argv) != 6 || argv[1] != "emit" || argv[2] != "--source" || argv[4] != "--event" ||
		argv[3] == "" || argv[5] == "" || strings.HasPrefix(argv[3], "-") || strings.HasPrefix(argv[5], "-") {
		return HookCommand{}, ErrHookStructure
	}
	return HookCommand{Exe: argv[0], Source: argv[3], Event: argv[5]}, nil
}

// HookEmit 回傳 hook 命令實際傳給 `sideeye emit` 的 --source 與 --event（通過 ParseHook 的完整驗證才 ok）。
func HookEmit(command string) (source, event string, ok bool) {
	h, err := ParseHook(command)
	if err != nil {
		return "", "", false
	}
	return h.Source, h.Event, true
}

// hookArgv 去掉標記前綴後把整條命令切成 argv。ps 表示這是 PowerShell 形式。
// 整條字串任何位置的引號沒有閉合都回傳 ErrHookSyntax；不是 SideEye 的命令回傳 ErrHookStructure。
func hookArgv(command string) (argv []string, ps bool, err error) {
	if strings.ContainsRune(command, 0) {
		return nil, false, ErrHookSyntax // NUL 無論在引號內外都拒絕，先於任何引號解析
	}
	if rest, isPS := strings.CutPrefix(command, HookFormPrefixPS); isPS {
		// 只放行最開頭的呼叫運算子 & 與安裝時附的固定尾段；其餘位置的未引用 & ; | < > $ 一律拒絕。
		call, ok := strings.CutPrefix(strings.TrimLeft(rest, " "), "& ")
		if !ok {
			return nil, true, ErrHookStructure
		}
		argv, err = splitWords(strings.TrimSuffix(call, " 2>$null"), true)
		return argv, true, err
	}
	rest, ok := strings.CutPrefix(command, HookFormPrefix)
	if !ok {
		return nil, false, ErrHookStructure
	}
	argv, err = splitWords(strings.TrimSuffix(rest, " 2>/dev/null || true"), false)
	return argv, false, err
}

// splitWords 依 shell 規則切字：單引號內全部照字面（PowerShell 的 ” 是一個單引號），
// 雙引號內 POSIX 的反斜線可跳脫 " \ $ `，PowerShell 的跳脫字元是反引號；POSIX 引號外的反斜線跳脫下一個字元。
// 任何引號沒有閉合就是語法錯誤。
func splitWords(s string, ps bool) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == 0:
			return nil, ErrHookSyntax
		case c == ' ' || c == '\t':
			flush()
		case strings.ContainsRune("\n\r;|&<>`$", c):
			// 未引用的換行與命令分隔符、重導向、命令替換：shell 會把它們後面的內容當成另一條命令或展開。
			return nil, ErrHookSyntax
		case c == '\'':
			inWord = true
			closed := false
			for i++; i < len(rs); i++ {
				if rs[i] == '\'' {
					if ps && i+1 < len(rs) && rs[i+1] == '\'' {
						cur.WriteRune('\'')
						i++
						continue
					}
					closed = true
					break
				}
				cur.WriteRune(rs[i])
			}
			if !closed {
				return nil, ErrHookSyntax
			}
		case c == '"':
			inWord = true
			closed := false
			for i++; i < len(rs); i++ {
				esc := '\\'
				if ps {
					esc = '`'
				}
				if rs[i] == esc && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == esc || rs[i+1] == '$' || (!ps && rs[i+1] == '`')) {
					cur.WriteRune(rs[i+1])
					i++
					continue
				}
				if rs[i] == '"' {
					closed = true
					break
				}
				if rs[i] == 0 || rs[i] == '$' || rs[i] == '`' {
					return nil, ErrHookSyntax // 雙引號內仍會做變數與命令替換
				}
				cur.WriteRune(rs[i])
			}
			if !closed {
				return nil, ErrHookSyntax
			}
		case c == '\\' && !ps:
			if i+1 >= len(rs) || rs[i+1] == '\n' || rs[i+1] == '\r' || rs[i+1] == 0 {
				return nil, ErrHookSyntax // 結尾的反斜線沒有字元可跳脫，或跳脫的是換行（續行）
			}
			inWord = true
			i++
			cur.WriteRune(rs[i])
		default:
			inWord = true
			cur.WriteRune(c)
		}
	}
	flush()
	return words, nil
}

func (o Options) codexHooks() []hookSpec {
	cmd := func(event string) string { return o.command(hostPowerShell, "emit --source codex --event "+event) }
	return []hookSpec{
		{Event: "SessionStart", Command: cmd("session_start")},
		{Event: "UserPromptSubmit", Command: cmd("prompt_submit")},
		{Event: "PostToolUse", Command: cmd("tool_step")},
		{Event: "Stop", Command: cmd("stop")},
	}
}

// claudeHooks 刻意前景執行、不用 &：非互動 sh 的非同步命令 stdin 會被導向 /dev/null，payload 會消失。
// emit 自己有 100ms 讀取與 150ms 轉發的硬上限，2>/dev/null || true 確保任何失敗都不影響宿主。
// SubagentStop 只在 adapter 對應，不安裝。
func (o Options) claudeHooks() []hookSpec {
	goos := o.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	host, tail, shell := hostPOSIX, " 2>/dev/null || true", ""
	if goos == "windows" {
		// 不假設有 Git Bash：命令寫成 PowerShell 語法，並在項目上明講 shell。
		// 未驗證：宿主是否認得 hook 項目的 shell 欄位（待 Windows 實機）。
		host, tail, shell = hostPowerShell, " 2>$null", "powershell"
	}
	cmd := func(event string) string {
		return o.command(host, "emit --source claude --event "+event+tail)
	}
	return []hookSpec{
		{Event: "SessionStart", Command: cmd("session_start"), Shell: shell},
		{Event: "UserPromptSubmit", Command: cmd("prompt_submit"), Shell: shell},
		{Event: "PostToolUse", Command: cmd("tool_step"), Shell: shell},
		{Event: "Stop", Command: cmd("stop"), Shell: shell},
		{Event: "SessionEnd", Command: cmd("session_end"), Shell: shell},
	}
}

// Result 是一次安裝或移除的結果。Changed=false 時檔案完全未改動。
type Result struct {
	Path    string
	Changed bool
	Backup  string
}

// CodexHome 解析 CODEX_HOME，未設定才退回 ~/.codex。
func CodexHome() string {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// OMPHome 解析 OMP_HOME，未設定才退回 ~/.omp。OMP_HOME 供測試與隔離環境使用。
func OMPHome() string {
	if dir := os.Getenv("OMP_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".omp")
}

// ClaudeHome 解析 CLAUDE_CONFIG_DIR，未設定才退回 ~/.claude。
func ClaudeHome() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// SideEyeCodexHooks 在 codexHome/hooks.json 上安裝或移除 SideEye 的四個 hooks。
func SideEyeCodexHooks(codexHome string, remove bool, opts Options) (Result, error) {
	if codexHome == "" {
		return Result{}, errors.New("Codex 設定目錄不可為空")
	}
	return mergeHooksFile(filepath.Join(codexHome, "hooks.json"), opts.codexHooks(), remove, false)
}

// SideEyeClaudeHooks 在 claudeHome/settings.json 上安裝或移除 SideEye 的五個 hooks。
// settings.json 的其他頂層欄位（permissions、env、mcpServers 等）與第三方 hook 原樣保留。
func SideEyeClaudeHooks(claudeHome string, remove bool, opts Options) (Result, error) {
	if claudeHome == "" {
		return Result{}, errors.New("Claude Code 設定目錄不可為空")
	}
	return mergeHooksFile(filepath.Join(claudeHome, "settings.json"), opts.claudeHooks(), remove, true)
}

// mergeHooksFile 以非破壞方式在 JSON 設定檔的 hooks 物件尾端 append SideEye 群組，
// 或精準移除 SideEye 認領的項目。Codex hooks.json 與 Claude settings.json 共用。
// indent 只決定新檔格式。
func mergeHooksFile(path string, specs []hookSpec, remove, indent bool) (Result, error) {
	res := Result{Path: path}
	if remove {
		if _, err := os.Lstat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return res, nil
			}
			return res, err
		}
	}
	lock, err := lockfile.Acquire(path + ".lock")
	if err != nil {
		return res, fmt.Errorf("%s 正由其他程序更新：%w", path, err)
	}
	defer lock.Close()
	target, _, err := resolveWriteTarget(path)
	if err != nil {
		return res, err
	}
	data, err := os.ReadFile(target)
	existed := err == nil
	if err != nil {
		if !os.IsNotExist(err) {
			return res, err
		}
		if remove {
			return res, nil
		}
		data = []byte(`{"hooks":{}}`)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return res, fmt.Errorf("%s 解析失敗，未做任何修改：%w", path, err)
	}
	if top == nil {
		return res, fmt.Errorf("%s 需為 JSON 物件，未做任何修改", path)
	}
	hooksRaw, ok := top["hooks"]
	var hooks map[string]json.RawMessage
	if ok {
		if err := json.Unmarshal(hooksRaw, &hooks); err != nil || hooks == nil {
			return res, fmt.Errorf("%s 的 hooks 需為物件，未做任何修改", path)
		}
	} else {
		hooks = map[string]json.RawMessage{}
	}

	changed := false
	for _, h := range specs {
		eventRaw, exists := hooks[h.Event]
		var groups []json.RawMessage
		if exists {
			if err := json.Unmarshal(eventRaw, &groups); err != nil {
				return res, fmt.Errorf("%s 的 hooks.%s 需為陣列，未做任何修改", path, h.Event)
			}
		}
		next, eventChanged, err := mergeEvent(groups, h, remove)
		if err != nil {
			return res, fmt.Errorf("%s 的 hooks.%s：%w", path, h.Event, err)
		}
		if !eventChanged {
			continue
		}
		changed = true
		if remove && len(next) == 0 {
			delete(hooks, h.Event)
			continue
		}
		encoded, err := marshalCompact(next)
		if err != nil {
			return res, err
		}
		hooks[h.Event] = encoded
	}
	if !changed {
		return res, nil
	}
	top["hooks"] = mustMarshal(hooks)
	var original []byte
	if existed {
		original = data
	}
	encoded, err := marshalTop(top, indent, original)
	if err != nil {
		return res, err
	}
	// 寫前備份契約：真實 .sideeye.bak 必須先寫成功，才可替換 hooks.json。
	if existed {
		if err := writeAtomicVerified(path+".sideeye.bak", data, 0o600, nil); err != nil {
			return res, fmt.Errorf("備份 %s 失敗，未修改原檔：%w", path, err)
		}
	}
	verify := func() error {
		nowTarget, _, err := resolveWriteTarget(path)
		if err != nil || nowTarget != target {
			return fmt.Errorf("%s 在合併期間被其他程序修改，未寫入", path)
		}
		if existed {
			current, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(current, data) {
				return fmt.Errorf("%s 在合併期間被其他程序修改，未寫入", target)
			}
		} else if _, err := os.Lstat(target); err == nil || !os.IsNotExist(err) {
			return fmt.Errorf("%s 在合併期間被其他程序建立，未寫入", target)
		}
		return nil
	}
	if err := writeAtomicVerified(target, encoded, fileMode(target, 0o600), verify); err != nil {
		return res, err
	}
	res.Changed = true
	if existed {
		res.Backup = path + ".sideeye.bak"
	}
	return res, nil
}

// mergeEvent 回傳處理後的事件陣列。安裝只 append 一個群組；移除只拿掉精確認領的 hook。
func mergeEvent(groups []json.RawMessage, spec hookSpec, remove bool) ([]json.RawMessage, bool, error) {
	if remove {
		var out []json.RawMessage
		changed := false
		for _, groupRaw := range groups {
			rest, changedHere, err := stripGroup(groupRaw)
			if err != nil {
				return nil, false, err
			}
			if changedHere {
				changed = true
				if len(rest) == 0 {
					continue // 群組變空才移除
				}
				out = append(out, rest)
				continue
			}
			out = append(out, groupRaw)
		}
		return out, changed, nil
	}
	// 安裝：已有 SideEye 的項目就原地把命令升級成目前的版本（舊的裸命令 sideeye 變成絕對路徑），
	// 同一事件裡多出來的重複項目一併移除，永遠只留一筆；完全沒有才 append 一個群組。
	var out []json.RawMessage
	found, changed := false, false
	for _, groupRaw := range groups {
		next, hit, edited, err := upgradeGroup(groupRaw, spec, found)
		if err != nil {
			return nil, false, err
		}
		found = found || hit
		changed = changed || edited
		if len(next) > 0 {
			out = append(out, next)
		}
	}
	if found {
		return out, changed, nil
	}
	group, err := sideEyeGroup(spec)
	if err != nil {
		return nil, false, err
	}
	return append(groups, group), true, nil
}

// upgradeGroup 處理一個群組：第一個 SideEye hook 改寫成 command，已經見過（dup）的後續 SideEye hook 移除；
// 其他 hook 與未知欄位一字不動。hit 表示這個群組含 SideEye hook，edited 表示內容有變。
func upgradeGroup(raw json.RawMessage, spec hookSpec, dup bool) (next json.RawMessage, hit, edited bool, err error) {
	if !groupHasSideEye(raw) {
		return raw, false, false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, false, false, errors.New("hook 群組需為 JSON 物件")
	}
	hooks, err := hooksOf(raw)
	if err != nil {
		return nil, false, false, errors.New("hook 群組的 hooks 需為陣列")
	}
	var kept []json.RawMessage
	for _, h := range hooks {
		if !isSideEyeHook(h) {
			kept = append(kept, h)
			continue
		}
		if dup {
			edited = true
			continue
		}
		dup = true
		var fs map[string]json.RawMessage
		if err := json.Unmarshal(h, &fs); err != nil {
			return nil, false, false, errors.New("hook 項目需為 JSON 物件")
		}
		var old, oldShell string
		_ = json.Unmarshal(fs["command"], &old)
		_ = json.Unmarshal(fs["shell"], &oldShell)
		if old != spec.Command || oldShell != spec.Shell {
			fs["command"] = mustMarshal(spec.Command)
			if spec.Shell != "" {
				fs["shell"] = mustMarshal(spec.Shell)
			} else {
				delete(fs, "shell") // 從 Windows 的 PowerShell 形式改回 POSIX 命令時不能留下 shell 欄位
			}
			h = mustMarshal(fs)
			edited = true
		}
		kept = append(kept, h)
	}
	if !edited {
		return raw, true, false, nil
	}
	if len(kept) == 0 {
		return nil, true, true, nil
	}
	fields["hooks"] = mustMarshal(kept)
	return mustMarshal(fields), true, true, nil
}

func groupHasSideEye(raw json.RawMessage) bool {
	hooks, err := hooksOf(raw)
	if err != nil {
		return false
	}
	for _, h := range hooks {
		if isSideEyeHook(h) {
			return true
		}
	}
	return false
}

// stripGroup 只移除群組內精確認領的 hook；其他 hook 與未知欄位原樣保留。
func stripGroup(raw json.RawMessage) (json.RawMessage, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, false, errors.New("hook 群組需為 JSON 物件")
	}
	hooksRaw, ok := fields["hooks"]
	if !ok {
		return raw, false, nil
	}
	var hooks []json.RawMessage
	if err := json.Unmarshal(hooksRaw, &hooks); err != nil {
		return nil, false, errors.New("hook 群組的 hooks 需為陣列")
	}
	var kept []json.RawMessage
	changed := false
	for _, h := range hooks {
		if isSideEyeHook(h) {
			changed = true
			continue
		}
		kept = append(kept, h)
	}
	if !changed {
		return raw, false, nil
	}
	if len(kept) == 0 {
		return nil, true, nil
	}
	fields["hooks"] = mustMarshal(kept)
	return mustMarshal(fields), true, nil
}

func hooksOf(raw json.RawMessage) ([]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	var hooks []json.RawMessage
	if err := json.Unmarshal(fields["hooks"], &hooks); err != nil {
		return nil, err
	}
	return hooks, nil
}

func isSideEyeHook(raw json.RawMessage) bool {
	var h struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return false
	}
	return hasHookPrefix(h.Command)
}

func sideEyeGroup(spec hookSpec) (json.RawMessage, error) {
	entry := map[string]any{"type": "command", "command": spec.Command, "timeout": hookTimeout}
	if spec.Shell != "" {
		entry["shell"] = spec.Shell
	}
	group := map[string]any{"hooks": []map[string]any{entry}}
	return marshalCompact(group)
}

func mustMarshal(v any) json.RawMessage {
	b, err := marshalCompact(v)
	if err != nil {
		panic(err) // 只用在 map 與 RawMessage，編碼不會失敗
	}
	return b
}

// marshalCompact 不做 HTML 跳脫：使用者與第三方 hook 的 > 與 & 不應被改寫成 \u003e 與 \u0026。
func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func marshalTop(v any, indent bool, original []byte) ([]byte, error) {
	compact, err := marshalCompact(v)
	if err != nil {
		return nil, err
	}
	unit, nl, final := "", "\n", true
	if original == nil {
		if indent {
			unit = "  "
		}
	} else {
		final = bytes.HasSuffix(original, []byte("\n"))
		if bytes.Contains(original, []byte("\r\n")) {
			nl = "\r\n"
		}
		for line := range strings.SplitSeq(string(original), "\n") {
			trimmed := strings.TrimLeft(line, " \t")
			if strings.HasPrefix(trimmed, `"`) {
				unit = line[:len(line)-len(trimmed)]
				break
			}
		}
	}
	if unit != "" {
		var out bytes.Buffer
		if err := json.Indent(&out, compact, "", unit); err != nil {
			return nil, err
		}
		compact = bytes.ReplaceAll(out.Bytes(), []byte("\n"), []byte(nl))
	}
	if final {
		compact = append(compact, nl...)
	}
	return compact, nil
}

func fileMode(path string, fallback os.FileMode) os.FileMode {
	if st, err := os.Stat(path); err == nil {
		return st.Mode().Perm()
	}
	return fallback
}

// writeAtomicVerified 先寫完並同步暫存檔，再執行 verify，最後才 rename。
// verify 在提交前最後一刻檢查來源與符號連結目標，失敗時不觸碰目標並移除暫存檔。
func writeAtomicVerified(path string, data []byte, mode os.FileMode, verify func() error) error {
	tmpName, err := writeTemp(filepath.Dir(path), ".sideeye-*.tmp", data, mode)
	if err != nil {
		return err
	}
	defer os.Remove(tmpName)
	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	return os.Rename(tmpName, path)
}

// writeTemp 在 dir 建立完整寫入並同步的暫存檔，回傳其路徑。呼叫端負責 rename 或移除。
func writeTemp(dir, pattern string, data []byte, mode os.FileMode) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	return tmpName, nil
}

// resolveWriteTarget 解析符號連結到實際檔案，避免 rename 蓋掉連結本身。
// 連結目標不存在或不是一般檔案時顯式拒絕，不猜測要寫到哪裡。
func resolveWriteTarget(path string) (string, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return path, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", nil, fmt.Errorf("%s 符號連結無法解析，拒絕寫入：%w", path, err)
		}
		info, err = os.Stat(target)
		if err != nil {
			return "", nil, err
		}
		path = target
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s 不是一般檔案，拒絕寫入", path)
	}
	return path, info, nil
}

// OMPMarker 是 OMP 擴充檔第一行；只有以此開頭的檔案才由 SideEye 管理。
const OMPMarker = "// @sideeye-managed-extension v1"

// SideEyeOMPExtension 安裝或移除 ~/.omp/agent/extensions/sideeye-omp.ts。
// 既有同檔名但不是 SideEye 管理的檔案一律拒絕覆寫。
// 傳入 Options.Executable 時會一併寫入解析後的 sideeye 絕對路徑供互動式 omp 自動拉起無頭 serve。
func SideEyeOMPExtension(ompHome string, remove bool, opts ...Options) (Result, error) {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	desired := RenderOMPExtension(opt)
	path := OMPExtensionPath(ompHome)
	res := Result{Path: path}
	if ompHome == "" {
		return res, errors.New("OMP 設定目錄不可為空")
	}
	if remove {
		if _, err := os.Lstat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return res, nil
			}
			return res, err
		}
	}
	lock, err := lockfile.Acquire(path + ".lock")
	if err != nil {
		return res, fmt.Errorf("%s 正由其他程序更新：%w", path, err)
	}
	defer lock.Close()
	target, _, err := resolveWriteTarget(path)
	if err != nil {
		return res, err
	}
	existing, err := os.ReadFile(target)
	if err != nil && !os.IsNotExist(err) {
		return res, err
	}
	exists := err == nil
	if exists && !bytes.HasPrefix(existing, []byte(OMPMarker)) {
		return res, fmt.Errorf("%s 不是 SideEye 管理的檔案，拒絕覆寫", path)
	}
	if remove {
		if !exists {
			return res, nil
		}
		nowTarget, _, err := resolveWriteTarget(path)
		if err != nil || nowTarget != target {
			return res, fmt.Errorf("%s 在移除期間被其他程序修改，未刪除", path)
		}
		if err := os.Remove(target); err != nil {
			return res, err
		}
		if target != path {
			if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
				os.Remove(path) // 清掉指向已刪除目標的連結
			}
		}
		res.Changed = true
		return res, nil
	}
	if exists && bytes.Equal(existing, desired) {
		return res, nil
	}
	verify := func() error {
		nowTarget, _, err := resolveWriteTarget(path)
		if err != nil || nowTarget != target {
			return fmt.Errorf("%s 在合併期間被其他程序修改，未寫入", path)
		}
		if exists {
			current, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(current, existing) {
				return fmt.Errorf("%s 在合併期間被其他程序修改，未寫入", target)
			}
		} else if _, err := os.Lstat(target); err == nil || !os.IsNotExist(err) {
			return fmt.Errorf("%s 在合併期間被其他程序建立，未寫入", target)
		}
		return nil
	}
	if err := writeAtomicVerified(target, desired, 0o644, verify); err != nil {
		return res, err
	}
	res.Changed = true
	return res, nil
}

// InstalledHooks 回傳 hooks.json 或 settings.json 裡 SideEye 認領的 hook 命令，依事件名分組（檔案不存在回傳空）。
// doctor 靠它逐一檢查必要事件有沒有掛、掛到的執行檔還在不在；只讀，不取鎖也不修改。
func InstalledHooks(path string) (map[string][]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var top struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("%s 解析失敗：%w", path, err)
	}
	out := map[string][]string{}
	for event, groups := range top.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				if hasHookPrefix(h.Command) {
					out[event] = append(out[event], h.Command)
				}
			}
		}
	}
	return out, nil
}

// HookEvent 是一個必要的宿主事件，以及該 hook 必須傳給 `sideeye emit` 的事件名。
type HookEvent struct{ Name, Emit string }

// HookContract 是 sideeye setup 對某個宿主安裝的 hook 規格：doctor 逐一核對事件名、傳給 emit 的來源與事件名。
type HookContract struct {
	Source string
	Events []HookEvent
}

func CodexHookContract() HookContract  { return contractOf(Options{}.codexHooks()) }
func ClaudeHookContract() HookContract { return contractOf(Options{}.claudeHooks()) }

func contractOf(specs []hookSpec) HookContract {
	var c HookContract
	for _, sp := range specs {
		src, ev, _ := HookEmit(sp.Command)
		c.Source = src
		c.Events = append(c.Events, HookEvent{Name: sp.Event, Emit: ev})
	}
	return c
}

// OMPExtensionPath 是 OMP 擴充檔的位置。
func OMPExtensionPath(ompHome string) string {
	return filepath.Join(ompHome, "agent", "extensions", "sideeye-omp.ts")
}

// HostKind 辨識本機支援的 Coding Agent 宿主。
type HostKind string

const (
	HostCodex  HostKind = "codex"
	HostClaude HostKind = "claude"
	HostOMP    HostKind = "omp"
)

// HostStatus 是單一宿主的本機偵測與掛載狀態。
type HostStatus struct {
	Kind      HostKind
	Label     string // 顯示名稱：Codex CLI、Claude Code、Oh My Pi
	CLI       string // CLI 指令名稱：codex、claude、omp
	CLIPath   string // 找到的執行檔路徑；找不到為空
	ConfigDir string // 設定目錄路徑
	DirExists bool   // 設定目錄是否存在
	Mounted   bool   // SideEye hooks 或擴充檔是否已完整掛載
}

// Detected 回報此宿主是否偵測到 CLI 或既有設定目錄。
func (h HostStatus) Detected() bool { return h.CLIPath != "" || h.DirExists }

// InspectHosts 只讀檢查 Codex CLI、Claude Code 與 Oh My Pi 的安裝與掛載狀態。
func InspectHosts(codexHome, claudeHome, ompHome string, lookPath func(string) (string, error)) []HostStatus {
	find := func(name string) string {
		if lookPath == nil {
			return ""
		}
		p, err := lookPath(name)
		if err != nil {
			return ""
		}
		return p
	}
	dirExists := func(p string) bool {
		if p == "" {
			return false
		}
		st, err := os.Stat(p)
		return err == nil && st.IsDir()
	}
	codexMounted := isHookContractMounted(filepath.Join(codexHome, "hooks.json"), CodexHookContract())
	claudeMounted := isHookContractMounted(filepath.Join(claudeHome, "settings.json"), ClaudeHookContract())
	ompMounted := isOMPExtensionMounted(ompHome)
	return []HostStatus{
		{
			Kind: HostCodex, Label: "Codex CLI", CLI: "codex",
			CLIPath: find("codex"), ConfigDir: codexHome, DirExists: dirExists(codexHome), Mounted: codexMounted,
		},
		{
			Kind: HostClaude, Label: "Claude Code", CLI: "claude",
			CLIPath: find("claude"), ConfigDir: claudeHome, DirExists: dirExists(claudeHome), Mounted: claudeMounted,
		},
		{
			Kind: HostOMP, Label: "Oh My Pi", CLI: "omp",
			CLIPath: find("omp"), ConfigDir: ompHome, DirExists: dirExists(ompHome), Mounted: ompMounted,
		},
	}
}

func isHookContractMounted(file string, want HookContract) bool {
	if file == "" {
		return false
	}
	byEvent, err := InstalledHooks(file)
	if err != nil || len(byEvent) == 0 {
		return false
	}
	for _, ev := range want.Events {
		ok := false
		for _, cmd := range byEvent[ev.Name] {
			if src, emitEv, valid := HookEmit(cmd); valid && src == want.Source && emitEv == ev.Emit {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func isOMPExtensionMounted(ompHome string) bool {
	if ompHome == "" {
		return false
	}
	data, err := os.ReadFile(OMPExtensionPath(ompHome))
	return err == nil && bytes.HasPrefix(data, []byte(OMPMarker))
}

// MountSummary 是一次一鍵掛載或解除掛載的結果摘要。
type MountSummary struct {
	Codex  Result
	Claude Result
	OMP    Result
	Count  int // 本次有掛載或處理的宿主數
}

// InstallDetected 只對偵測到 CLI 或設定目錄的宿主執行非破壞式冪等掛載。
func InstallDetected(codexHome, claudeHome, ompHome string, lookPath func(string) (string, error), opts Options) (MountSummary, error) {
	hosts := InspectHosts(codexHome, claudeHome, ompHome, lookPath)
	var sum MountSummary
	for _, h := range hosts {
		if !h.Detected() {
			continue
		}
		switch h.Kind {
		case HostCodex:
			r, err := SideEyeCodexHooks(codexHome, false, opts)
			if err != nil {
				return sum, err
			}
			sum.Codex = r
			sum.Count++
		case HostClaude:
			r, err := SideEyeClaudeHooks(claudeHome, false, opts)
			if err != nil {
				return sum, err
			}
			sum.Claude = r
			sum.Count++
		case HostOMP:
			r, err := SideEyeOMPExtension(ompHome, false, opts)
			if err != nil {
				return sum, err
			}
			sum.OMP = r
			sum.Count++
		}
	}
	return sum, nil
}

// Uninstall 以非破壞方式移除 SideEye 自己寫入的 hooks 與 sideeye-omp.ts，
// 完整保留 Orca 與使用者原有的其他 hooks 及頂層欄位。
func Uninstall(codexHome, claudeHome, ompHome string, opts Options) (MountSummary, error) {
	var sum MountSummary
	if codexHome != "" {
		r, err := SideEyeCodexHooks(codexHome, true, opts)
		if err != nil {
			return sum, err
		}
		sum.Codex = r
		if r.Changed {
			sum.Count++
		}
	}
	if claudeHome != "" {
		r, err := SideEyeClaudeHooks(claudeHome, true, opts)
		if err != nil {
			return sum, err
		}
		sum.Claude = r
		if r.Changed {
			sum.Count++
		}
	}
	if ompHome != "" {
		r, err := SideEyeOMPExtension(ompHome, true, opts)
		if err != nil {
			return sum, err
		}
		sum.OMP = r
		if r.Changed {
			sum.Count++
		}
	}
	return sum, nil
}
