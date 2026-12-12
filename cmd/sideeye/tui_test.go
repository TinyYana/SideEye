package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TinyYana/SideEye/internal/provider"
)

func TestSideEyeTUIStartsEmbeddedAndExitsOnQ(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")

	pr, pw := io.Pipe()
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan int, 1)
	go func() {
		done <- runTUI(ctx, tuiOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6,
			sensitivity: "balanced",
			poll:        80 * time.Millisecond,
		}, pr, &out, &errb)
	}()

	waitFor(t, "embedded runtime.json", func() bool {
		_, ok := probeRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return ok
	})

	// 送出 'd' 觸發自檢，再送出 'q' 乾淨離開。
	_, _ = pw.Write([]byte("d"))
	time.Sleep(150 * time.Millisecond)
	_, _ = pw.Write([]byte("q"))
	_ = pw.Close()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("runTUI exit=%d stderr=%s", code, errb.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("runTUI did not exit after q")
	}

	rendered := out.String()
	for _, want := range []string{"SideEye", "內建旁聽", "▀"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("TUI output missing %q", want)
		}
	}
	if _, err := os.Stat(os.Getenv("SIDEEYE_RUNTIME")); !os.IsNotExist(err) {
		t.Errorf("embedded daemon runtime.json should be cleaned up on exit: %v", err)
	}
}

func TestRenderTUIScreenExpandedIncludesDetailCard(t *testing.T) {
	ls := newLiveState("")
	ls.Present(card())
	st := ls.Snapshot(90, false, false, "tui")
	screen := renderTUIScreen(st, 90, 36, tuiScreenState{embedded: false, expanded: true})
	for _, want := range []string{"SideEye", "已連線", "跳過測試", "go test ./...", "STEP 2", "[1/a] 歸檔"} {
		if !strings.Contains(screen, want) {
			t.Errorf("expanded screen missing %q", want)
		}
	}
}

func TestSideEyeTUIAttachesToExistingDaemon(t *testing.T) {
	dir := isolate(t)
	t.Setenv(provider.APIKeyEnv, "")
	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()

	srvDone := make(chan int, 1)
	go func() {
		srvDone <- residentRun(srvCtx, residentOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6,
		}, io.Discard)
	}()
	waitFor(t, "daemon ready", func() bool {
		_, ok := probeRuntime(os.Getenv("SIDEEYE_RUNTIME"))
		return ok
	})

	pr, pw := io.Pipe()
	var out bytes.Buffer
	tuiDone := make(chan int, 1)
	go func() {
		tuiDone <- runTUI(context.Background(), tuiOpts{
			runtimePath: os.Getenv("SIDEEYE_RUNTIME"),
			dbPath:      filepath.Join(dir, "sideeye.db"),
			reviewEvery: 6,
			sensitivity: "balanced",
			poll:        80 * time.Millisecond,
		}, pr, &out, io.Discard)
	}()
	time.Sleep(200 * time.Millisecond)
	_, _ = pw.Write([]byte("q"))
	_ = pw.Close()

	if code := <-tuiDone; code != 0 {
		t.Fatalf("attach runTUI exit=%d", code)
	}
	if !strings.Contains(out.String(), "已連線") {
		t.Errorf("attach mode should show 已連線")
	}
	// 離開附掛的 sideeye tui 後，原本的 daemon 與 runtime.json 必須繼續活著。
	if _, ok := probeRuntime(os.Getenv("SIDEEYE_RUNTIME")); !ok {
		t.Fatal("closing attached TUI should not stop existing daemon")
	}
	srvCancel()
	<-srvDone
}
