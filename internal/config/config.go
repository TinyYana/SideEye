// Package config 解析 ~/.sideeye/config.toml 與 ~/.sideeye 的路徑解析。
// 目前只有 5.4 的 [filter] ignore_env；其餘設定待 M1.5 加入。
package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// MaxConfigBytes 限制設定檔大小，避免錯誤路徑讀入巨大檔案。
const MaxConfigBytes = 64 << 10

// File 是 config.toml 的內容。
type File struct {
	Filter      Filter      `toml:"filter"`
	Preferences Preferences `toml:"preferences,omitempty"`
}

// Filter 決定哪些環境變數代表無人背景 worker。預設為空，見 docs/SPEC.md 5.4。
type Filter struct {
	IgnoreEnv []string `toml:"ignore_env"`
}

// Preferences 記錄常駐實例的介入靈敏度與說話語氣偏好。
type Preferences struct {
	Sensitivity string `toml:"sensitivity,omitempty"`
	Voice       string `toml:"voice,omitempty"`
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
	data, err := readConfig(path)
	if err != nil {
		return File{}, err
	}
	return parseConfig(path, data)
}

func readConfig(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxConfigBytes {
		return nil, fmt.Errorf("%s 超過上限 %d bytes", path, MaxConfigBytes)
	}
	return data, nil
}

func parseConfig(path string, data []byte) (File, error) {
	var f File
	if err := toml.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("%s 不合法：%w", path, err)
	}
	for i, name := range f.Filter.IgnoreEnv {
		if name == "" {
			return f, fmt.Errorf("filter.ignore_env[%d] 不可為空字串", i)
		}
	}
	if f.Preferences.Sensitivity != "" {
		switch f.Preferences.Sensitivity {
		case "conservative", "balanced", "proactive":
		default:
			return f, fmt.Errorf("preferences.sensitivity 不合法：%q", f.Preferences.Sensitivity)
		}
	}
	if f.Preferences.Voice != "" {
		switch f.Preferences.Voice {
		case "dry_wit", "gremlin", "mentor":
		default:
			return f, fmt.Errorf("preferences.voice 不合法：%q", f.Preferences.Voice)
		}
	}
	return f, nil
}

// SavePreferences 原子更新 config.toml 的 [preferences] 區段，保留既有 [filter] 設定。
func SavePreferences(path, sensitivity, voice string) error {
	if path == "" {
		return fmt.Errorf("config.toml 路徑不可為空")
	}
	sensitivity = strings.TrimSpace(sensitivity)
	voice = strings.TrimSpace(voice)
	switch sensitivity {
	case "", "conservative", "balanced", "proactive":
	default:
		return fmt.Errorf("不支援的靈敏度：%q", sensitivity)
	}
	switch voice {
	case "", "dry_wit", "gremlin", "mentor":
	default:
		return fmt.Errorf("不支援的說話語氣：%q", voice)
	}
	data, err := readConfig(path)
	if err != nil {
		return err
	}
	f, err := parseConfig(path, data)
	if err != nil {
		return err
	}
	prefs := Preferences{Sensitivity: sensitivity, Voice: voice}
	if f.Preferences == prefs {
		return nil
	}
	data, err = patchPreferences(data, prefs)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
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
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// 寫回前比對完整 TOML 語意，避免把多行字串內的文字誤當成區段或鍵。
func patchPreferences(data []byte, prefs Preferences) ([]byte, error) {
	var want map[string]any
	if err := toml.Unmarshal(data, &want); err != nil {
		return nil, err
	}
	if want == nil {
		want = map[string]any{}
	}
	table, _ := want["preferences"].(map[string]any)
	if table == nil {
		table = map[string]any{}
		want["preferences"] = table
	}
	table["sensitivity"] = prefs.Sensitivity
	table["voice"] = prefs.Voice
	nl := "\n"
	text := string(data)
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	lines := strings.Split(strings.TrimSuffix(text, nl), nl)
	if text == "" {
		lines = nil
	}
	header := regexp.MustCompile(`^\[\s*preferences\s*\]\s*(#.*)?$`)
	assignment := regexp.MustCompile(`^(\s*(sensitivity|voice)\s*=\s*)("[^"]*"|'[^']*')(\s*(#.*)?)$`)
	start, end := -1, len(lines)
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "[") {
			continue
		}
		if start >= 0 {
			end = i
			break
		}
		if header.MatchString(t) {
			start = i + 1
		}
	}
	if start < 0 {
		if len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "[preferences]")
		start = len(lines)
		end = start
	}
	var extra []string
	for _, key := range []string{"sensitivity", "voice"} {
		value := fmt.Sprintf("%q", table[key])
		found := false
		for i := start; i < end; i++ {
			m := assignment.FindStringSubmatch(lines[i])
			if m != nil && m[2] == key {
				lines[i] = m[1] + value + m[4]
				found = true
				break
			}
		}
		if !found {
			extra = append(extra, key+" = "+value)
		}
	}
	lines = append(lines[:start:start], append(extra, lines[start:]...)...)
	result := strings.Join(lines, nl)
	if text == "" || strings.HasSuffix(text, "\n") {
		result += nl
	}
	var got map[string]any
	if len(result) > MaxConfigBytes || toml.Unmarshal([]byte(result), &got) != nil || !reflect.DeepEqual(got, want) {
		return nil, fmt.Errorf("無法安全更新 [preferences]，已保留原檔")
	}
	return []byte(result), nil
}
