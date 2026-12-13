//go:build windows

package provider

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// setProcessGroup 隱藏 Windows 子程序的 console 視窗，避免桌面版背景審查時閃出黑窗。
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

// Windows 沒有 POSIX 行程群組；只能終止直接子程序，孫程序仍可能殘留（待 Job Object 實測後補強）。
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
