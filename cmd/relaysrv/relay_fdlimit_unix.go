//go:build !windows

package main

import "syscall"

// raiseFDLimit 尝试把进程的 RLIMIT_NOFILE 提升到至少 target。
// Linux/macOS/BSD 通用实现。
func raiseFDLimit(target int) (uint64, error) {
	var rlim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlim); err != nil {
		return 0, err
	}
	if rlim.Cur >= uint64(target) {
		return rlim.Cur, nil
	}
	newCur := uint64(target)
	if newCur > rlim.Max {
		newCur = rlim.Max
	}
	rlim.Cur = newCur
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &rlim); err != nil {
		return rlim.Cur, err
	}
	syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlim)
	return rlim.Cur, nil
}
