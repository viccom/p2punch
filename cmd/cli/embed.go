package main

import "embed"

// distFS 嵌入前端构建产物。Phase 1 仅含占位 index.html；Phase 4 起替换为实际 Web UI。
//
//go:embed frontend/dist
var distFS embed.FS
