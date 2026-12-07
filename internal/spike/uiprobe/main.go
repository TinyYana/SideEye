// Command uiprobe 只用來證明 mygo、mygoui、modernc.org/sqlite 在 CGO_ENABLED=0 下可跨平台編譯，
// 並固定規格依賴的符號。M1 末段的 30 分鐘透明穿透 Spike 完成後刪除（見 docs/MYGO_SPIKE_NOTES.md）。
package main

import (
	"database/sql"
	"fmt"

	"github.com/Cyenoch/mygoui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	_ "modernc.org/sqlite"
)

var (
	_ = mygoui.Button
	_ = sql.Open
)

func main() {
	var bm *ui.Bitmap
	view := func(c *ui.Context) {
		el := ui.Column(c).Fill().DragWindow()
		_, _, _, _ = el.Spring, el.Animate, el.AnimateWith, el.Keyframes
		ui.Image(c, bm)
		c.AnimationFrame()
	}
	mygo.App.WhenReady(func() {
		pet := mygo.NewWindow(mygo.WindowOptions{
			Transparent: true, Frameless: true, AlwaysOnTop: true, SkipTaskbar: true, DisableShadow: true,
			IgnoreMouseEvents: false, Content: ui.View(view),
		})
		pet.SetInputRegion([]mygo.Rectangle{{X: 0, Y: 0, Width: 128, Height: 128}})
		pet.SetIgnoreMouseEvents(false)
		mygo.NewWindow(mygo.WindowOptions{Panel: true, Frameless: true, Content: ui.View(view)}) // Detail Card
	})
	fmt.Println(mygo.App.Run())
}
