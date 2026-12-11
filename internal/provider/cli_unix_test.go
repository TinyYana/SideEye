//go:build !windows

package provider

import (
	"context"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// 逾時要殺掉整個行程群組：leader 與它啟動的孫程序都必須消失，且不能等孫程序放開 stdout。
func TestCLITimeoutKillsWholeProcessGroup(t *testing.T) {
	pidFile := t.TempDir() + "/pids"
	t.Setenv("SE_CLI_PIDFILE", pidFile)
	p := helperCLI(t, CLIOmp, "sleep", "")
	p.timeout = 600 * time.Millisecond

	start := time.Now()
	_, err := p.Complete(context.Background(), Request{User: "U"})
	if err == nil || !strings.Contains(err.Error(), "沒有完成") {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("逾時後 %s 才返回，孫程序握住 stdout 時不該卡到 WaitDelay", elapsed)
	}
	data, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatalf("helper 沒有寫出 pid：%v", rerr)
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		t.Fatalf("pid 檔內容：%q", data)
	}
	for _, f := range fields {
		pid, _ := strconv.Atoi(f)
		deadline := time.Now().Add(3 * time.Second)
		for alive(pid) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if alive(pid) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("行程 %d 在逾時後仍存活", pid)
		}
	}
}

func TestCLIContextCancelStopsCall(t *testing.T) {
	t.Setenv("SE_CLI_PIDFILE", t.TempDir()+"/pids")
	p := helperCLI(t, CLIClaude, "sleep", "")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := p.Complete(ctx, Request{User: "U"})
	if err == nil || !strings.Contains(err.Error(), "取消") {
		t.Fatalf("err = %v", err)
	}
}
