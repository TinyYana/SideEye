//go:build windows

package web

import (
	"os"
	"os/exec"
	"strconv"
)

func setProcessGroup(*exec.Cmd) {}

// Windows 沒有 POSIX 行程群組，先要求系統終止整個子程序樹。
func killProcessGroup(pid int) {
	if pid <= 1 {
		return
	}
	if exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/T", "/F").Run() == nil {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
