package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"p2punch/internal/session"
	"p2punch/internal/tunnel"
)

// newTestDaemon 构造一个用于 API 测试的 Daemon：configPath 指向临时目录，hub 已初始化。
func newTestDaemon(t *testing.T) *Daemon {
	t.Helper()
	d := &Daemon{
		configPath: filepath.Join(t.TempDir(), "cli.json"),
		cfg:        Config{Room: "testroom123"},
		hub:        newSSEHub(),
		state:      "disconnected",
	}
	return d
}

func do(t *testing.T, d *Daemon, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	d.registerAPI(mux)
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, path, bytes.NewReader(b))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	return rec
}

func TestHandleStatusDisconnected(t *testing.T) {
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodGet, "/api/status", nil)
	if rec.Code != 200 {
		t.Fatalf("status code = %d, want 200", rec.Code)
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal: %v body=%q", err, rec.Body.String())
	}
	if st.State != "disconnected" {
		t.Errorf("state = %q, want disconnected", st.State)
	}
}

func TestHandleVersion(t *testing.T) {
	// /api/version 返回 GetSystemInfo（version + runtime 字段），让 internal/version 不再是死代码。
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodGet, "/api/version", nil)
	if rec.Code != 200 {
		t.Fatalf("status code = %d, want 200", rec.Code)
	}
	var v map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("unmarshal: %v body=%q", err, rec.Body.String())
	}
	// GetSystemInfo 总会填 version（至少 "dev"）+ binary_path + cpu_num
	if v["version"] == nil {
		t.Errorf("missing version field: %v", v)
	}
	if v["binary_path"] == nil {
		t.Errorf("missing binary_path field: %v", v)
	}
}

func TestHandleVersion_MethodNotAllowed(t *testing.T) {
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodPost, "/api/version", nil)
	if rec.Code != 405 {
		t.Errorf("POST /api/version: code = %d, want 405", rec.Code)
	}
}

func TestHandleConnectValidation(t *testing.T) {
	// 短 room → 400，不启动重连 goroutine
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodPost, "/api/connect", ConnectOpts{Room: "short"})
	if rec.Code != 400 {
		t.Errorf("short room: code = %d, want 400", rec.Code)
	}
	if d.loopID != 0 {
		t.Errorf("short room should not increment loopID, got %d", d.loopID)
	}

	// 非法 mode → 400
	rec = do(t, d, http.MethodPost, "/api/connect", ConnectOpts{Room: "testroom123", Modes: "bogus"})
	if rec.Code != 400 {
		t.Errorf("bad modes: code = %d, want 400", rec.Code)
	}
	if d.loopID != 0 {
		t.Errorf("bad modes should not increment loopID, got %d", d.loopID)
	}

	// GET → 405
	rec = do(t, d, http.MethodGet, "/api/connect", nil)
	if rec.Code != 405 {
		t.Errorf("GET connect: code = %d, want 405", rec.Code)
	}
}

// TestHandleConnectConflict: 已在 connecting/connected 时 POST connect → 409，不启动新循环。
// 用合法 room+modes 走完校验到达 state 检查，避免触发真实网络（goroutine 在状态检查之后才启动）。
func TestHandleConnectConflict(t *testing.T) {
	d := newTestDaemon(t)
	d.state = "connecting"
	rec := do(t, d, http.MethodPost, "/api/connect", ConnectOpts{Room: "testroom123", Modes: "lan"})
	if rec.Code != 409 {
		t.Fatalf("conflict: code = %d, want 409", rec.Code)
	}
	if d.loopID != 0 {
		t.Errorf("conflict should not increment loopID, got %d", d.loopID)
	}
}

// TestHandleConnectRejectsForeignRoom: room 不可由 API 改——POST 携带与 effective 不同的
// room → 400（room 由 -room 或本机 ID 决定）。在 runConnection 启动前拒绝，不触发网络。
func TestHandleConnectRejectsForeignRoom(t *testing.T) {
	d := newTestDaemon(t) // effective room = testroom123
	rec := do(t, d, http.MethodPost, "/api/connect", ConnectOpts{Room: "different-room-1"})
	if rec.Code != 400 {
		t.Errorf("foreign room: code = %d, want 400", rec.Code)
	}
	if d.loopID != 0 {
		t.Errorf("foreign room should not start connection loop, loopID = %d", d.loopID)
	}
}

