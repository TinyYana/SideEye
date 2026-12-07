//go:build !unix && !windows

package jsonl

import "os"

// 其他平台的 os.FileInfo 沒有穩定的檔案身分；錨點仍能偵測換檔與截斷。
func fileID(_ *os.File, _ os.FileInfo) (FileID, error) { return FileID{}, nil }
