//go:build !unix

package main

import (
	"os"
	"time"
)

// 非 Unix 平台沒有 poll 路徑；SetReadDeadline 可用時已在上層處理，否則退回可取消 goroutine。
func readFileWithPoll(*os.File, int, time.Duration) ([]byte, bool) { return nil, false }