func TestHandleDisconnectWhileDisconnected(t *testing.T) {
	// disconnected 状态下 disconnect：无 session/cancel，仍 200 + 状态不变
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodPost, "/api/disconnect", nil)
	if rec.Code != 200 {
		t.Fatalf("disconnect code = %d, want 200", rec.Code)
	}
	if d.state != "disconnected" {
		t.Errorf("state = %q, want disconnected", d.state)
	}
	if !d.stopping {
		t.Error("stopping should be true after disconnect")
	}

	// GET → 405
	rec = do(t, d, http.MethodGet, "/api/disconnect", nil)
	if rec.Code != 405 {
		t.Errorf("GET disconnect: code = %d, want 405", rec.Code)
	}
}

func TestHandleConfigGetPostRoundTrip(t *testing.T) {
	d := newTestDaemon(t)

	// GET → 返回初始 cfg
	rec := do(t, d, http.MethodGet, "/api/config", nil)
	if rec.Code != 200 {
		t.Fatalf("GET config code = %d, want 200", rec.Code)
	}
	var cfg Config
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg.Room != "testroom123" {
		t.Errorf("initial room = %q, want testroom123", cfg.Room)
	}

	// POST → 保存。room 不可由 API 改（effective room）：POST 携带的 Room 必须被忽略，
	// 保持 effective（testroom123）；其他连接参数正常 round-trip。
	rec = do(t, d, http.MethodPost, "/api/config", ConnectOpts{
		Room: "newroom456", Modes: "lan,udp-v4", STUN: "stun:1.2.3.4:3478",
	})
	if rec.Code != 200 {
		t.Fatalf("POST config code = %d, want 200", rec.Code)
	}
	var got Config
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Room != "testroom123" {
		t.Errorf("room should stay effective testroom123, got %q", got.Room)
	}
	if got.Modes != "lan,udp-v4" || got.STUN != "stun:1.2.3.4:3478" {
		t.Errorf("POST config round-trip mismatch: %+v", got)
	}

	// 内存 cfg：room 不变（effective 不可变），其他字段更新
	if d.cfg.Room != "testroom123" {
		t.Errorf("d.cfg.Room = %q, want testroom123 (effective, immutable)", d.cfg.Room)
	}

	// 持久化：room 保持 effective，modes round-trip
	reloaded := LoadConfig(d.configPath)
	if reloaded.Room != "testroom123" || reloaded.Modes != "lan,udp-v4" {
		t.Errorf("persisted config mismatch: %+v", reloaded)
	}

	// GET → 405
	rec = do(t, d, http.MethodDelete, "/api/config", nil)
	if rec.Code != 405 {
		t.Errorf("DELETE config: code = %d, want 405", rec.Code)
	}
}

// TestHandleConfigPreservesTunnels: POST /api/config 不应覆盖已持久化的 tunnelConfigs。
// 语义对标桌面 SaveConnectConfig：前端传的 ConnectOpts 不含隧道，必须读-改-写保旧。
func TestHandleConfigPreservesTunnels(t *testing.T) {
	d := newTestDaemon(t)
	// 预置一份含隧道的配置文件
	old := Config{
		Room: "testroom123",
		TunnelConfigs: []TunnelConfig{
			{Protocol: "tcp", LocalPort: 8080, TargetHost: "example", TargetPort: 80},
		},
	}
	if err := SaveConfig(d.configPath, old); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// POST 只改 room/modes（不含隧道）
	rec := do(t, d, http.MethodPost, "/api/config", ConnectOpts{Room: "newroom456", Modes: "lan"})
	if rec.Code != 200 {
		t.Fatalf("POST config code = %d, want 200", rec.Code)
	}
	var got Config
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.TunnelConfigs) != 1 || got.TunnelConfigs[0].LocalPort != 8080 {
		t.Errorf("tunnelConfigs lost/overwritten: %+v", got.TunnelConfigs)
	}
}

