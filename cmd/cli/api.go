package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"p2punch/internal/engine"
	"p2punch/internal/misc"
	"p2punch/internal/session"
	"p2punch/internal/tunnel"
	"p2punch/internal/update"
	"p2punch/internal/version"
)

// registerAPI 注册所有 /api/* 路由到 mux（ServeHTTP 负责静态前端托管，不在此）。
func (d *Daemon) registerAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"ok": "1"}, http.StatusOK)
	})
	mux.HandleFunc("/api/events", d.hub.handler)
	mux.HandleFunc("/api/status", d.handleStatus)
	mux.HandleFunc("/api/connect", d.handleConnect)
	mux.HandleFunc("/api/disconnect", d.handleDisconnect)
	mux.HandleFunc("/api/config", d.handleConfig)
	mux.HandleFunc("/api/receivedir", d.handleSetReceiveDir)

	// 隧道配置 CRUD（Go 1.22 方法+路径模式；{i} 走 PathValue）。
	mux.HandleFunc("GET /api/tunnels", d.handleListTunnels)
	mux.HandleFunc("POST /api/tunnels", d.handleAddTunnel)
	mux.HandleFunc("PUT /api/tunnels/{i}", d.handleUpdateTunnel)
	mux.HandleFunc("DELETE /api/tunnels/{i}", d.handleRemoveTunnel)

	// 消息 / 测速 / 文件上传（POST-only，方法校验在 handler 内，与 connect 系列一致）。
	mux.HandleFunc("/api/message", d.handleSendMessage)
	mux.HandleFunc("/api/speedtest", d.handleSpeedtest)
	mux.HandleFunc("/api/sendfile", d.handleSendFile)

	// 自升级（dev build 自动禁用）
	mux.HandleFunc("/api/update/check", update.HandleCheckUpdate)
	mux.HandleFunc("/api/update", update.HandleSelfUpdate)
	mux.HandleFunc("/api/update/progress", update.HandleUpdateProgress)

	// 版本 + runtime 信息（运维展示；让 internal/version.GetSystemInfo 有用途）
	mux.HandleFunc("/api/version", d.handleVersion)
}

// handleVersion GET /api/version —— 返回当前版本 + runtime 信息（对标桌面 App.Version）。
func (d *Daemon) handleVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, version.GetSystemInfo(), http.StatusOK)
}

func (d *Daemon) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.statusSnapshot(), http.StatusOK)
}

// handleConnect 校验 room/modes，置 connecting，启动 runConnection 重连循环。
// 参考桌面 App.Connect：锁 + 校验 disconnected + 设 connecting + loopID++ + stopping=false。
func (d *Daemon) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var opts ConnectOpts
	if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	// room 强制 effective（需求 1）：空 → 补 effective；非空且 != effective → 400
	// （room 由 -room 或本机 ID 决定，不可通过 API 改）。
	eff := d.effectiveRoom()
	if opts.Room != "" && opts.Room != eff {
		writeJSON(w, "room 由 -room 启动参数或本机 ID 决定，不可通过 API 修改", http.StatusBadRequest)
		return
	}
	opts.Room = eff
	modeList, err := engine.ParseModes(opts.Modes)
	if err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	if d.state != "disconnected" {
		d.mu.Unlock()
		writeJSON(w, "already connecting/connected; disconnect first", http.StatusConflict)
		return
	}
	d.state = "connecting"
	d.mode = ""
	d.stopping = false             // 新连接重置退出标志
	d.loopID++                     // 递增 loopID，旧重连循环检测不匹配自动退出
	id := d.loopID
	d.mu.Unlock()
	d.emitStatus()

	go d.runConnection(opts, modeList, id)
	writeJSON(w, map[string]string{"ok": "1"}, http.StatusOK)
}

// handleDisconnect 取消当前连接并等待 session 收尾。
// 参考桌面 Disconnect：锁 + cancel + sess.Close + <-Done + 状态 reset + stopping=true + emit。
func (d *Daemon) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d.mu.Lock()
	cancel := d.cancelFn
	sess := d.sess
	d.sess = nil
	d.cancelFn = nil
	d.state = "disconnected"
	d.stopping = true // 标记主动断开，runConnection 退出重连循环
	d.transport = ""
	d.mode = ""
	d.local = ""
	d.remote = ""
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		_ = sess.Close()
		<-sess.Done()
	}
	d.emitStatus()
	writeJSON(w, map[string]string{"ok": "1"}, http.StatusOK)
}

