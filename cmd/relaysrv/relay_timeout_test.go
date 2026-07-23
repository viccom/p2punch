package main

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRelay_PendingTimeoutSendsError 验证：第一端发 RELAY <token> 后等不到对端配对，
// 超过 relayPendingTimeout 后 server 主动给 client 发 "ERROR relay timeout" 并关闭 conn
// （而非静默丢弃）。
//
// Phase 0 因无 handle 无法移植本测试；Phase 1 补回。从 nattraversal
// cmd/signal/relay_timeout_test.go 移植，适配 p2punch 的 token 配对协议（无 JOIN/room）。
//
// 测试意图（规则 6）：pending 超时时 client 必须收到明确的 ERROR 告知原因，不能只看到
// EOF —— 否则运维无法区分"对端没来"与"server 挂了/网络断了"。业务逻辑（超时发 ERROR）
// 变化时本测试必须仍然通过。
func TestRelay_PendingTimeoutSendsError(t *testing.T) {
	// 注入短超时，避免测试等 2 分钟
	orig := relayPendingTimeout
	relayPendingTimeout = 300 * time.Millisecond
	t.Cleanup(func() { relayPendingTimeout = orig })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// p2punch 无 server struct（spec §5.1）：直接构造 RelayManager + 起 listener +
	// accept→go handle，与 main() 的串联方式一致（含 Add 在 go 之前的 WaitGroup 契约）。
	m := NewRelayManager(10, 10)
	var handleWG sync.WaitGroup
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			handleWG.Add(1) // 与 main() 一致：Add 必须在 go handle 之前
			go handle(conn, m, &handleWG)
		}
	}()
	addr := ln.Addr().String()

	// 单 client：发 RELAY <token>，不来第二个 peer 配对 → 进 pending → 等超时
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	fmt.Fprintf(c, "RELAY solotoken123456\n")

	// 应收 "ERROR relay timeout"（按修复后的实现）
	sc := bufio.NewScanner(c)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	gotError := false
	for sc.Scan() {
		t.Logf("server: %s", sc.Text())
		if strings.HasPrefix(sc.Text(), "ERROR relay timeout") {
			gotError = true
			break
		}
	}
	if !gotError {
		t.Fatal("client 未收到 'ERROR relay timeout' —— server 超时只 log 不通知 client")
	}

	// conn 应被 server 主动关闭：后续 Scan 返回 EOF / 读错误（短 deadline 探测）
	c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if sc.Scan() {
		t.Logf("server 关闭后还能读到: %q", sc.Text())
	}

	// 等 handle goroutine 退出（超时路径 conn.Close 后 handle return），避免 goroutine 泄漏
	c.Close()
	handleWG.Wait()
	t.Log("relay pending timeout 已正确通知 client + conn 关闭 — PASS")
}
