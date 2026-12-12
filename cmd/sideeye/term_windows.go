//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func termRaw(fd int) (func(), error) {
	h := windows.Handle(fd)
	var orig uint32
	if err := windows.GetConsoleMode(h, &orig); err != nil {
		return func() {}, err
	}
	raw := orig &^ (windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT)
	if err := windows.SetConsoleMode(h, raw); err != nil {
		return func() {}, err
	}
	// 同時在標準輸出啟用 VT 序列，讓 24-bit ANSI 半塊字符正確顯示。
	outHandle := windows.Handle(os.Stdout.Fd())
	var outOrig uint32
	outRestored := false
	if err := windows.GetConsoleMode(outHandle, &outOrig); err == nil {
		if err := windows.SetConsoleMode(outHandle, outOrig|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err == nil {
			outRestored = true
		}
	}
	return func() {
		_ = windows.SetConsoleMode(h, orig)
		if outRestored {
			_ = windows.SetConsoleMode(outHandle, outOrig)
		}
	}, nil
}

func termSize(fd int) (int, int) {
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(windows.Handle(fd), &info); err != nil {
		return 80, 24
	}
	cols := int(info.Window.Right - info.Window.Left + 1)
	rows := int(info.Window.Bottom - info.Window.Top + 1)
	if cols <= 0 || rows <= 0 {
		return 80, 24
	}
	return cols, rows
}

func notifyResize(chan<- os.Signal) {}
