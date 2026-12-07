package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/TinyYana/SideEye/internal/config"
	"github.com/TinyYana/SideEye/internal/server"
)

// serve 啟動 M1 的無 GUI 常駐實例；GUI 接上同一台伺服器後可移除這個過渡子命令。
func serve(args []string, stderr io.Writer) int {
	fs := newFlagSet("serve")
	runtimePath := fs.String("runtime", config.RuntimePath(), "runtime.json 路徑")
	socket := fs.String("socket", "", "改用 UDS 路徑（預設綁 127.0.0.1 隨機埠）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	s, err := server.Start(server.Options{RuntimePath: *runtimePath, SocketPath: *socket})
	if err != nil {
		fmt.Fprintf(stderr, "sideeye serve: %v\n", err)
		return 1
	}
	defer s.Close()
	rt := s.Runtime()
	fmt.Fprintf(stderr, "sideeye serve: 監聽 %s，runtime.json=%s\n", rt.Addr, *runtimePath)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	<-sig
	return 0
}

// newFlagSet 讓子命令共用一致的錯誤輸出設定；呼叫端只處理回傳錯誤。
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}