// TestSSEHandlerEndToEnd: /api/events 真实 HTTP 流：订阅者通过 SSE 流收到 broadcast 事件。
func TestSSEHandlerEndToEnd(t *testing.T) {
	d := newTestDaemon(t)
	mux := http.NewServeMux()
	d.registerAPI(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 关键：http.Get 在收到响应头前阻塞，而 handler 只在写出第一条 event 时才 flush 头。
	// 故必须先于 Get 触发 emit（在 goroutine 里延迟到 subscribe 完成后），否则死锁。
	go func() {
		// subscribe 在 handler 首行同步完成；给足时间让请求到达 + 订阅注册
		time.Sleep(100 * time.Millisecond)
		d.emit(evtModeLog, "ping")
	}()

	resp, err := http.Get(srv.URL + "/api/events")
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer resp.Body.Close()

	// SSE 流是 keep-alive：Read 在数据到达前阻塞；用 goroutine + 超时兜底防挂死。
	type readResult struct {
		n   int
		err error
	}
	resCh := make(chan readResult, 1)
	buf := make([]byte, 512)
	go func() {
		n, err := resp.Body.Read(buf)
		resCh <- readResult{n, err}
	}()
	select {
	case r := <-resCh:
		if r.err != nil {
			t.Fatalf("read SSE: %v", r.err)
		}
		out := string(buf[:r.n])
		if !strings.Contains(out, "event: modeLog") || !strings.Contains(out, "ping") {
			t.Errorf("SSE stream unexpected: %q", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSE read timed out (no event received)")
	}
}

// ---- Phase 3: 隧道 CRUD + 消息 + 测速 + 文件上传 ----

// TestHandleListTunnelsEmpty: disconnected + 无隧道 → 200 + 空数组。
func TestHandleListTunnelsEmpty(t *testing.T) {
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodGet, "/api/tunnels", nil)
	if rec.Code != 200 {
		t.Fatalf("GET tunnels: code = %d, want 200", rec.Code)
	}
	var got []TunnelConfigView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v body=%q", err, rec.Body.String())
	}
	if len(got) != 0 {
		t.Errorf("empty list: len = %d, want 0", len(got))
	}
}

// TestHandleListTunnelsWrongMethod: list 仅注册 GET → 未注册的 PUT/DELETE 应返 405。
// 注：POST /api/tunnels 命中 add handler（400），不是 list；这是 Go 1.22 method-aware mux 的预期。
func TestHandleListTunnelsWrongMethod(t *testing.T) {
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodPut, "/api/tunnels", nil)
	if rec.Code != 405 {
		t.Errorf("PUT list tunnels: code = %d, want 405", rec.Code)
	}
	rec = do(t, d, http.MethodDelete, "/api/tunnels", nil)
	if rec.Code != 405 {
		t.Errorf("DELETE list tunnels: code = %d, want 405", rec.Code)
	}
}

// TestHandleAddTunnelValidation: 缺字段 → 400，不写入内存。
func TestHandleAddTunnelValidation(t *testing.T) {
	d := newTestDaemon(t)
	// 缺 protocol
	rec := do(t, d, http.MethodPost, "/api/tunnels", TunnelConfig{LocalPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80})
	if rec.Code != 400 {
		t.Errorf("missing protocol: code = %d, want 400", rec.Code)
	}
	// 缺 targetHost
	rec = do(t, d, http.MethodPost, "/api/tunnels", TunnelConfig{Protocol: "tcp", LocalPort: 8080, TargetPort: 80})
	if rec.Code != 400 {
		t.Errorf("missing targetHost: code = %d, want 400", rec.Code)
	}
	if len(d.tunnelCfgs) != 0 {
		t.Errorf("invalid add should not write to memory: got %d entries", len(d.tunnelCfgs))
	}
}

// TestHandleAddTunnelRoundTrip: 合法 POST → 200 + 内存含项 + 持久化文件含项 + GET 可见。
func TestHandleAddTunnelRoundTrip(t *testing.T) {
	d := newTestDaemon(t)
	cfg := TunnelConfig{Protocol: "tcp", LocalPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80, AppProto: "http"}
	rec := do(t, d, http.MethodPost, "/api/tunnels", cfg)
	if rec.Code != 200 {
		t.Fatalf("POST add: code = %d body=%q", rec.Code, rec.Body.String())
	}
	if len(d.tunnelCfgs) != 1 || d.tunnelCfgs[0].LocalPort != 8080 {
		t.Errorf("in-memory tunnelCfgs: %+v", d.tunnelCfgs)
	}

	// GET → 含新隧道（disconnected → ID/Active 为零值）
	rec = do(t, d, http.MethodGet, "/api/tunnels", nil)
	if rec.Code != 200 {
		t.Fatalf("GET list: code = %d", rec.Code)
	}
	var got []TunnelConfigView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got) != 1 || got[0].LocalPort != 8080 || got[0].TargetHost != "127.0.0.1" || got[0].Active {
		t.Errorf("list view mismatch: %+v", got)
	}

	// 持久化：文件可重新读出
	reloaded := LoadConfig(d.configPath)
	if len(reloaded.TunnelConfigs) != 1 || reloaded.TunnelConfigs[0].LocalPort != 8080 {
		t.Errorf("persisted TunnelConfigs: %+v", reloaded.TunnelConfigs)
	}
}

