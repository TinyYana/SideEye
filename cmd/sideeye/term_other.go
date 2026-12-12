//go:build !darwin && !freebsd && !openbsd && !netbsd && !linux && !windows

package main

import "os"

func termRaw(int) (func(), error)  { return func() {}, nil }
func termSize(int) (int, int)      { return 80, 24 }
func notifyResize(chan<- os.Signal) {}
