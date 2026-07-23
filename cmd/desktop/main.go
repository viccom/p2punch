package main

import (
	"context"
	"embed"
	"log"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// GUI 无控制台，把 log.Printf（含 engine 连接日志）重定向到文件，便于诊断连接问题。
	if dir := os.Getenv("APPDATA"); dir != "" {
		_ = os.MkdirAll(filepath.Join(dir, "p2punch"), 0o700)
		// 目录名必须与上一行 MkdirAll 一致（p2punch）；不一致时全新安装该子目录不存在，
		// os.OpenFile 不建父目录 → 失败 → 日志重定向静默失效，连接日志丢失。
		if f, err := os.OpenFile(filepath.Join(dir, "p2punch", "desktop-debug.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			log.SetOutput(f)
		}
	}
	log.Printf("desktop starting")

	app := NewApp()

	err := wails.Run(&options.App{
		Title:  appWindowTitle,
		Width:  1024,
		Height: 768,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 15, G: 17, B: 23, A: 1}, // 暗色 #0f1117
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop: true,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		OnBeforeClose: func(ctx context.Context) bool {
			if !hasTray() {
				return false // aH11：无托盘平台（非 Windows）允许正常关闭，不拦截
			}
			if IsQuitting() {
				return false // 托盘「退出」→ 真退出
			}
			HideToTray() // 关窗 → 隐藏到托盘，P2P 连接保活
			return true  // 阻止窗口关闭
		},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "nattraversal.desktop.wails.single-instance",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				showWindow() // 二次启动 → 激活已有窗口
			},
		},
		Bind: []interface{}{
			app,
		},
	})

	if err != nil {
		println("Error:", err.Error())
	}
}
