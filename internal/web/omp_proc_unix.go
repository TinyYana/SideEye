//go:build !windows

package web

import (
	"os/exec"
	"syscall"
)

// setProcessGroup 讓 omp 與它啟動的所有子程序（含 go test）成為同一個行程群組，之後整組一起終止。
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup 對整個行程群組送 SIGKILL。必須在 leader 被 Wait 回收之前呼叫，
// 群組 ID 才不會被別的行程重用。
func killProcessGroup(pid int) {
	if pid > 1 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
