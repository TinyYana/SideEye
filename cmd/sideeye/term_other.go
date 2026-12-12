//go:build !darwin && !freebsd && !openbsd && !netbsd && !linux && !windows

package main

import (
	"os"
	"syscall"
)

func termRaw(int) (func(), error)        { return func() {}, nil }
func termSize(int) (int, int)            { return 80, 24 }
func tuiExitSignals() []os.Signal        { return []os.Signal{os.Interrupt, syscall.SIGTERM} }
func watchResize(int) (<-chan struct{}, func()) { return nil, func() {} }
