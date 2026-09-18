package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"sync"

	"p2punch/internal/engine"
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
	receiveDir string             // 文件接收目录；空=CWD（getter 动态读）
	persistMu  sync.Mutex         // 串行化配置读-改-写，防并发丢更新
}

// NewDaemon 构造 daemon：加载配置，用 room/modes/relay 覆盖（flag > 配置文件）。
// 持久化的 tunnelConfigs 拷到运行时 tunnelCfgs，供 list/add/remove handler 与
// 重连循环共享同一份内存；持久化重建是单一来源（文件 → 内存 → 文件）。
func NewDaemon(api, configPath, roomOverride, modesOverride, relayOverride string) (*Daemon, error) {
	cfg := LoadConfig(configPath)
	// room 来源唯一化（需求 1）：-room 非空 → 校验后用 flag；否则强制本机 defaultRoom()，
	// 无视配置文件里的旧自定义 room（它不再作为 CLI room 来源）。
	if roomOverride != "" {
		if err := validateRoom(roomOverride); err != nil {
			return nil, fmt.Errorf("invalid -room: %w", err)
		}
		cfg.Room = roomOverride
	} else {
		cfg.Room = defaultRoom()
	}
	if modesOverride != "" {
		cfg.Modes = modesOverride
	}
	if relayOverride != "" {
		cfg.RelayServer = relayOverride
	}
	return &Daemon{
		apiAddr:    api,
		configPath: configPath,
		cfg:        cfg,
		hub:        newSSEHub(),
		state:      "disconnected",
		tunnelCfgs: append([]TunnelConfig(nil), cfg.TunnelConfigs...),
		receiveDir: cfg.ReceiveDir,
	}, nil
}

// effectiveRoom 返回当前生效的 room（-room 或本机 defaultRoom），持 mu 快照读。
// room 不可由 API 改（需求 1）：handleConnect/handleConfig 用此值，忽略请求体 room。
func (d *Daemon) effectiveRoom() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.Room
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

// AutoConnect 在 HTTP 起来前用持久化配置启动重连循环。Room 为空 → 等 POST /api/connect
// 显式触发；为非空 → 解析 modes（空串走默认链）+ loopID++ + 起 runConnection。
//
// 开机自连语义：systemd Wants=network-online.target 后启动，Room 已写入配置文件，
// 不需人工干预即可加入房间。空 room 的盒子（如首次启动）静默等待 API 调 connect。
func (d *Daemon) AutoConnect() {
	if d.cfg.Room == "" {
		log.Printf("no room configured, waiting for POST /api/connect")
		return
	}
	modeList, err := engine.ParseModes(d.cfg.Modes) // 空 = 默认链（ParseModes 内部填）
	if err != nil {
		// 配置 modes 被手动改成非法值时回退默认链，而非静默吞错（否则 modeList=nil →
		// runConnection 空链无限 "all modes failed" 退避重连，违反大声失败）。handleConnect
		// 对同样输入返 400；自连场景无 UI 可拦，故回退而非拒绝。
		log.Printf("auto-connect: invalid modes %q in config, falling back to default chain: %v", d.cfg.Modes, err)
		modeList, _ = engine.ParseModes("") // 空串必合法 → 默认链
	}
	// 与 handleConnect 对齐：先把 state 置 connecting 再启 goroutine。否则 state 要等
	// runConnection 调度进 tryConnect 才变，此窗口期 GET /api/status 返回假 disconnected，
	// 与"已在自连"的真实状态不符——这是前后端状态不一致的根因。
	d.mu.Lock()
	d.state = "connecting"
	d.stopping = false
	d.loopID++
	id := d.loopID
	d.mu.Unlock()
	d.emitStatus()
	log.Printf("auto-connect: room=%q modes=%q", d.cfg.Room, d.cfg.Modes)
	go d.runConnection(d.cfg.ConnectOpts(), modeList, id)
}

// Shutdown 优雅退出（SIGTERM 后 main 调）。取消连接 ctx → 关 session → 等收尾。
//
// 状态转移：把 sess/cancelFn 摘出、stopping=true 让重连循环自退；保留 HTTP server
// 不强杀（daemon 进程由 systemd 管理，重启时自然退出即可）。
func (d *Daemon) Shutdown() {
	d.mu.Lock()
	cancel := d.cancelFn
	sess := d.sess
	d.sess = nil
	d.cancelFn = nil
	d.stopping = true
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		_ = sess.Close()
		<-sess.Done()
	}
	log.Printf("p2punchd shut down")
}

// writeJSON 统一 JSON 响应。
func writeJSON(w http.ResponseWriter, v any, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
