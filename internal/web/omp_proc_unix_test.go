//go:build !windows

package web

import (
	"context"
	"os/exec"
	"syscall"
)

// Unix 驗證逾時與關閉伺服器會一併終止孫程序。
func hangProbePID(ctx context.Context) int {
	cmd := exec.CommandContext(ctx, "sleep", "600")
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	return cmd.Process.Pid
}

func probeExited(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }
