//go:build !unix && !windows

package lockfile

import (
	"errors"
	"os"
)

var errWouldBlock = errors.New("would block")

// 其他平台沒有可攜的檔案鎖；仍保留 API 讓上層編譯。
func lockFile(*os.File) error   { return nil }
func unlockFile(*os.File) error { return nil }
