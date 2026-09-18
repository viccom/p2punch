package main

import _ "embed"

// appWindowTitle 是窗口标题 + 托盘标题/tooltip 的统一文案。
const appWindowTitle = "NAT Traversal P2P"

//go:embed build/windows/icon.ico
var appIconData []byte

// getIconData 返回嵌入的应用图标（wails 模板自带的 build/windows/icon.ico）。
func getIconData() []byte { return appIconData }
