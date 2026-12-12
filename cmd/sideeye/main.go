// Command sideeye 是單一執行檔：預設啟動桌寵，子命令 emit／serve／tui／eval／setup／doctor／ledger 供 adapter 與維運使用。
package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// version 是 var 才能用 -ldflags "-X main.version=..." 在打包時注入。
var version = "0.2.1-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "version", "--version", "-version":
		fmt.Fprintln(stdout, "sideeye", version)
		return 0
	case "emit":
		return emit(args[1:], stdin, stdout, stderr)
	case "serve":
		return serve(args[1:], stderr)
	case "tui":
		return tuiCmd(args[1:], stdin, stdout, stderr)
	case "setup":
		return runSetup(args[1:], stdout, stderr)
	case "eval":
		return evalCmd(args[1:], stdout, stderr)
	case "tui-preview":
		return tuiPreviewCmd(args[1:], stdout, stderr)
	case "doctor":
		return doctor(args[1:], stdout, stderr)
	case "ledger":
		return ledgerCmd(args[1:], stdout, stderr)
	case "":
		return desktop(args, stderr)
	default:
		if strings.HasPrefix(cmd, "-") { // 裸 sideeye 加旗標，例如 sideeye --no-gui
			return desktop(args, stderr)
		}
		fmt.Fprintf(stderr, "sideeye: 未知子命令 %q。可用：version（或 --version）、emit、serve、tui、eval、setup、doctor、tui-preview、ledger，不帶參數啟動桌寵\n", cmd)
		return 2
	}
}
