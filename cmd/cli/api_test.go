package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

	// POST → 保存 + 返回更新后配置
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
	if got.Room != "newroom456" || got.Modes != "lan,udp-v4" || got.STUN != "stun:1.2.3.4:3478" {
		t.Errorf("POST config round-trip mismatch: %+v", got)
	}

	// 内存 cfg 已更新
	if d.cfg.Room != "newroom456" {
		t.Errorf("d.cfg.Room = %q, want newroom456", d.cfg.Room)
	}

	// 持久化：重新 LoadConfig 读回应一致
	reloaded := LoadConfig(d.configPath)
	if reloaded.Room != "newroom456" || reloaded.Modes != "lan,udp-v4" {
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
