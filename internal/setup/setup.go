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

// OMPExtensionSource 回傳 sideeye setup 掛載的同一份 OMP 擴充原始碼，
// 供公開 Web 體驗殼把它以 -e 載入隔離的 omp 子程序，避免複製出漂移副本。
func OMPExtensionSource() []byte { return []byte(ompExtension) }

// HookFormPrefix 是 SideEye 專屬的穩定識別標記。認領只做前綴完全比對，不做子字串搜尋。
const HookFormPrefix = ": sideeye-hook-form=1;"

// HookFormPrefixPS 是同一個標記的 PowerShell 寫法：`:` 開頭的 POSIX 空命令在 PowerShell 不是合法命令，
// 所以 Windows 上的 Codex hook 改用給變數賦值的形式，一樣只做前綴完全比對。
const HookFormPrefixPS = "$null='sideeye-hook-form=1';"

// hookHost 決定 hook 命令用哪一種 shell 語法。
type hookHost int

const (
	hostPOSIX      hookHost = iota // sh、bash、zsh，以及 Windows 上的 Git Bash（Claude Code 在 Windows 的 hook shell）
	hostPowerShell                 // Windows 上的 Codex
)

func hasHookPrefix(command string) bool {
	return strings.HasPrefix(command, HookFormPrefix) || strings.HasPrefix(command, HookFormPrefixPS)
}

const hookTimeout = 10

type hookSpec struct{ Event, Command string }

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
		exe = quoteExecutable(o.Executable, goos)
	}
	if ps {
		return HookFormPrefixPS + " & " + exe + " " + args
	}
	return HookFormPrefix + " " + exe + " " + args
}

// safePath 是不必引用的字元集：一般乾淨路徑維持原樣，不加多餘引號。
var safePath = regexp.MustCompile(`^[A-Za-z0-9_./+:@%=,-]+$`)

