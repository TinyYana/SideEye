//go:build windows

package gui

import (
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/Cyenoch/mygoui/theme"
	"github.com/egoist/mygo/ui"
)

var platformFontsOnce sync.Once

// initPlatformFonts 在 Windows 上載入內建繁中字型並設定字型保底鏈，避免繁體中文顯示為豆腐塊。
func initPlatformFonts(log io.Writer) {
	platformFontsOnce.Do(func() {
		windir := os.Getenv("WINDIR")
		if windir == "" {
			windir = os.Getenv("SystemRoot")
		}
		registered := 0
		for _, p := range windowsCJKFontPaths(windir) {
			data, err := os.ReadFile(p)
			if err != nil || len(data) == 0 {
				continue
			}
			if err := ui.RegisterFont(data, windowsCJKFamily); err != nil {
				if log != nil {
					fmt.Fprintf(log, "sideeye: 載入系統字型失敗：%v\n", err)
				}
				continue
			}
			registered++
			// 載入第一組常規與粗體（如 msjh.ttc + msjhbd.ttc）即可，避免把所有大型字庫都讀進記憶體
			if registered >= 2 {
				break
			}
		}
		theme.UpdatePreferences(func(p *theme.Preferences) {
			p.FontFamily = windowsFontStack
		})
	})
}