// TestHandleRemoveTunnel: 有效 index → 移除 + 持久化；越界 index → 400。
func TestHandleRemoveTunnel(t *testing.T) {
	d := newTestDaemon(t)
	// 预置两条
	d.tunnelCfgs = []TunnelConfig{
		{Protocol: "tcp", LocalPort: 8080, TargetHost: "a", TargetPort: 80},
		{Protocol: "udp", LocalPort: 5353, TargetHost: "b", TargetPort: 53},
	}
	_ = SaveConfig(d.configPath, Config{TunnelConfigs: d.tunnelCfgs})

	// 越界 → 400，list 不变
	rec := do(t, d, http.MethodDelete, "/api/tunnels/5", nil)
	if rec.Code != 400 {
		t.Errorf("oob delete: code = %d, want 400", rec.Code)
	}
	if len(d.tunnelCfgs) != 2 {
		t.Errorf("oob delete mutated list: len = %d", len(d.tunnelCfgs))
	}

	// 非法 index（非数字） → 400
	rec = do(t, d, http.MethodDelete, "/api/tunnels/abc", nil)
	if rec.Code != 400 {
		t.Errorf("non-numeric index: code = %d, want 400", rec.Code)
	}

	// 合法删除 → 200，剩 1 条，文件同步
	rec = do(t, d, http.MethodDelete, "/api/tunnels/0", nil)
	if rec.Code != 200 {
		t.Fatalf("DELETE /0: code = %d", rec.Code)
	}
	if len(d.tunnelCfgs) != 1 || d.tunnelCfgs[0].LocalPort != 5353 {
		t.Errorf("after delete: %+v", d.tunnelCfgs)
	}
	reloaded := LoadConfig(d.configPath)
	if len(reloaded.TunnelConfigs) != 1 || reloaded.TunnelConfigs[0].LocalPort != 5353 {
		t.Errorf("persisted after delete: %+v", reloaded.TunnelConfigs)
	}
}

// TestHandleUpdateTunnel: 合法 PUT → 替换条目 + 持久化；越界 → 400。
func TestHandleUpdateTunnel(t *testing.T) {
	d := newTestDaemon(t)
	d.tunnelCfgs = []TunnelConfig{
		{Protocol: "tcp", LocalPort: 8080, TargetHost: "old", TargetPort: 80},
	}
	_ = SaveConfig(d.configPath, Config{TunnelConfigs: d.tunnelCfgs})

	// 越界
	rec := do(t, d, http.MethodPut, "/api/tunnels/9", TunnelConfig{Protocol: "tcp", LocalPort: 9090, TargetHost: "new", TargetPort: 443})
	if rec.Code != 400 {
		t.Errorf("oob update: code = %d, want 400", rec.Code)
	}

	// 合法
	rec = do(t, d, http.MethodPut, "/api/tunnels/0", TunnelConfig{Protocol: "udp", LocalPort: 5353, TargetHost: "new", TargetPort: 53})
	if rec.Code != 200 {
		t.Fatalf("PUT update: code = %d body=%q", rec.Code, rec.Body.String())
	}
	if d.tunnelCfgs[0].LocalPort != 5353 || d.tunnelCfgs[0].TargetHost != "new" || d.tunnelCfgs[0].Protocol != "udp" {
		t.Errorf("after update: %+v", d.tunnelCfgs[0])
	}
	reloaded := LoadConfig(d.configPath)
	if reloaded.TunnelConfigs[0].LocalPort != 5353 {
		t.Errorf("persisted after update: %+v", reloaded.TunnelConfigs[0])
	}
}

