package main

import (
	"net"
	"testing"
	"time"

	"github.com/pion/stun/v3"
)

// TestSTUN_Responder 是 C2 的回归门。
// 修复前 startSTUN 用 req.Parse() 不解码（pion/stun v3.1.5 的 Parse 仅应用 getter，
// 不读 Raw），req.Type 永远零值 → "req.Type != BindingRequest" 恒真 → 所有 STUN 请求
// 被 continue 丢弃，响应器完全失效。修复后用 req.Decode()，应正确响应
// BindingSuccess 且回显请求的 TransactionID + 填 XORMappedAddress。
func TestSTUN_Responder(t *testing.T) {
	addr, err := startSTUN("127.0.0.1:0")
	if err != nil {
		t.Fatalf("startSTUN: %v", err)
	}
	t.Logf("STUN responder on %s", addr)

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatalf("client listen: %v", err)
	}
	defer conn.Close()

	req := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.WriteToUDP(req.Raw, addr); err != nil {
		t.Fatalf("write request: %v", err)
	}

	buf := make([]byte, 1500)
	n, _, err := conn.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("read response: %v — STUN 响应器未应答（C2 回归：Decode/Parse？）", err)
	}

	resp := &stun.Message{Raw: buf[:n]}
	if err := resp.Decode(); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Type != stun.BindingSuccess {
		t.Fatalf("response type: %v, want BindingSuccess", resp.Type)
	}
	if resp.TransactionID != req.TransactionID {
		t.Fatal("TransactionID mismatch（响应应回显请求的 TID）")
	}
	var xma stun.XORMappedAddress
	if err := xma.GetFrom(resp); err != nil {
		t.Fatalf("no XORMappedAddress attribute: %v", err)
	}
	t.Logf("STUN response OK: BindingSuccess, XORMappedAddress=%s:%d — PASS", xma.IP, xma.Port)
}
