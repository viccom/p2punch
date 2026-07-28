package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	selfupdate "github.com/viccom/go-selfupdater"

	"p2punch/internal/update"
	"p2punch/internal/version"
)

func main() {
	api := flag.String("api", ":45580", "HTTP API 监听地址")
	configPath := flag.String("config", defaultConfigPath(), "配置文件路径")
	room := flag.String("room", "", "覆盖配置 room")
	modes := flag.String("modes", "", "覆盖配置 modes（逗号分隔）")
	relay := flag.String("relay", "", "relay server host:port（v4-relay mode 用）")
	checkUpdate := flag.Bool("check-update", false, "检查是否有新版本（不升级），打印后退出")
	selfUpdate := flag.Bool("self-update", false, "检查新版本并升级，下载后重启")
	flag.Parse()

	if *checkUpdate {
		handleCheckUpdateCLI()
		return
	}
	if *selfUpdate {
		handleSelfUpdateCLI()
		return
	}

	d, err := NewDaemon(*api, *configPath, *room, *modes, *relay)
	if err != nil {
		log.Fatalf("daemon: %v", err)
	}
	// 清理上次自升级残留的 .old 备份：Windows 上运行进程锁定旧 .old，升级时无法删除，
	// go-selfupdater 要求启动时调 CleanupStaleBackup 清除（Linux/macOS 升级时已即时清）。
	if exe, err := os.Executable(); err == nil {
		_ = selfupdate.CleanupStaleBackup(exe + ".old")
	}
	d.AutoConnect()
	d.ServeHTTP()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	d.Shutdown()
}

// defaultConfigPath 返回 cli 配置文件默认路径（Linux: ~/.config/p2punch/cli.json）。
// 仅计算字符串（用作 flag 默认值），不做 MkdirAll 副作用——目录由 SaveConfig/configPath 按需创建。
func defaultConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return filepath.Join(os.Getenv("HOME"), ".config", "p2punch", "cli.json")
	}
	return filepath.Join(dir, "p2punch", "cli.json")
}

func handleCheckUpdateCLI() {
	if version.Version == "" || version.Version == "dev" {
		fmt.Fprintln(os.Stderr, "Error: cannot check update for dev build")
		os.Exit(1)
	}
	src := selfupdate.NewHTTPSource(update.UpdateURL())
	u := selfupdate.New(src, version.Version)
	release, err := u.Check()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if release == nil {
		fmt.Printf("p2punchd %s is up to date (%s/%s)\n",
			version.Version, runtime.GOOS, runtime.GOARCH)
		return
	}
	fmt.Printf("Update available: %s → %s\n", version.Version, release.Version)
	if asset, err := release.AssetForCurrentPlatform(); err == nil {
		fmt.Printf("  URL:    %s\n  SHA256: %s\n  Size:   %d bytes\n",
			asset.URL, asset.SHA256, asset.Size)
	}
	fmt.Println("\nRun with -self-update to upgrade.")
}

func handleSelfUpdateCLI() {
	if version.Version == "" || version.Version == "dev" {
		fmt.Fprintln(os.Stderr, "Error: cannot update dev build")
		os.Exit(1)
	}
	src := selfupdate.NewHTTPSource(update.UpdateURL())
	u := selfupdate.New(src, version.Version,
		selfupdate.WithLogger(func(format string, args ...any) {
			fmt.Printf(format+"\n", args...)
		}),
	)
	release, err := u.Check()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if release == nil {
		fmt.Printf("p2punchd %s is already up to date.\n", version.Version)
		return
	}
	fmt.Printf("Updating %s → %s ...\n", version.Version, release.Version)
	if err := u.UpdateAndRestart(release); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}