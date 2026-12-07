package lockfile

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestAcquireIsExclusiveAndReleases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owner.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second acquire = %v, want ErrLocked", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

func TestAcquireCreatesParent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "owner.lock")
	l, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
