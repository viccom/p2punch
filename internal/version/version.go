// Package version 提供构建时注入的版本信息（通过 ldflags -X）。
// 默认值（未注入）为 "dev"/"unknown"，方便本地开发与 dev build。
package version

import (
	"fmt"
	"os"
	"runtime"
)

// 以下变量在构建时通过 ldflags 注入（见 docs/build-cli.sh / docs/build-desktop.sh）。
var (
	Version   = "dev"
	BuildDate = "unknown"
	GitHash   = "unknown"
)

// VersionString 返回形如 "v1.2.3 (githash, date)" 的可读版本字符串。
func VersionString() string {
	return fmt.Sprintf("%s (%s, %s)", Version, GitHash, BuildDate)
}

// SystemInfo 是 CLI /api/version 端点返回的运行时信息（json 标签对应 cmd/cli api 风格）。
type SystemInfo struct {
	Version    string `json:"version"`
	GitHash    string `json:"git_hash"`
	BuildDate  string `json:"build_date"`
	BinaryPath string `json:"binary_path"`
	CPUNum     int    `json:"cpu_num"`
	Goroutines int    `json:"goroutines"`
	MemAllocMB uint64 `json:"mem_alloc_mb"`
	MemSysMB   uint64 `json:"mem_sys_mb"`
}

// GetSystemInfo 返回当前二进制 + runtime 信息（用于 CLI 运维展示）。
func GetSystemInfo() SystemInfo {
	exe, _ := os.Executable()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return SystemInfo{
		Version:    Version,
		GitHash:    GitHash,
		BuildDate:  BuildDate,
		BinaryPath: exe,
		CPUNum:     runtime.NumCPU(),
		Goroutines: runtime.NumGoroutine(),
		MemAllocMB: m.Alloc / 1024 / 1024,
		MemSysMB:   m.Sys / 1024 / 1024,
	}
}