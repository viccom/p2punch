//go:build windows

package main

import (
	"log"
	"runtime"
	"sync"

	"github.com/getlantern/systray"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// trayMenuManager 持有托盘状态，所有可变字段由 mu 保护。
// 移植自 Token-Sentinel（已验证的 wails v2 + getlantern/systray 模式）。
type trayMenuManager struct {
	mu       sync.Mutex
	app      *App
	hidden   bool
	quitting bool
	ready    bool
}

var trayMgr *trayMenuManager

// initSystray 启动系统托盘。systray.Run 要求回调运行在固定 OS 线程，故 LockOSThread。
func initSystray(app *App) {
	trayMgr = &trayMenuManager{app: app}
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		systray.Run(trayOnReady, trayOnExit)
	}()
}

func trayOnReady() {
	log.Printf("tray: initializing")
	icon := getIconData()
	if len(icon) == 0 {
		log.Printf("tray: no embedded icon, using fallback")
		icon = defaultTrayIcon()
	}
	systray.SetIcon(icon)
	systray.SetTitle(appWindowTitle)
	systray.SetTooltip(appWindowTitle)

	showItem := systray.AddMenuItem("显示", "Show main window")
	systray.AddSeparator()
	quitItem := systray.AddMenuItem("退出", "Exit application")

	trayMgr.mu.Lock()
	trayMgr.ready = true
	trayMgr.mu.Unlock()
	log.Printf("tray: ready")

	go func() {
		for range showItem.ClickedCh {
			showWindow()
		}
	}()
	go func() {
		for range quitItem.ClickedCh {
			log.Printf("tray: quit clicked")
			trayMgr.mu.Lock()
			trayMgr.quitting = true
			app := trayMgr.app
			trayMgr.mu.Unlock()
			systray.Quit()
			if app != nil && app.ctx != nil {
				wailsRuntime.Quit(app.ctx)
			}
		}
	}()
}

func trayOnExit() {
	log.Printf("tray: exit")
	if trayMgr == nil {
		return
	}
	trayMgr.mu.Lock()
	trayMgr.ready = false
	trayMgr.mu.Unlock()
}

// showWindow 从托盘恢复并激活主窗口。
func showWindow() {
	if trayMgr == nil {
		return
	}
	trayMgr.mu.Lock()
	app := trayMgr.app
	trayMgr.hidden = false
	trayMgr.mu.Unlock()
	if app == nil || app.ctx == nil {
		return
	}
	wailsRuntime.WindowShow(app.ctx)
	wailsRuntime.WindowUnminimise(app.ctx)
}

// HideToTray 隐藏主窗口到托盘（P2P 连接保活）。
func HideToTray() {
	if trayMgr == nil {
		return
	}
	trayMgr.mu.Lock()
	app := trayMgr.app
	trayMgr.hidden = true
	trayMgr.mu.Unlock()
	if app == nil || app.ctx == nil {
		return
	}
	wailsRuntime.WindowHide(app.ctx)
}

// IsHidden 返回窗口是否处于托盘隐藏状态。
func IsHidden() bool {
	if trayMgr == nil {
		return false
	}
	trayMgr.mu.Lock()
	defer trayMgr.mu.Unlock()
	return trayMgr.hidden
}

// IsQuitting 区分"托盘菜单退出"（真退出）与"关窗"（隐藏保活）。
func IsQuitting() bool {
	if trayMgr == nil {
		return false
	}
	trayMgr.mu.Lock()
	defer trayMgr.mu.Unlock()
	return trayMgr.quitting
}

// hasTray 报告平台是否有托盘集成。Windows 有（关窗→隐藏保活），其他平台无（关窗→真退出）。
func hasTray() bool { return true }

// defaultTrayIcon 是 16x16 最小有效 ICO（嵌入图标缺失时的 fallback）。
func defaultTrayIcon() []byte {
	return []byte{
		0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10, 0x00, 0x00, 0x01, 0x00, 0x20, 0x00,
		0x68, 0x04, 0x00, 0x00, 0x16, 0x00, 0x00, 0x00, 0x28, 0x00, 0x00, 0x00, 0x10, 0x00,
		0x00, 0x00, 0x20, 0x00, 0x00, 0x00, 0x01, 0x00, 0x20, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
}