// TestHandleSendMessageNotConnected: 未连接 → 400。
func TestHandleSendMessageNotConnected(t *testing.T) {
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodPost, "/api/message", map[string]string{"text": "hi"})
	if rec.Code != 400 {
		t.Errorf("send while disconnected: code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "not connected") {
		t.Errorf("body should mention not connected, got %q", rec.Body.String())
	}
	// GET → 405
	rec = do(t, d, http.MethodGet, "/api/message", nil)
	if rec.Code != 405 {
		t.Errorf("GET message: code = %d, want 405", rec.Code)
	}
}

// TestHandleSpeedtestNotConnected: 未连接 → 400。
func TestHandleSpeedtestNotConnected(t *testing.T) {
	d := newTestDaemon(t)
	rec := do(t, d, http.MethodPost, "/api/speedtest", map[string]int{"mb": 10})
	if rec.Code != 400 {
		t.Errorf("speedtest while disconnected: code = %d, want 400", rec.Code)
	}
	rec = do(t, d, http.MethodGet, "/api/speedtest", nil)
	if rec.Code != 405 {
		t.Errorf("GET speedtest: code = %d, want 405", rec.Code)
	}
}

// TestHandleSendFileNotConnected: 未连接 → 400（即使 multipart 也走会话检查）。
func TestHandleSendFileNotConnected(t *testing.T) {
	d := newTestDaemon(t)
	body, ct := buildMultipart(t, "hello.txt", "hello world")
	req := httptest.NewRequest(http.MethodPost, "/api/sendfile", body)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	mux := http.NewServeMux()
	d.registerAPI(mux)
	mux.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("sendfile while disconnected: code = %d, want 400", rec.Code)
	}
	// GET → 405
	rec = do(t, d, http.MethodGet, "/api/sendfile", nil)
	if rec.Code != 405 {
		t.Errorf("GET sendfile: code = %d, want 405", rec.Code)
	}
}

// buildMultipart 构造 (multipart body, content-type) — 测试 /api/sendfile 上传用。
func buildMultipart(t *testing.T, filename, content string) (*bytes.Buffer, string) {
	t.Helper()
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := io.WriteString(fw, content); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return buf, w.FormDataContentType()
}

// 辅助 sanity check：buildMultipart 在不写文件的前提下能跑通
func TestBuildMultipartHelper(t *testing.T) {
	buf, ct := buildMultipart(t, "x.txt", "abc")
	if ct == "" {
		t.Fatal("content-type empty")
	}
	if !strings.Contains(buf.String(), "abc") {
		t.Fatalf("multipart body missing content: %q", buf.String())
	}
}

// 间接覆盖 persistTunnels 路径：delete 触发持久化后，文件 inode 存在且可读。
// 之前通过 RoundTrip + Update + Delete 测试已经覆盖持久化内容；此处仅兜底文件存在。
func TestPersistTunnelsFileExists(t *testing.T) {
	d := newTestDaemon(t)
	d.tunnelCfgs = []TunnelConfig{{Protocol: "tcp", LocalPort: 1111, TargetHost: "x", TargetPort: 1}}
	d.persistTunnels()
	if _, err := os.Stat(d.configPath); err != nil {
		t.Fatalf("config file not created: %v", err)
	}
}

// TestNewDaemonLoadsTunnelsFromConfig: 启动时持久化的 tunnelConfigs 必须拷到运行时
// tunnelCfgs，否则重启后 GET /api/tunnels 返回 []（持久化丢失）。
func TestNewDaemonLoadsTunnelsFromConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cli.json")
	want := []TunnelConfig{
		{Protocol: "tcp", LocalPort: 2222, TargetHost: "127.0.0.1", TargetPort: 22},
		{Protocol: "udp", LocalPort: 5353, TargetHost: "1.1.1.1", TargetPort: 53},
	}
	if err := SaveConfig(cfgPath, Config{Room: "r", TunnelConfigs: want}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	d, err := NewDaemon(":0", cfgPath, "", "", "")
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	if len(d.tunnelCfgs) != len(want) {
		t.Fatalf("loaded len = %d, want %d", len(d.tunnelCfgs), len(want))
	}
	for i, w := range want {
		if d.tunnelCfgs[i] != w {
			t.Errorf("[%d] got %+v, want %+v", i, d.tunnelCfgs[i], w)
		}
	}
	// 通过真实 HTTP 端点再确认（覆盖 mux→handler→cfg.tunnelCfgs 整条链路）。
	rec := do(t, d, http.MethodGet, "/api/tunnels", nil)
	if rec.Code != 200 {
		t.Fatalf("GET: %d", rec.Code)
	}
	var got []TunnelConfigView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got) != len(want) {
		t.Errorf("via HTTP len = %d, want %d", len(got), len(want))
	}
}

