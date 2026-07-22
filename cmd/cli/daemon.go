package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"sync"

	"p2punch/internal/session"
)

// Daemon 是 CLI daemon 的核心状态（对标桌面 App，去 wails ctx）。
//
// Phase 1：HTTP server + 配置加载骨架；Phase 2：SSE 事件 + 连接重连循环 + 连接 REST 端点。
type Daemon struct {
	apiAddr    string
	configPath string
	cfg        Config
	hub        *sseHub // SSE 事件广播（Phase 2，对标桌面 wails EventsEmit）

	// 连接状态镜像（对标桌面 App.status/...）；连接循环里改写。
	mu        sync.Mutex
	state     string // disconnected | connecting | connected
	transport string // secure | ""
	mode      string // 当前尝试/已建立的 mode
	local     string
	remote    string

	// 以下为 Phase 2 连接循环所需的运行时字段，此处仅占位声明（不赋值/不读写）。
	sess       session.Session    // 连接成功后由 runConnection 赋值
	cancelFn   context.CancelFunc // 连接 context 取消函数
	stopping   bool               // 主动断开标志（区别于 session 自然结束）
	loopID     uint64             // 重连循环代际（新 Connect 递增，旧循环自退）
	tunnelCfgs []TunnelConfig     // 用户配置的隧道（持久化 + 重连自愈）
	persistMu  sync.Mutex         // 串行化配置读-改-写，防并发丢更新
}

// NewDaemon 构造 daemon：加载配置，用 room/modes 覆盖（flag > 配置文件）。
// 持久化的 tunnelConfigs 拷到运行时 tunnelCfgs，供 list/add/remove handler 与
// 重连循环共享同一份内存；持久化重建是单一来源（文件 → 内存 → 文件）。
func NewDaemon(api, configPath, roomOverride, modesOverride string) (*Daemon, error) {
	cfg := LoadConfig(configPath)
	if roomOverride != "" {
		cfg.Room = roomOverride
	}
	if modesOverride != "" {
		cfg.Modes = modesOverride
	}
	return &Daemon{
		apiAddr:    api,
		configPath: configPath,
		cfg:        cfg,
		hub:        newSSEHub(),
		state:      "disconnected",
		tunnelCfgs: append([]TunnelConfig(nil), cfg.TunnelConfigs...),
	}, nil
}

// ServeHTTP 启动 HTTP API + 静态前端托管（非阻塞：ListenAndServe 在 goroutine）。
// main 在调用后阻塞于 SIGINT/SIGTERM，再调 Shutdown。
func (d *Daemon) ServeHTTP() {
	mux := http.NewServeMux()
	d.registerAPI(mux)

	dist, err := fs.Sub(distFS, "frontend/dist")
	if err != nil {
		log.Fatalf("embed dist: %v", err)
	}
	mux.Handle("/", http.FileServer(http.FS(dist)))

	log.Printf("p2punchd listening on %s", d.apiAddr)
	go func() {
		if err := http.ListenAndServe(d.apiAddr, mux); err != nil {
			log.Fatalf("http: %v", err)
		}
	}()
}

// Shutdown 优雅退出。Phase 1 占位；Phase 2 实现：断开当前连接 + 关 HTTP server。
func (d *Daemon) Shutdown() {}

// writeJSON 统一 JSON 响应。
func writeJSON(w http.ResponseWriter, v any, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
