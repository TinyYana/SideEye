// Package lockfile 提供跨程序的檔案所有權鎖。鎖檔留在原路徑，移除鎖檔會產生新舊 inode 的競態。
package lockfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrLocked 代表鎖已被其他程序持有。
var ErrLocked = errors.New("已被其他程序持有")

// Lock 是持有中的檔案鎖。
type Lock struct {
	f *os.File
}

// Acquire 以非阻擋方式取得 path 的排他鎖。目錄不存在時以 0700 建立。
func Acquire(path string) (*Lock, error) {
	if path == "" {
		return nil, errors.New("鎖路徑不可為空")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		if errors.Is(err, errWouldBlock) {
			return nil, fmt.Errorf("%s：%w", path, ErrLocked)
		}
		return nil, fmt.Errorf("鎖定 %s：%w", path, err)
	}
	return &Lock{f: f}, nil
}

// Close 釋放鎖。可重複呼叫。
func (l *Lock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := unlockFile(l.f)
	if closeErr := l.f.Close(); err == nil {
		err = closeErr
	}
	l.f = nil
	return err
}
