package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// EnvFileName 是資料目錄下放模型設定的檔名。只有原生 `sideeye` 會讀它；公開 Web 殼絕不讀家目錄檔案。
const EnvFileName = "env"

// 診斷訊息用的固定標籤，不回顯實際路徑。
const (
	envDirLabel  = "~/.sideeye"
	envFileLabel = "~/.sideeye/env"
)

// maxEnvFileBytes 限制 env 檔大小，避免誤讀巨大檔案。
const maxEnvFileBytes = 64 << 10

// envFileKeys 是 env 檔唯一接受的鍵，與 internal/provider 的 LLM_* 常數對應（cmd/sideeye 的測試核對）。
// 白名單讓使用者無法經由這個檔案注入 PATH、LD_PRELOAD、DYLD_INSERT_LIBRARIES 等會影響子程序的變數。
var envFileKeys = map[string]bool{
	"LLM_API_KEY":  true,
	"LLM_BASE_URL": true,
	"LLM_MODEL":    true,
	"LLM_PROVIDER": true,
}

// LoadEnvFile 讀取 dir/env，回傳尚未在行程環境中以非空值設定的白名單鍵。
// 行程環境永遠優先；回傳值由呼叫端併入查詢函式，不寫回 os.Environ，因此不會洩給子程序。
//
// 檔案或資料目錄不存在時靜默略過。符號連結、非一般檔案、群組或其他人可存取的權限（非 Windows）
// 一律拒絕並在 warn 說明原因與修法。所有訊息都是固定文字加固定標籤（envDirLabel、envFileLabel）、權限與鍵名，
// 不含任何值、原始 err 或實際磁碟路徑：PathError 與 SIDEEYE_HOME 都可能夾帶使用者填的路徑。
func LoadEnvFile(dir string, getenv func(string) string, warn io.Writer) map[string]string {
	out, _ := readEnvFile(dir, getenv, warn)
	return out
}

var errEnvRead = errors.New("無法安全讀取 env")

func readEnvFile(dir string, getenv func(string) string, warn io.Writer) (map[string]string, error) {
	if dir == "" {
		return nil, errEnvRead
	}
	if warn == nil {
		warn = io.Discard
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}

		fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法檢查資料目錄狀態\n", envDirLabel)
		return nil, errEnvRead
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintf(warn, "sideeye: %s 是符號連結，基於安全不讀取其中的 env 檔\n", envDirLabel)
		return nil, errEnvRead
	}
	path := filepath.Join(dir, EnvFileName)
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}

		fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法檢查檔案狀態\n", envFileLabel)
		return nil, errEnvRead
	}
	if info.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintf(warn, "sideeye: %s 是符號連結，基於安全不讀取\n", envFileLabel)
		return nil, errEnvRead
	}
	if !info.Mode().IsRegular() {
		fmt.Fprintf(warn, "sideeye: %s 不是一般檔案，不讀取\n", envFileLabel)
		return nil, errEnvRead
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(warn, "sideeye: %s 的權限是 %04o，群組或其他人可存取，不讀取；請執行 chmod 600 %s\n",
			envFileLabel, info.Mode().Perm(), envFileLabel)
		return nil, errEnvRead
	}
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法開啟檔案\n", envFileLabel)
		return nil, errEnvRead
	}
	defer f.Close()
	// 開啟後再確認是剛才檢查的那個檔案，避免檢查與開啟之間被換成符號連結。
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		fmt.Fprintf(warn, "sideeye: %s 在讀取前被替換，不讀取\n", envFileLabel)
		return nil, errEnvRead
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEnvFileBytes+1))
	if err != nil {
		fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法讀取檔案\n", envFileLabel)
		return nil, errEnvRead
	}
	if len(data) > maxEnvFileBytes {
		fmt.Fprintf(warn, "sideeye: %s 超過上限 %d bytes，不讀取\n", envFileLabel, maxEnvFileBytes)
		return nil, errEnvRead
	}

	var parseErr error
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := parseEnvLine(line)
		if !ok {
			parseErr = errors.New("env 格式錯誤")
			fmt.Fprintf(warn, "sideeye: %s 第 %d 行不是 KEY=VALUE，已略過\n", envFileLabel, n)
			continue
		}
		if envFileKeys[key] && value != "" {
			out[key] = value
		}
	}
	for key := range out {
		if getenv != nil && strings.TrimSpace(getenv(key)) != "" {
			delete(out, key)
		}
	}
	if sc.Err() != nil {
		return nil, errors.New("無法解析 env")
	}
	return out, parseErr
}

// parseEnvLine 解析一行已修剪、非空、非註解的 `KEY=VALUE`，容許 `export ` 前綴與成對的單雙引號。
// 引號內的值照原樣取用；未加引號的值遇到「空白加 #」視為行內註解。
func parseEnvLine(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
	key, value, found := strings.Cut(line, "=")
	key = strings.TrimSpace(key)
	if !found || key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	value = strings.TrimSpace(value)
	if value != "" && (value[0] == '"' || value[0] == '\'') {
		if end := strings.IndexByte(value[1:], value[0]); end >= 0 {
			rest := strings.TrimSpace(value[2+end:])
			return key, value[1 : 1+end], rest == "" || strings.HasPrefix(rest, "#")
		}
		return "", "", false
	}
	if i := strings.IndexAny(value, " \t"); i >= 0 {
		if rest := strings.TrimSpace(value[i:]); strings.HasPrefix(rest, "#") {
			value = value[:i]
		}
	}
	return key, value, true
}

