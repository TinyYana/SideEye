//go:build windows

package provider

import "os/exec"

func setProcessGroup(*exec.Cmd) {}

// Windows 沒有 POSIX 行程群組；只能終止直接子程序，孫程序仍可能殘留（待 Job Object 實測後補強）。
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
