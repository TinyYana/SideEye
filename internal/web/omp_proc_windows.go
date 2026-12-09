//go:build windows

package web

import (
	"os"
	"os/exec"
)

func setProcessGroup(*exec.Cmd) {}

// Windows 沒有 POSIX 行程群組；只能終止直接子程序。公開部署目標是 linux/arm64。
func killProcessGroup(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