// 剪貼簿金鑰解析與 env 寫入的固定錯誤（不回顯金鑰內容或系統路徑）。
var (
	ErrClipboardEmpty   = errors.New("剪貼簿沒有內容")
	ErrClipboardInvalid = errors.New("剪貼簿內容不是有效的 API 金鑰或 LLM_* 設定")
	ErrEnvUnsafeTarget  = errors.New("~/.sideeye 或 ~/.sideeye/env 為符號連結或非一般檔案，拒絕寫入")
)

// ParseEnvClipboard 解析使用者從剪貼簿貼上的 API 金鑰或 KEY=VALUE 多行設定。
// 僅接受白名單鍵（LLM_API_KEY、LLM_BASE_URL、LLM_MODEL、LLM_PROVIDER），並要求最終必含合法的 LLM_API_KEY。
func ParseEnvClipboard(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrClipboardEmpty
	}
	if strings.ContainsRune(trimmed, 0) {
		return nil, ErrClipboardInvalid
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	parsed := map[string]string{}
	sawEnvKey := false
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := parseEnvLine(line); ok && envFileKeys[k] {
			sawEnvKey = true
			if err := validateEnvValue(k, v); err != nil {
				return nil, err
			}
			parsed[k] = v
		}
	}
	if sawEnvKey {
		if parsed["LLM_API_KEY"] == "" {
			return nil, ErrClipboardInvalid
		}
		return parsed, nil
	}
	// 非 KEY=VALUE 格式：僅接受單行純金鑰。
	if len(lines) > 1 {
		return nil, ErrClipboardInvalid
	}
	key := stripQuotes(trimmed)
	if err := validateEnvValue("LLM_API_KEY", key); err != nil {
		return nil, err
	}
	return map[string]string{"LLM_API_KEY": key}, nil
}

func stripQuotes(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func validateEnvValue(key, val string) error {
	if val == "" || len(val) > 4096 {
		return ErrClipboardInvalid
	}
	for i := 0; i < len(val); i++ {
		b := val[i]
		if b < 0x21 || b > 0x7e {
			return ErrClipboardInvalid
		}
	}
	switch key {
	case "LLM_BASE_URL":
		if !strings.HasPrefix(val, "https://") && !strings.HasPrefix(val, "http://") {
			return ErrClipboardInvalid
		}
	case "LLM_PROVIDER":
		low := strings.ToLower(val)
		switch low {
		case "http", "openai", "cli", "cli:omp", "cli:claude", "cli:codex":
		default:
			return ErrClipboardInvalid
		}
	}
	return nil
}

// SaveEnvFile 安全更新 dir/env（0600 權限、原子寫入、拒絕符號連結）。
// 既有白名單鍵若未出現在 updates 中會被保留；updates 中值為空字串的鍵會被移除。
func SaveEnvFile(dir string, updates map[string]string) error {
	if dir == "" {
		return ErrEnvUnsafeTarget
	}
	if err := ensureSafeEnvDir(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, EnvFileName)
	var warnings strings.Builder
	existing, err := readEnvFile(dir, nil, &warnings)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("拒絕覆寫 %s：%s：%w", envFileLabel, strings.TrimSpace(warnings.String()), err)
	}
	merged := map[string]string{}
	for k, v := range existing {
		if envFileKeys[k] && v != "" {
			merged[k] = v
		}
	}
	for k, v := range updates {
		if !envFileKeys[k] {
			continue
		}
		if v == "" {
			delete(merged, k)
			continue
		}
		if err := validateEnvValue(k, v); err != nil {
			return err
		}
		merged[k] = v
	}
	if len(merged) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(merged[k])
		b.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(dir, ".env-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// 寫入前再確認目標仍非符號連結
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return ErrEnvUnsafeTarget
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ClearEnvAPIKey 移除 dir/env 內的 LLM_API_KEY（以及指向 http/openai 的 LLM_PROVIDER，
// 讓 SideEye 可自動退回本機 CLI），並清除舊版 dir/api_key（若存在且非符號連結）。
func ClearEnvAPIKey(dir string) error {
	if dir == "" {
		return ErrEnvUnsafeTarget
	}
	existing := LoadEnvFile(dir, nil, io.Discard)
	updates := map[string]string{"LLM_API_KEY": ""}
	if p := strings.ToLower(strings.TrimSpace(existing["LLM_PROVIDER"])); p == "http" || p == "openai" {
		updates["LLM_PROVIDER"] = ""
	}
	if err := SaveEnvFile(dir, updates); err != nil {
		return err
	}
	keyPath := filepath.Join(dir, "api_key")
	if info, err := os.Lstat(keyPath); err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() {
		_ = os.Remove(keyPath)
	}
	return nil
}

func ensureSafeEnvDir(dir string) error {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrEnvUnsafeTarget
	}
	return nil
}

// MaskAPIKey 把金鑰遮罩成適合在介面顯示的短字樣，絕不回顯完整密鑰且不使用中圓點。
func MaskAPIKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	runes := []rune(key)
	if len(runes) < 12 {
		return "****"
	}
	prefix := ""
	if strings.HasPrefix(key, "sk-") {
		prefix = "sk-"
	} else if idx := strings.IndexByte(key, '-'); idx > 0 && idx <= 4 {
		prefix = key[:idx+1]
	}
	if len(runes)-len([]rune(prefix))-4 < 6 {
		return "****"
	}
	return prefix + "****" + string(runes[len(runes)-4:])
}