// ---- Phase 5: 文件名前缀修复 ----

// captureSession 最小 session.Session 实现：SendFile 抓 path 让测试断言。
// 其他方法 panic 占位——本测试只走 SendFile 路径。
type captureSession struct {
	lastSendFilePath string
	done             chan struct{}
}

func (c *captureSession) Transport() string { return "test" }
func (c *captureSession) SendText(string) error {
	return nil
}
func (c *captureSession) OnMessage(func(string)) {}
func (c *captureSession) SendFile(path string) (session.FileTransferResult, error) {
	c.lastSendFilePath = path
	return session.FileTransferResult{Path: path, FileName: filepath.Base(path)}, nil
}
func (c *captureSession) OnFileReceived(func(session.FileTransferResult)) {}
func (c *captureSession) RunSpeedtest(int) (session.SpeedtestResult, error) {
	return session.SpeedtestResult{}, nil
}
func (c *captureSession) OnSpeedtestReceived(func(session.SpeedtestResult)) {}
func (c *captureSession) CreateTunnel(tunnel.Params) (session.TunnelInfo, error) {
	return session.TunnelInfo{}, nil
}
func (c *captureSession) CloseTunnel(uint32) error { return nil }
func (c *captureSession) ListTunnels() []session.TunnelInfo {
	return nil
}
func (c *captureSession) Run(context.Context) error {
	<-c.done
	return nil
}
func (c *captureSession) Close() error  { return nil }
func (c *captureSession) Done() <-chan struct{} { return c.done }

// TestHandleSendFileFilename: 浏览器上传 hdr.Filename="report.pdf" 时，session.SendFile
// 收到的 tmpPath 应当以 report.pdf 结尾（不是 p2punch-up-<random>-report.pdf）。
//
// 前缀修复点：os.CreateTemp 前缀从 "p2punch-up-*-" 改为 "*-"。文件名直达对端，
// 不被前缀污染；os.CreateTemp 自带随机串保证唯一性。
func TestHandleSendFileFilename(t *testing.T) {
	d := newTestDaemon(t)
	cs := &captureSession{done: make(chan struct{})}
	d.sess = cs

	body, ct := buildMultipart(t, "report.pdf", "PDF payload")
	req := httptest.NewRequest(http.MethodPost, "/api/sendfile", body)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	mux := http.NewServeMux()
	d.registerAPI(mux)
	mux.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("sendfile: code = %d body=%q", rec.Code, rec.Body.String())
	}
	if cs.lastSendFilePath == "" {
		t.Fatal("SendFile not called")
	}
	if !strings.HasSuffix(cs.lastSendFilePath, "report.pdf") {
		t.Errorf("tmp path should end with report.pdf, got %q", cs.lastSendFilePath)
	}
	if strings.Contains(cs.lastSendFilePath, "p2punch-up-") {
		t.Errorf("tmp path must not contain legacy prefix p2punch-up-, got %q", cs.lastSendFilePath)
	}
}

// TestAutoConnectInvalidModes: 配置 modes 非法时，AutoConnect 应回退默认链而非吞错哑掉
// （modeList=nil 会让 runConnection 空链无限退避）。预设 stopping=true 让 goroutine 立即
// 退出；断言仍 state=connecting + loopID=1，证明走了回退 + 启动路径（非早退、非 panic）。
func TestAutoConnectInvalidModes(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.Room = "testroom12345"
	d.cfg.Modes = "bogus-mode"
	d.stopping = true
	d.AutoConnect()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loopID != 1 {
		t.Errorf("loopID = %d, want 1 (invalid modes should fall back, not abort)", d.loopID)
	}
	if d.state != "connecting" {
		t.Errorf("state = %q, want connecting (fallback should still start connection)", d.state)
	}
}

// ---- Phase 5 回归：AutoConnect / Shutdown ----

