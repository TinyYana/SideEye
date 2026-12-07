// Package config 解析 ~/.sideeye/config.toml 與 ~/.sideeye 的路徑解析。
// 目前只有 5.4 的 [filter] ignore_env；其餘設定待 M1.5 加入。
package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// MaxConfigBytes 限制設定檔大小，避免錯誤路徑讀入巨大檔案。
const MaxConfigBytes = 64 << 10

// File 是 config.toml 的內容。
type File struct {
	Filter Filter `toml:"filter"`
}

// Filter 決定哪些環境變數代表無人背景 worker。預設為空，見 docs/SPEC.md 5.4。
type Filter struct {
	IgnoreEnv []string `toml:"ignore_env"`
}

// Home 回傳 SideEye 的資料目錄。SIDEEYE_HOME 只為測試與隔離環境覆寫。
func Home() string {
	if dir := os.Getenv("SIDEEYE_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".sideeye")
}

// RuntimePath 回傳常駐實例的 runtime.json 路徑。SIDEEYE_RUNTIME 供測試指向暫存檔。
func RuntimePath() string {
	if path := os.Getenv("SIDEEYE_RUNTIME"); path != "" {
		return path
	}
	if dir := Home(); dir != "" {
		return filepath.Join(dir, "runtime.json")
	}
	return ""
}

// Path 回傳 ~/.sideeye 下的檔案路徑。
func Path(name string) string {
	if dir := Home(); dir != "" {
		return filepath.Join(dir, name)
	}
	return ""
}

// Load 讀取並驗證設定檔。檔案不存在時回傳零值，讓預設配置可用。
func Load(path string) (File, error) {
	var f File
	if path == "" {
		return f, nil
	}
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return f, nil
		}
		return f, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxConfigBytes+1))
	if err != nil {
		return f, err
	}
	if len(data) > MaxConfigBytes {
		return f, fmt.Errorf("%s 超過上限 %d bytes", path, MaxConfigBytes)
	}
	if err := toml.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("%s 不合法：%w", path, err)
	}
	for i, name := range f.Filter.IgnoreEnv {
		if name == "" {
			return f, fmt.Errorf("filter.ignore_env[%d] 不可為空字串", i)
		}
	}
	return f, nil
}
