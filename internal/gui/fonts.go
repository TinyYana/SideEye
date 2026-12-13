package gui

import (
	"path/filepath"
	"strings"
)

const (
	// windowsCJKFamily 是 Windows 額外以 ui.RegisterFont 載入的繁中字型別名，掛在系統字體鏈尾端當保底。
	windowsCJKFamily = "SideEyeCJK"
	// windowsFontStack 確保 Windows 10/11 優先用 Segoe UI 配微軟正黑體，無繁中語言包時仍可退回已註冊的 CJK 字型檔。
	windowsFontStack = "Segoe UI, Microsoft JhengHei UI, Microsoft JhengHei, Yu Gothic UI, Microsoft YaHei UI, " + windowsCJKFamily
)

// windowsCJKFontFiles 是 Windows 10/11 內建繁體與中日韓系統字型檔（依優先順序）。
var windowsCJKFontFiles = []string{
	"msjh.ttc",
	"msjhbd.ttc",
	"msjh.ttf",
	"YuGothM.ttc",
	"msyh.ttc",
	"simsun.ttc",
}

// windowsCJKFontPaths 依 Windows 系統目錄組出繁中與中日韓字型候選路徑清單。
func windowsCJKFontPaths(windir string) []string {
	dir := strings.TrimSpace(windir)
	if dir == "" {
		dir = `C:\Windows`
	}
	// Windows 路徑在非 Windows 測試環境中也要維持反斜線或標準拼接
	fontsDir := filepath.Join(dir, "Fonts")
	if strings.Contains(dir, `\`) && filepath.Separator != '\\' {
		fontsDir = strings.TrimRight(dir, `\`) + `\Fonts`
	}
	out := make([]string, 0, len(windowsCJKFontFiles))
	for _, name := range windowsCJKFontFiles {
		if strings.Contains(fontsDir, `\`) && filepath.Separator != '\\' {
			out = append(out, fontsDir+`\`+name)
		} else {
			out = append(out, filepath.Join(fontsDir, name))
		}
	}
	return out
}
