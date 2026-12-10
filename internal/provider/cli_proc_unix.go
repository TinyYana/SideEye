//go:build !windows

package provider

import (
	"os/exec"
	"syscall"
)

// setProcessGroup 讓 CLI 與它啟動的所有子程序成為同一個行程群組，逾時時整組一起終止。
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup 對整個行程群組送 SIGKILL。exec.Cmd.Cancel 在 Wait 回收 leader 之前呼叫，群組 ID 不會被重用。
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil || cmd.Process.Pid <= 1 {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
