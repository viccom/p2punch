//go:build !windows

package main

// 非 Windows 平台无托盘集成，空实现占位（便于将来跨平台扩展）。
func initSystray(_ *App) {}
func showWindow()        {}
func HideToTray()        {}
func IsHidden() bool     { return false }
func IsQuitting() bool   { return false }
func hasTray() bool      { return false } // aH11：非 Windows 无托盘
