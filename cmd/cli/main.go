package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	api := flag.String("api", ":45580", "HTTP API 监听地址")
	configPath := flag.String("config", defaultConfigPath(), "配置文件路径")
	room := flag.String("room", "", "覆盖配置 room")
	modes := flag.String("modes", "", "覆盖配置 modes（逗号分隔）")
	relay := flag.String("relay", "", "relay server host:port（v4-relay mode 用）")
	flag.Parse()

	d, err := NewDaemon(*api, *configPath, *room, *modes, *relay)
	if err != nil {
		log.Fatalf("daemon: %v", err)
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
