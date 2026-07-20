package main

import (
	"encoding/json"
	"testing"
)

// TestListTunnelConfigs_SurfacesAppProto 验证配置层把 AppProto/User
// 透出到 TunnelConfigView——前端据此决定是否渲染"打开"按钮。
// nil session 时所有隧道 inactive，但不影响字段透出。
func TestListTunnelConfigs_SurfacesAppProto(t *testing.T) {
	a := &App{tunnelConfigs: []TunnelConfig{
		{Protocol: "tcp", LocalPort: 8080, TargetHost: "10.0.0.2", TargetPort: 80, AppProto: "http"},
		{Protocol: "tcp", LocalPort: 2222, TargetHost: "10.0.0.2", TargetPort: 22, AppProto: "ssh", User: "alice"},
		{Protocol: "udp", LocalPort: 5353, TargetHost: "10.0.0.2", TargetPort: 53},
	}}
	views := a.ListTunnelConfigs()
	if len(views) != 3 {
		t.Fatalf("got %d views, want 3", len(views))
	}
	if views[0].AppProto != "http" {
		t.Errorf("views[0].AppProto=%q, want http", views[0].AppProto)
	}
	if views[1].AppProto != "ssh" || views[1].User != "alice" {
		t.Errorf("views[1]=%+v, want AppProto=ssh User=alice", views[1])
	}
	if views[2].AppProto != "" {
		t.Errorf("views[2].AppProto=%q, want empty", views[2].AppProto)
	}
}

// TestTunnelConfig_LegacySSHUser 验证旧字段名 sshUser（泛化为 User 前）的配置
// 反序列化时迁移到 User，不丢用户名。
func TestTunnelConfig_LegacySSHUser(t *testing.T) {
	legacy := []byte(`{"protocol":"tcp","localPort":2222,"targetHost":"10.0.0.2","targetPort":22,"appProto":"ssh","sshUser":"bob"}`)
	var cfg TunnelConfig
	if err := json.Unmarshal(legacy, &cfg); err != nil {
		t.Fatalf("unmarshal err=%v", err)
	}
	if cfg.User != "bob" {
		t.Errorf("cfg.User=%q, want bob（legacy sshUser 应迁移到 User）", cfg.User)
	}
}

// TestUpdateTunnelConfig_InvalidIndex 验证越界索引返回错误（不改配置、不重建隧道）。
func TestUpdateTunnelConfig_InvalidIndex(t *testing.T) {
	a := &App{tunnelConfigs: []TunnelConfig{
		{Protocol: "tcp", LocalPort: 8080, AppProto: "http"},
	}}
	if err := a.UpdateTunnelConfig(5, TunnelConfig{}); err == nil {
		t.Fatal("UpdateTunnelConfig(5,...) err=nil, want error for out-of-range index")
	}
}

// TestUpdateTunnelConfig_UpdatesStoredConfig 验证按索引修改后，配置层的字段确实更新
// （前端 refresh 后看到新值）。重定向 APPDATA 到临时目录，避免 persistTunnels 污染真实 desktop.json。
func TestUpdateTunnelConfig_UpdatesStoredConfig(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := &App{tunnelConfigs: []TunnelConfig{
		{Protocol: "tcp", LocalPort: 8080, TargetHost: "10.0.0.2", TargetPort: 80, AppProto: "http"},
	}}
	newCfg := TunnelConfig{Protocol: "tcp", LocalPort: 9090, TargetHost: "10.0.0.3", TargetPort: 443, AppProto: "https"}
	if err := a.UpdateTunnelConfig(0, newCfg); err != nil {
		t.Fatalf("UpdateTunnelConfig err=%v", err)
	}
	views := a.ListTunnelConfigs()
	if len(views) != 1 {
		t.Fatalf("got %d views, want 1", len(views))
	}
	if views[0].LocalPort != 9090 || views[0].TargetHost != "10.0.0.3" ||
		views[0].TargetPort != 443 || views[0].AppProto != "https" {
		t.Errorf("views[0]=%+v, want updated config", views[0])
	}
}
