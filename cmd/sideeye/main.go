// Command sideeye 是單一執行檔：預設啟動桌寵，子命令 emit／serve／eval／setup 供 adapter 與維運使用。
package main

import (
	"fmt"
	"io"
	"os"
)

const version = "0.2.1-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "version":
		fmt.Fprintln(stdout, "sideeye", version)
		return 0
	case "emit":
		return emit(args[1:], stdin, stdout, stderr)
	case "serve":
		return serve(args[1:], stderr)
	case "setup":
		return runSetup(args[1:], stdout, stderr)
	case "", "eval":
		name := cmd
		if name == "" {
			name = "桌寵 GUI"
		}
		fmt.Fprintf(stderr, "sideeye: %s 尚未實作（M1 之後）\n", name)
		return 1
	default:
		fmt.Fprintf(stderr, "sideeye: 未知子命令 %q。可用：version、emit、serve、eval、setup，不帶參數啟動桌寵\n", cmd)
		return 2
	}
}
