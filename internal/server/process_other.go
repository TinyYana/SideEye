//go:build !unix && !windows

package server

// 其他平台無法確認程序是否存活；保守地視為存活，不回收殘留 socket。
func processAlive(int) bool { return true }
