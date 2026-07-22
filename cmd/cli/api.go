package main

import (
	"encoding/json"
	"net/http"

	"p2punch/internal/engine"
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
	if err := validateRoom(opts.Room); err != nil {
		writeJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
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
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	cfg := LoadConfig(d.configPath)
	cfg.Room = opts.Room
	cfg.Modes = opts.Modes
	cfg.STUN = opts.STUN
	cfg.MQTTBrokers = opts.MQTTBrokers
	cfg.ListenPort = opts.ListenPort
	if err := SaveConfig(d.configPath, cfg); err != nil {
		writeJSON(w, err.Error(), http.StatusInternalServerError)
		return
	}
	d.cfg = cfg
	writeJSON(w, cfg, http.StatusOK)
}
