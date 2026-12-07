//go:build unix

package main

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// readFileWithPoll 讀取無法使用 SetReadDeadline 的 *os.File（例如繼承的阻塞 pipe fd）。
// Poll 只負責等待可讀，真正 Read 時至少有一個 byte 可用，不會卡住等待 goroutine。
func readFileWithPoll(f *os.File, max int, total time.Duration) ([]byte, bool) {
	fd := int32(f.Fd())
	deadline := time.Now().Add(total)
	var out []byte
	buf := make([]byte, 32<<10)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return out, true
		}
		timeout := int(remaining / time.Millisecond)
		if timeout < 1 {
			timeout = 1
		}
		fds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
		n, err := unix.Poll(fds, timeout)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return out, true
		}
		if n == 0 {
			return out, true
		}
		if fds[0].Revents == 0 {
			continue
		}
		nr, readErr := f.Read(buf)
		if nr > 0 {
			out = append(out, buf[:nr]...)
			if len(out) > max {
				return nil, true
			}
			if json.Valid(out) {
				return out, true
			}
		}
		if readErr != nil || nr == 0 {
			return out, true
		}
	}
}
