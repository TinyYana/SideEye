// Package sqliteuri 把檔案路徑轉成 SQLite URI，讓稽核日誌與決策帳本對同一個 --db 路徑開到同一個檔案。
package sqliteuri

import (
	"net/url"
	"path/filepath"
	"strings"
)

// Memory 是 SQLite 的記憶體資料庫名稱，原樣傳給驅動。
const Memory = ":memory:"

// DSN 回傳 path 的 file: URI。路徑中的 ?、#、% 一律百分比編碼，避免驅動把檔名當成查詢字串截斷而另建新檔。
// params 是不含 "?" 的 URI 參數（例如 "mode=ro"），空字串代表不帶參數。Memory 原樣回傳。
func DSN(path, params string) (string, error) {
	if path == Memory {
		return path, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.ToSlash(abs)
	if !strings.HasPrefix(abs, "/") { // Windows 的 C:/x 要寫成 /C:/x
		abs = "/" + abs
	}
	dsn := (&url.URL{Scheme: "file", Path: abs}).String()
	if params != "" {
		dsn += "?" + params
	}
	return dsn, nil
}