// handleConfig GET 返回当前配置；POST 更新连接参数（保留 tunnelConfigs，对标桌面 SaveConnectConfig）。
func (d *Daemon) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, d.cfg, http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var opts ConnectOpts
	if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	// SaveConnectConfig 语义：读现有（含 tunnelConfigs）→ 改连接参数 → 写回。
	// 不碰 ReceiveDir（它由 /api/receivedir 专门管，避免连接保存清空接收目录）。
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	cfg := LoadConfig(d.configPath)
	cfg.Room = d.effectiveRoom() // room 不可由 API 改（需求 1），保持当前 effective
	cfg.Modes = opts.Modes
	cfg.STUN = opts.STUN
	cfg.MQTTBrokers = opts.MQTTBrokers
	cfg.RelayServer = opts.RelayServer
	cfg.ListenPort = opts.ListenPort
	if err := SaveConfig(d.configPath, cfg); err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	d.mu.Lock()
	d.cfg = cfg // 持 d.mu 写，与 effectiveRoom 读同步（race 修复）
	d.mu.Unlock()
	writeJSON(w, cfg, http.StatusOK)
}

// handleSetReceiveDir POST /api/receivedir {dir} —— 只改接收目录，保留其他配置（读改写）。
// dir 空串=恢复 CWD；非空校验存在且为目录（misc.ValidateReceiveDir）。路径解释为 daemon
// 主机路径（远程访问 Web UI 时，不是浏览器主机路径）。
func (d *Daemon) handleSetReceiveDir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Dir string `json:"dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := misc.ValidateReceiveDir(body.Dir); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	cfg := LoadConfig(d.configPath)
	cfg.Room = d.effectiveRoom() // 防磁盘旧 room 反写运行时 effective（与 handleConfig 一致）
	cfg.ReceiveDir = body.Dir
	if err := SaveConfig(d.configPath, cfg); err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	d.mu.Lock()
	d.cfg = cfg // 持 d.mu 写，与 effectiveRoom 读同步（race 修复）
	d.receiveDir = cfg.ReceiveDir
	d.mu.Unlock()
	writeJSON(w, map[string]string{"receiveDir": cfg.ReceiveDir}, http.StatusOK)
}

// ---- Phase 3：隧道 CRUD + 消息 + 测速 + 文件上传 REST 端点 ----

// handleListTunnels GET /api/tunnels —— 配置 + 运行时状态合并。
//
// 运行时隧道（已建立的）按 (Protocol, LocalPort) 与持久化配置对齐：匹配上的标
// Active=true 并回填 ID/BytesIn/BytesOut；未匹配表示未连接或建立失败。
// 配置项永远返回（即便当前未连接），供前端展示与编辑。
func (d *Daemon) handleListTunnels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d.mu.Lock()
	configs := make([]TunnelConfig, len(d.tunnelCfgs))
	copy(configs, d.tunnelCfgs)
	sess := d.sess
	d.mu.Unlock()

	var runtime []session.TunnelInfo
	if sess != nil {
		runtime = sess.ListTunnels()
	}

	out := make([]TunnelConfigView, 0, len(configs))
	for _, c := range configs {
		v := TunnelConfigView{
			Protocol:   c.Protocol,
			LocalPort:  c.LocalPort,
			TargetHost: c.TargetHost,
			TargetPort: c.TargetPort,
			AppProto:   c.AppProto,
			User:       c.User,
		}
		for _, t := range runtime {
			if t.LocalPort == c.LocalPort && t.Protocol == c.Protocol {
				v.ID = t.ID
				v.BytesIn = t.BytesIn
				v.BytesOut = t.BytesOut
				v.Active = true
				break
			}
		}
		out = append(out, v)
	}
	writeJSON(w, out, http.StatusOK)
}

// handleAddTunnel POST /api/tunnels —— 持久化配置 + 若已连接则立即建隧道。
//
// 校验四个必填字段（Protocol/LocalPort/TargetHost/TargetPort），缺一 400。
// 写入后异步建隧道（连接中）；未连接时仅持久化，重连循环会自动恢复。
func (d *Daemon) handleAddTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var cfg TunnelConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	if cfg.Protocol == "" || cfg.LocalPort == 0 || cfg.TargetHost == "" || cfg.TargetPort == 0 {
		writeJSON(w, "missing required fields", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	d.tunnelCfgs = append(d.tunnelCfgs, cfg)
	sess := d.sess
	d.mu.Unlock()
	d.persistTunnels()

	if sess != nil {
		go func(c TunnelConfig) {
			_, _ = sess.CreateTunnel(tunnel.Params{
				Protocol:   c.Protocol,
				LocalPort:  c.LocalPort,
				TargetHost: c.TargetHost,
				TargetPort: c.TargetPort,
			})
		}(cfg)
	}
	writeJSON(w, map[string]string{"ok": "1"}, http.StatusOK)
}

// handleRemoveTunnel DELETE /api/tunnels/{i} —— 持久化 + 关闭已建隧道。
//
// 索引基于持久化数组（不是运行时）。若当前已连接且存在匹配 (Protocol, LocalPort)
// 的运行时隧道，一并 CloseTunnel。返回 200。
func (d *Daemon) handleRemoveTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	idx, err := strconv.Atoi(r.PathValue("i"))
	if err != nil {
		writeJSON(w, "invalid index", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	if idx < 0 || idx >= len(d.tunnelCfgs) {
		d.mu.Unlock()
		writeJSON(w, "index out of range", http.StatusBadRequest)
		return
	}
	removed := d.tunnelCfgs[idx]
	d.tunnelCfgs = append(d.tunnelCfgs[:idx], d.tunnelCfgs[idx+1:]...)
	sess := d.sess
	d.mu.Unlock()
	d.persistTunnels()

	if sess != nil {
		for _, t := range sess.ListTunnels() {
			if t.LocalPort == removed.LocalPort && t.Protocol == removed.Protocol {
				_ = sess.CloseTunnel(t.ID)
				break
			}
		}
	}
	writeJSON(w, map[string]string{"ok": "1"}, http.StatusOK)
}

// handleUpdateTunnel PUT /api/tunnels/{i} —— 拆旧重建。
//
// 语义同桌面 App.UpdateTunnelConfig：先关旧运行时隧道（若存在）→ 写新配置
// → 异步建新隧道。索引越界 400。配置已写但运行时建失败仅记日志，不回滚。
func (d *Daemon) handleUpdateTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	idx, err := strconv.Atoi(r.PathValue("i"))
	if err != nil {
		writeJSON(w, "invalid index", http.StatusBadRequest)
		return
	}
	var cfg TunnelConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	if idx < 0 || idx >= len(d.tunnelCfgs) {
		d.mu.Unlock()
		writeJSON(w, "index out of range", http.StatusBadRequest)
		return
	}
	old := d.tunnelCfgs[idx]
	d.tunnelCfgs[idx] = cfg
	sess := d.sess
	d.mu.Unlock()
	d.persistTunnels()

	if sess != nil {
		for _, t := range sess.ListTunnels() {
			if t.LocalPort == old.LocalPort && t.Protocol == old.Protocol {
				_ = sess.CloseTunnel(t.ID)
				break
			}
		}
		go func(c TunnelConfig) {
			_, _ = sess.CreateTunnel(tunnel.Params{
				Protocol:   c.Protocol,
				LocalPort:  c.LocalPort,
				TargetHost: c.TargetHost,
				TargetPort: c.TargetPort,
			})
		}(cfg)
	}
	writeJSON(w, map[string]string{"ok": "1"}, http.StatusOK)
}

// handleSendMessage POST /api/message {text} —— 通过当前 session 发文本。
//
// 未连接 → 400 "not connected"。session 关闭后再发由 session.SendText 返回
// ErrSessionClosed → 500。
func (d *Daemon) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess := d.currentSession()
	if sess == nil {
		writeJSON(w, "not connected", http.StatusBadRequest)
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := sess.SendText(body.Text); err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"ok": "1"}, http.StatusOK)
}

// handleSpeedtest POST /api/speedtest {mb} —— 通过当前 session 跑测速。
//
// 未连接 → 400。session.RunSpeedtest 自身会校验 mb 范围（非法 mb → error → 500）。
func (d *Daemon) handleSpeedtest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess := d.currentSession()
	if sess == nil {
		writeJSON(w, "not connected", http.StatusBadRequest)
		return
	}
	var body struct {
		MB int `json:"mb"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	res, err := sess.RunSpeedtest(body.MB)
	if err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, res, http.StatusOK)
}