// TestAutoConnectNoRoom: room 空 → AutoConnect 直接 return，不启 runConnection goroutine
// （loopID 保持 0）。覆盖"首次启动未配 room，等 POST /api/connect"分支。
func TestAutoConnectNoRoom(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.Room = "" // newTestDaemon 默认填了 testroom123，这里清空
	d.AutoConnect()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loopID != 0 {
		t.Errorf("loopID = %d, want 0 (no goroutine started when room empty)", d.loopID)
	}
}

// TestAutoConnectWithRoom: room 非空 → AutoConnect 增 loopID 并启 runConnection goroutine。
// 预设 stopping=true 让 goroutine 首个 isStopping 检查即退出，避免真打洞。
func TestAutoConnectWithRoom(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.Room = "testroom12345"
	d.stopping = true // 让启的 goroutine 立即退出，不触发真实网络打洞
	d.AutoConnect()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loopID != 1 {
		t.Errorf("loopID = %d, want 1 (AutoConnect should increment + start goroutine)", d.loopID)
	}
	if d.state != "connecting" {
		t.Errorf("state = %q, want connecting (AutoConnect must set state before starting goroutine)", d.state)
	}
}

// TestShutdownNilSession: cancel/sess 都 nil → Shutdown 不 panic，仅置 stopping=true。
// 覆盖"daemon 未连接时收到 SIGTERM"路径。
func TestShutdownNilSession(t *testing.T) {
	d := newTestDaemon(t) // sess/cancelFn 均零值 nil
	d.Shutdown()
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.stopping {
		t.Error("stopping should be true after Shutdown")
	}
	if d.sess != nil {
		t.Error("sess should remain nil")
	}
}

// TestShutdownWithSession: 已连接 → Shutdown 摘出 sess/cancelFn、置 stopping=true、
// 调 sess.Close 并等 <-sess.Done() 返回。captureSession.done 预先 close 防 <-Done() 阻塞。
func TestShutdownWithSession(t *testing.T) {
	d := newTestDaemon(t)
	cs := &captureSession{done: make(chan struct{})}
	_, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	d.sess = cs
	d.cancelFn = cancel
	d.state = "connected"
	d.mu.Unlock()

	close(cs.done) // 让 Shutdown 的 <-sess.Done() 立即返回，不阻塞测试
	d.Shutdown()

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sess != nil {
		t.Error("sess should be cleared after Shutdown")
	}
	if d.cancelFn != nil {
		t.Error("cancelFn should be cleared after Shutdown")
	}
	if !d.stopping {
		t.Error("stopping should be true after Shutdown")
	}
}

// TestHandleSetReceiveDir_PreservesEffectiveRoom: 设接收目录的读改写不得用磁盘旧 room
// 覆盖运行时 effective room（审查 CRITICAL：handleSetReceiveDir 漏 cfg.Room=effective）。
// 磁盘残留旧版本自定义 room 时，设 receivedir 后 d.cfg.Room 必须仍是 effective。
func TestHandleSetReceiveDir_PreservesEffectiveRoom(t *testing.T) {
	d := newTestDaemon(t) // d.cfg.Room = "testroom123"（effective）
	if err := SaveConfig(d.configPath, Config{Room: "old-custom-room"}); err != nil {
		t.Fatalf("seed disk old room: %v", err)
	}
	rec := do(t, d, http.MethodPost, "/api/receivedir", map[string]string{"dir": t.TempDir()})
	if rec.Code != 200 {
		t.Fatalf("receivedir code = %d body=%q", rec.Code, rec.Body.String())
	}
	if d.cfg.Room != "testroom123" {
		t.Errorf("effective room corrupted by receivedir: d.cfg.Room=%q want testroom123 (disk old room leaked)", d.cfg.Room)
	}
}

// TestEffectiveRoom_ConcurrentWithConfig: effectiveRoom 读与 handleConfig 写 d.cfg 必须同步
// （审查 race：d.cfg=cfg 不持 d.mu）。修复前 -race 报 d.cfg data race。
func TestEffectiveRoom_ConcurrentWithConfig(t *testing.T) {
	d := newTestDaemon(t)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = d.effectiveRoom()
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			do(t, d, http.MethodPost, "/api/config", ConnectOpts{Modes: "lan"})
		}
	}()
	time.Sleep(30 * time.Millisecond)
	close(stop)
	wg.Wait()
}
