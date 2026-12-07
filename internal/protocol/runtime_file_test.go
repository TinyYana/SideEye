package protocol

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSaveRuntimeIsAtomicAndPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "runtime.json")
	rt := validRuntime()
	if err := SaveRuntime(path, rt); err != nil {
		t.Fatal(err)
	}
	got, err := LoadRuntime(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Started.Equal(rt.Started) {
		t.Fatalf("round trip Started = %v, want %v", got.Started, rt.Started)
	}
	got.Started = rt.Started
	if got != rt {
		t.Fatalf("round trip = %+v, want %+v", got, rt)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := st.Mode().Perm(); perm != 0o600 {
			t.Fatalf("runtime.json mode = %o, want 600", perm)
		}
		dir, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if perm := dir.Mode().Perm(); perm != 0o700 {
			t.Fatalf("runtime dir mode = %o, want 700", perm)
		}
	}
	// 覆寫時不得留下暫存檔。
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("dir has %d entries, want 1", len(entries))
	}
}

func TestSaveRuntimeRejectsInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.json")
	rt := Runtime{Version: 1, Addr: "0.0.0.0:1", Token: "short", PID: 1, Started: time.Unix(1, 0)}
	if err := SaveRuntime(path, rt); err == nil {
		t.Fatal("invalid runtime accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid save created %s", path)
	}
}
