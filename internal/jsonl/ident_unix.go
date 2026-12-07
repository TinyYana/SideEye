//go:build unix

package jsonl

import (
	"os"
	"syscall"
)

func fileID(_ *os.File, st os.FileInfo) (FileID, error) {
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return FileID{}, nil
	}
	return FileID{Dev: uint64(sys.Dev), Ino: uint64(sys.Ino)}, nil
}
