//go:build unix

package main

import (
	"bytes"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func rawPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	fds := make([]int, 2)
	if err := syscall.Pipe(fds); err != nil {
		t.Fatal(err)
	}
	r := os.NewFile(uintptr(fds[0]), "stdin-pipe")
	w := os.NewFile(uintptr(fds[1]), "stdout-pipe")
	if r == nil || w == nil {
		t.Fatal("os.NewFile failed")
	}
	t.Cleanup(func() {
		r.Close()
		w.Close()
	})
	return r, w
}

func TestReadStdinInheritedBlockingPipeTimeout(t *testing.T) {
	r, _ := rawPipe(t)
	if err := r.SetReadDeadline(time.Now().Add(time.Second)); err == nil {
		t.Fatal("raw pipe unexpectedly supports deadlines; poll path not covered")
	}
	r.SetReadDeadline(time.Time{})
	before := runtime.NumGoroutine()
	start := time.Now()
	got := readStdin(r, 1<<20, 50*time.Millisecond)
	elapsed := time.Since(start)
	if got != nil {
		t.Fatalf("empty blocking pipe returned %q", got)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("blocking pipe not cancelled at total deadline: %v", elapsed)
	}
	time.Sleep(20 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+1 {
		t.Fatalf("read goroutine leaked: before=%d after=%d", before, after)
	}
}

func TestReadStdinInheritedBlockingPipeCompleteJSON(t *testing.T) {
	r, w := rawPipe(t)
	payload := []byte(`{"session_id":"s1"}`)
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	got := readStdin(r, 1<<20, time.Second)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("complete JSON waited for EOF: %v", elapsed)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload = %q", got)
	}
}
