package config

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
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
	if dir == "" {
		return nil
	}
	if warn == nil {
		warn = io.Discard
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法檢查資料目錄狀態\n", envDirLabel)
		}
		return nil
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintf(warn, "sideeye: %s 是符號連結，基於安全不讀取其中的 env 檔\n", envDirLabel)
		return nil
	}
	path := filepath.Join(dir, EnvFileName)
	info, err := os.Lstat(path)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法檢查檔案狀態\n", envFileLabel)
		}
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintf(warn, "sideeye: %s 是符號連結，基於安全不讀取\n", envFileLabel)
		return nil
	}
	if !info.Mode().IsRegular() {
		fmt.Fprintf(warn, "sideeye: %s 不是一般檔案，不讀取\n", envFileLabel)
		return nil
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(warn, "sideeye: %s 的權限是 %04o，群組或其他人可存取，不讀取；請執行 chmod 600 %s\n",
			envFileLabel, info.Mode().Perm(), envFileLabel)
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法開啟檔案\n", envFileLabel)
		return nil
	}
	defer f.Close()
	// 開啟後再確認是剛才檢查的那個檔案，避免檢查與開啟之間被換成符號連結。
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		fmt.Fprintf(warn, "sideeye: %s 在讀取前被替換，不讀取\n", envFileLabel)
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEnvFileBytes+1))
	if err != nil {
		fmt.Fprintf(warn, "sideeye: 已忽略 %s：無法讀取檔案\n", envFileLabel)
		return nil
	}
	if len(data) > maxEnvFileBytes {
		fmt.Fprintf(warn, "sideeye: %s 超過上限 %d bytes，不讀取\n", envFileLabel, maxEnvFileBytes)
		return nil
	}

	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := parseEnvLine(line)
		if !ok {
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
	return out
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
			return key, value[1 : 1+end], true
		}
	}
	if i := strings.IndexAny(value, " \t"); i >= 0 {
		if rest := strings.TrimSpace(value[i:]); strings.HasPrefix(rest, "#") {
			value = value[:i]
		}
	}
	return key, value, true
}