// handleSendFile POST /api/sendfile —— multipart "file" 字段上传。
//
// 未连接 → 400。multipart body 上限 1 GiB（MaxBytesReader），form 缓冲 32 MiB。
// 文件先落临时盘（避免大文件占内存），再调 session.SendFile 走流式协议，
// 完成后 defer 清理临时文件。SendFile 内部打开/发送/收 ACK 失败 → 500。
func (d *Daemon) handleSendFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess := d.currentSession()
	if sess == nil {
		writeJSON(w, "not connected", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<30)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		// 超过 1GiB 上限 → 413 Payload Too Large（而非笼统 400）。
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, "file too large (max 1GiB)", http.StatusRequestEntityTooLarge)
			return
		}
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer f.Close()

	tmp, err := os.CreateTemp("", "*-"+filepath.Base(hdr.Filename))
	if err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmp, f); err != nil {
		tmp.Close()
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := tmp.Close(); err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}

	res, err := sess.SendFile(tmpPath)
	if err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, res, http.StatusOK)
}

// persistTunnels 把当前内存 tunnelCfgs 快照写回配置文件（保留其他字段）。
//
// 读-改-写走 persistMu 串行化，与 handleConfig 的持久化互不踩。内部读已释放
// d.mu（避免持锁 IO），写期间持 persistMu 防并发覆盖。
func (d *Daemon) persistTunnels() {
	d.mu.Lock()
	snapshot := append([]TunnelConfig(nil), d.tunnelCfgs...)
	d.mu.Unlock()

	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	cfg := LoadConfig(d.configPath)
	cfg.TunnelConfigs = snapshot
	_ = SaveConfig(d.configPath, cfg)
}
