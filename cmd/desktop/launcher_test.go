package main

import (
	"reflect"
	"testing"
)

// TestBuildLaunchSpec 验证应用协议→启动参数的映射（纯函数，无系统调用）。
func TestBuildLaunchSpec(t *testing.T) {
	cases := []struct {
		name     string
		appProto string
		port     int
		user     string
		wantKind launchKind
		wantURL  string
		wantName string
		wantArgs []string
		wantHost string
		wantUser string
		wantErr  bool
	}{
		{"http", "http", 8080, "", launchBrowser, "http://127.0.0.1:8080", "", nil, "", "", false},
		{"https", "https", 8443, "", launchBrowser, "https://127.0.0.1:8443", "", nil, "", "", false},
		{"ssh with user", "ssh", 2222, "alice", launchSSH, "", "ssh", []string{"-o", "HostKeyAlgorithms=+ssh-rsa", "-o", "PubkeyAcceptedAlgorithms=+ssh-rsa", "-p", "2222", "alice@127.0.0.1"}, "", "", false},
		{"ssh no user", "ssh", 2222, "", launchSSH, "", "ssh", []string{"-o", "HostKeyAlgorithms=+ssh-rsa", "-o", "PubkeyAcceptedAlgorithms=+ssh-rsa", "-p", "2222", "127.0.0.1"}, "", "", false},
		{"rdp no user", "rdp", 3389, "", launchRDP, "", "", nil, "127.0.0.1:3389", "", false},
		{"rdp with user", "rdp", 3389, "admin", launchRDP, "", "", nil, "127.0.0.1:3389", "admin", false},
		{"none empty", "", 0, "", "", "", "", nil, "", "", true},
		{"unknown", "ftp", 21, "", "", "", "", nil, "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildLaunchSpec(tc.appProto, tc.port, tc.user)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("buildLaunchSpec(%q,%d,%q) err=nil, want error", tc.appProto, tc.port, tc.user)
				}
				return
			}
			if err != nil {
				t.Fatalf("buildLaunchSpec(%q,%d,%q) err=%v, want nil", tc.appProto, tc.port, tc.user, err)
			}
			if got.kind != tc.wantKind {
				t.Errorf("kind=%q, want %q", got.kind, tc.wantKind)
			}
			if got.url != tc.wantURL {
				t.Errorf("url=%q, want %q", got.url, tc.wantURL)
			}
			if got.name != tc.wantName {
				t.Errorf("name=%q, want %q", got.name, tc.wantName)
			}
			if !reflect.DeepEqual(got.args, tc.wantArgs) {
				t.Errorf("args=%v, want %v", got.args, tc.wantArgs)
			}
			if got.host != tc.wantHost {
				t.Errorf("host=%q, want %q", got.host, tc.wantHost)
			}
			if got.user != tc.wantUser {
				t.Errorf("user=%q, want %q", got.user, tc.wantUser)
			}
		})
	}
}

// TestRDPFileContent 验证生成的 .rdp 文件内容格式（full address + username，CRLF 换行）。
// mstsc 靠这个文件预填用户名；格式错会导致用户名没带上。
func TestRDPFileContent(t *testing.T) {
	got := rdpFileContent("127.0.0.1:3389", "admin")
	want := "full address:s:127.0.0.1:3389\r\nusername:s:admin\r\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestOpenTunnel_InvalidIndex 验证越界索引返回错误（不启动任何程序）。
func TestOpenTunnel_InvalidIndex(t *testing.T) {
	a := &App{tunnelConfigs: []TunnelConfig{{Protocol: "tcp", LocalPort: 8080, AppProto: "http"}}}
	if err := a.OpenTunnel(5); err == nil {
		t.Fatal("OpenTunnel(5) err=nil, want error for out-of-range index")
	}
}

// TestOpenTunnel_NotActive 验证隧道未建立（nil session → inactive）时拒绝打开，
// 避免对未监听的 127.0.0.1:port 发起连接。
func TestOpenTunnel_NotActive(t *testing.T) {
	a := &App{tunnelConfigs: []TunnelConfig{{Protocol: "tcp", LocalPort: 8080, AppProto: "http"}}}
	if err := a.OpenTunnel(0); err == nil {
		t.Fatal("OpenTunnel(0) err=nil, want 隧道未建立 error when inactive")
	}
}
