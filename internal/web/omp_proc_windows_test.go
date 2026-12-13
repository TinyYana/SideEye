package web

import (
	"context"
	"os"

	"golang.org/x/sys/windows"
)

// Windows 的 killProcessGroup 僅終止直接子程序。
func hangProbePID(ctx context.Context) int { return os.Getpid() }

func probeExited(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err == windows.ERROR_INVALID_PARAMETER
	}
	defer windows.CloseHandle(h)
	state, err := windows.WaitForSingleObject(h, 0)
	return err == nil && state == windows.WAIT_OBJECT_0
}
