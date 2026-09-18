//go:build windows

package main

// raiseFDLimit 在 Windows 上是 no-op：Windows 没有 RLIMIT_NOFILE 概念，
// fd 上限由系统全局资源决定（实际上几乎无限制）。
func raiseFDLimit(target int) (uint64, error) {
	return uint64(target), nil
}
