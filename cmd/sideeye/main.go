// Command sideeye 是單一執行檔：預設啟動桌寵，子命令 emit／eval／setup 供 adapter 與維運使用。
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

const version = "0.2.1-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "version":
		fmt.Fprintln(stdout, "sideeye", version)
		return 0
	case "emit":
		return emit(args[1:], stdout, stderr)
	case "", "eval", "setup":
		name := cmd
		if name == "" {
			name = "桌寵 GUI"
		}
		fmt.Fprintf(stderr, "sideeye: %s 尚未實作（M1 之後）\n", name)
		return 1
	default:
		fmt.Fprintf(stderr, "sideeye: 未知子命令 %q。可用：version、emit、eval、setup，不帶參數啟動桌寵\n", cmd)
		return 2
	}
}

// emit 永遠不阻斷宿主 agent：任何情況都 exit 0。
// 事件由旗標識別，不讀 stdin：宿主可能不關閉寫端，讀到 EOF 會讓 hook 卡住。
// 只有 Codex 的 Stop 需要回 {"continue":true}，其餘來源與事件 stdout 保持空白，避免被宿主注入對話。
// M1 才實作 stdin 轉發至 runtime.json 指向的常駐實例，屆時必須加大小與逾時上限。
func emit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("emit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", "", "事件來源，例如 codex")
	event := fs.String("event", "", "事件類型，例如 stop")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "sideeye emit: %v（已忽略，不影響宿主）\n", err)
		return 0
	}
	if *source == "codex" && *event == "stop" {
		fmt.Fprintln(stdout, `{"continue":true}`)
	}
	return 0
}