// quoteExecutable 讓含空白或特殊字元的路徑在 POSIX shell 的 hook 命令裡仍是單一個字，用單引號，內含的單引號寫成 '\”。
// Windows 的 Git Bash 會把未引用或雙引號內的反斜線當跳脫字元吃掉，所以先把 \ 換成 /；
// Windows 的程式一律接受正斜線路徑。
func quoteExecutable(path, goos string) string {
	if goos == "windows" {
		path = strings.ReplaceAll(path, `\`, "/")
	}
	if safePath.MatchString(path) {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// quotePowerShell 用單引號字串（不展開變數、反斜線照字面），內含的單引號寫成兩個。
func quotePowerShell(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}

// ExecutableOf 取出 SideEye hook 命令裡的執行檔（第一個 shell 字）；不是 SideEye 的命令回傳 ok=false。
// 它是 quoteExecutable 的反向，doctor 靠它檢查 hook 指向的檔案是否還在。
func ExecutableOf(command string) (exe string, ok bool) {
	if psRest, isPS := strings.CutPrefix(command, HookFormPrefixPS); isPS {
		psRest = strings.TrimPrefix(strings.TrimLeft(psRest, " "), "&")
		return parsePowerShellWord(strings.TrimLeft(psRest, " "))
	}
	rest, ok := strings.CutPrefix(command, HookFormPrefix)
	if !ok {
		return "", false
	}
	rest = strings.TrimLeft(rest, " ")
	switch {
	case strings.HasPrefix(rest, `"`):
		end := strings.Index(rest[1:], `"`)
		if end < 0 {
			return "", false
		}
		return rest[1 : 1+end], true
	case strings.HasPrefix(rest, "'"):
		var b strings.Builder
		for i := 1; i < len(rest); i++ {
			switch {
			case strings.HasPrefix(rest[i:], `'\''`):
				b.WriteByte('\'')
				i += 3
			case rest[i] == '\'':
				return b.String(), true
			default:
				b.WriteByte(rest[i])
			}
		}
		return "", false
	}
	exe, _, _ = strings.Cut(rest, " ")
	return exe, exe != ""
}

// parsePowerShellWord 取出 PowerShell 命令的第一個字：單引號字串（” 是一個單引號）或裸字。
func parsePowerShellWord(rest string) (string, bool) {
	if !strings.HasPrefix(rest, "'") {
		exe, _, _ := strings.Cut(rest, " ")
		return exe, exe != ""
	}
	var b strings.Builder
	for i := 1; i < len(rest); i++ {
		switch {
		case strings.HasPrefix(rest[i:], "''"):
			b.WriteByte('\'')
			i++
		case rest[i] == '\'':
			return b.String(), true
		default:
			b.WriteByte(rest[i])
		}
	}
	return "", false
}

func (o Options) codexHooks() []hookSpec {
	cmd := func(event string) string { return o.command(hostPowerShell, "emit --source codex --event "+event) }
	return []hookSpec{
		{"SessionStart", cmd("session_start")},
		{"UserPromptSubmit", cmd("prompt_submit")},
		{"PostToolUse", cmd("tool_step")},
		{"Stop", cmd("stop")},
	}
}

// claudeHooks 刻意前景執行、不用 &：非互動 sh 的非同步命令 stdin 會被導向 /dev/null，payload 會消失。
// emit 自己有 100ms 讀取與 150ms 轉發的硬上限，2>/dev/null || true 確保任何失敗都不影響宿主。
// SubagentStop 只在 adapter 對應，不安裝。
func (o Options) claudeHooks() []hookSpec {
	cmd := func(event string) string {
		return o.command(hostPOSIX, "emit --source claude --event "+event+" 2>/dev/null || true")
	}
	return []hookSpec{
		{"SessionStart", cmd("session_start")},
		{"UserPromptSubmit", cmd("prompt_submit")},
		{"PostToolUse", cmd("tool_step")},
		{"Stop", cmd("stop")},
		{"SessionEnd", cmd("session_end")},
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
// indent 用在人會手動維護的 settings.json，輸出兩格縮排；hooks.json 維持緊湊。
func mergeHooksFile(path string, specs []hookSpec, remove, indent bool) (Result, error) {
	res := Result{Path: path}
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
		next, eventChanged, err := mergeEvent(groups, h.Command, remove)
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
	encoded, err := marshalTop(top, indent)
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
func mergeEvent(groups []json.RawMessage, command string, remove bool) ([]json.RawMessage, bool, error) {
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
		next, hit, edited, err := upgradeGroup(groupRaw, command, found)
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
	group, err := sideEyeGroup(command)
	if err != nil {
		return nil, false, err
	}
	return append(groups, group), true, nil
}

// upgradeGroup 處理一個群組：第一個 SideEye hook 改寫成 command，已經見過（dup）的後續 SideEye hook 移除；
// 其他 hook 與未知欄位一字不動。hit 表示這個群組含 SideEye hook，edited 表示內容有變。
func upgradeGroup(raw json.RawMessage, command string, dup bool) (next json.RawMessage, hit, edited bool, err error) {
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
		var old string
		_ = json.Unmarshal(fs["command"], &old)
		if old != command {
			fs["command"] = mustMarshal(command)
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

func sideEyeGroup(command string) (json.RawMessage, error) {
	group := map[string]any{
		"hooks": []map[string]any{{
			"type": "command", "command": command, "timeout": hookTimeout,
		}},
	}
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

// marshalTop 輸出結尾換行的 JSON；indent 時為兩格縮排。頂層鍵依字母排序，語意與原檔相同。
func marshalTop(v any, indent bool) ([]byte, error) {
	compact, err := marshalCompact(v)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if indent {
		if err := json.Indent(&out, compact, "", "  "); err != nil {
			return nil, err
		}
	} else {
		out.Write(compact)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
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
func SideEyeOMPExtension(ompHome string, remove bool) (Result, error) {
	path := OMPExtensionPath(ompHome)
	res := Result{Path: path}
	if ompHome == "" {
		return res, errors.New("OMP 設定目錄不可為空")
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
	if exists && bytes.Equal(existing, []byte(ompExtension)) {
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
	if err := writeAtomicVerified(target, []byte(ompExtension), 0o644, verify); err != nil {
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

// CodexHookEvents 與 ClaudeHookEvents 是 sideeye setup 會安裝的事件名，doctor 逐一核對。
func CodexHookEvents() []string  { return hookEvents(Options{}.codexHooks()) }
func ClaudeHookEvents() []string { return hookEvents(Options{}.claudeHooks()) }

func hookEvents(specs []hookSpec) []string {
	names := make([]string, len(specs))
	for i, sp := range specs {
		names[i] = sp.Event
	}
	return names
}

// OMPExtensionPath 是 OMP 擴充檔的位置。
func OMPExtensionPath(ompHome string) string {
	return filepath.Join(ompHome, "agent", "extensions", "sideeye-omp.ts")
}
