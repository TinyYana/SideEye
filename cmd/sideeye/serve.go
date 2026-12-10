package main

import (
	"context"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// serve 是 `sideeye serve`：預設無 GUI 的常駐實例，M1 過渡時期的入口。加 --pet 就與裸 `sideeye` 相同。
func serve(args []string, stderr io.Writer) int {
	return resident("serve", false, args, stderr)
}

// desktop 是裸 `sideeye`：預設啟動桌寵，--no-gui 退回純伺服器。
func desktop(args []string, stderr io.Writer) int {
	return resident("sideeye", true, args, stderr)
}

func resident(name string, defaultGUI bool, args []string, stderr io.Writer) int {
	o, code := parseResident(name, defaultGUI, args, stderr)
	if code != 0 {
		return code
	}
	if o.gui {
		// mygo 自己處理 SIGINT 與 SIGTERM（等同 Quit），Run 必須佔用 main goroutine。
		return residentRun(context.Background(), o, stderr)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return residentRun(ctx, o, stderr)
}

// newFlagSet 讓子命令共用一致的錯誤輸出設定；呼叫端只處理回傳錯誤。
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}
