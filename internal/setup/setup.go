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

const hookTimeout = 10

type hookSpec struct{ Event, Command string }

var codexHooks = []hookSpec{
	{"SessionStart", HookFormPrefix + " sideeye emit --source codex --event session_start"},
	{"UserPromptSubmit", HookFormPrefix + " sideeye emit --source codex --event prompt_submit"},
	{"PostToolUse", HookFormPrefix + " sideeye emit --source codex --event tool_step"},
	{"Stop", HookFormPrefix + " sideeye emit --source codex --event stop"},
}

// claudeHooks 刻意前景執行、不用 &：非互動 sh 的非同步命令 stdin 會被導向 /dev/null，payload 會消失。
// emit 自己有 100ms 讀取與 150ms 轉發的硬上限，2>/dev/null || true 確保任何失敗都不影響宿主。
// SubagentStop 只在 adapter 對應，不安裝。
var claudeHooks = []hookSpec{
	{"SessionStart", claudeCommand("session_start")},
	{"UserPromptSubmit", claudeCommand("prompt_submit")},
	{"PostToolUse", claudeCommand("tool_step")},
	{"Stop", claudeCommand("stop")},
	{"SessionEnd", claudeCommand("session_end")},
}

func claudeCommand(event string) string {
	return HookFormPrefix + " sideeye emit --source claude --event " + event + " 2>/dev/null || true"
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
func SideEyeCodexHooks(codexHome string, remove bool) (Result, error) {
	if codexHome == "" {
		return Result{}, errors.New("Codex 設定目錄不可為空")
	}
	return mergeHooksFile(filepath.Join(codexHome, "hooks.json"), codexHooks, remove, false)
}

// SideEyeClaudeHooks 在 claudeHome/settings.json 上安裝或移除 SideEye 的五個 hooks。
// settings.json 的其他頂層欄位（permissions、env、mcpServers 等）與第三方 hook 原樣保留。
func SideEyeClaudeHooks(claudeHome string, remove bool) (Result, error) {
	if claudeHome == "" {
		return Result{}, errors.New("Claude Code 設定目錄不可為空")
	}
	return mergeHooksFile(filepath.Join(claudeHome, "settings.json"), claudeHooks, remove, true)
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
	for _, groupRaw := range groups {
		if groupHasSideEye(groupRaw) {
			return groups, false, nil // 冪等：已存在就不動
		}
	}
	group, err := sideEyeGroup(command)
	if err != nil {
		return nil, false, err
	}
	return append(groups, group), true, nil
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
	return strings.HasPrefix(h.Command, HookFormPrefix)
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
	path := filepath.Join(ompHome, "agent", "extensions", "sideeye-omp.ts")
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
