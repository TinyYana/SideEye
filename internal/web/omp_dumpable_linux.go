//go:build linux

package web

import "syscall"

const prSetDumpable = 4

// hardenProcess 把 sideeye-web 自己設為不可傾印，/proc/<pid>/environ 與記憶體因此對同 uid 的其他行程不可讀，
// 即使隔離的 omp 或模型寫出的測試程式與服務同一個使用者，也讀不到服務環境變數裡的金鑰。
func hardenProcess() {
	_, _, _ = syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0)
}
