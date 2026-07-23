package main

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"p2punch/internal/engine"
	"p2punch/internal/session"
)

// TestE2E_V4Relay 是 v4-relay mode 的端到端回归门：本地起 relaysrv → 两端各跑
// engine.ModeV4Relay（同 room）→ 断言 session 建立 + SendText 双向收发成功。
//
// 测试意图（规则 6）：v4-relay 的完整链路（MQTT 换 ECDHE 密钥 → 派生 token → TCP 配对
// → TLS PSK pinning + yamux → session 文本协议）必须能端到端打通。任一环节断裂（密钥
// 不一致、token 不配对、TLS 握手失败、mainStream 未配对）本测试都会失败。这比各包单测
// 更能抓住"组装错误"——单测各自绿但串联错的回归。
//
// 依赖真实 MQTT broker（NewMQTTSignalSession 是 struct 非 interface，无法 mock）。
// testing.Short() 跳过：本机/CI 若 MQTT 出站被 DPI 阻挡（TCP 1883 通但 CONNECT 被拦）
// 无法跑通，属环境限制非代码 bug；有 MQTT 出站的环境跑 `go test -run E2E ./cmd/relaysrv/`
// （不带 -short）即可验证。
func TestE2E_V4Relay(t *testing.T) {
	if testing.Short() {
		t.Skip("needs real MQTT broker")
	}

	// 1. 本地 relaysrv：与 main() 串联方式一致（NewRelayManager + listener +
	//    accept→go handle，Add 在 go 之前满足 WaitGroup 契约）。复用生产 handle。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	relay := NewRelayManager(10, 10)
	var handleWG sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // listener closed
			}
			handleWG.Add(1) // 与 main() 一致：Add 必须在 go handle 之前
			go handle(conn, relay, &handleWG)
		}
	}()
	relayAddr := ln.Addr().String()
	t.Logf("local relaysrv up on %s", relayAddr)

	// 2. 唯一 room：避免与并发 CI run 在公共 MQTT broker topic 上碰撞。
	room := "e2e-relay-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	timeout := 90 * time.Second

	type result struct {
		out  *session.Outcome
		sess session.Session
		err  error
	}
	resCh := make(chan result, 2)

	// endpoint 跑一次 ModeV4Relay 并包成 Session（并发 open/accept mainStream）。
	endpoint := func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		deps := engine.Deps{
			Room:        room,
			RelayServer: relayAddr,
			Verbose:     false,
		}
		out, _, err := engine.ModeV4Relay(ctx, deps)
		if err != nil {
			resCh <- result{err: err}
			return
		}
		sess, err := session.NewSession(ctx, out)
		resCh <- result{out: out, sess: sess, err: err}
	}

	go endpoint()
	go endpoint()

	// 3. 等两端 session 建立。
	var sessions []session.Session
	for len(sessions) < 2 {
		select {
		case r := <-resCh:
			if r.err != nil {
				t.Fatalf("endpoint ModeV4Relay/NewSession failed: %v", r.err)
			}
			sessions = append(sessions, r.sess)
		case <-time.After(timeout + 30*time.Second):
			t.Fatal("timed out waiting for both endpoints to establish session")
		}
	}
	t.Logf("both sessions established over relay (active=%d)", relay.Snapshot().Active)

	// 4. Run 两端 session（启动 reader/heartbeat）。
	runCtx, runCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer runCancel()
	for _, s := range sessions {
		go func(s session.Session) { _ = s.Run(runCtx) }(s)
	}
	defer func() {
		sessions[0].Close()
		sessions[1].Close()
	}()

	time.Sleep(200 * time.Millisecond) // 等 reader goroutine 就绪

	// 5. 双向 SendText：A→B 和 B→A 各发一条，断言对端 OnMessage 收到。
	//    OnMessage 回调是同步从 reader goroutine 触发的，用带缓冲 chan 收。
	gotAB := make(chan string, 1)
	gotBA := make(chan string, 1)
	sessions[1].OnMessage(func(text string) { gotAB <- text })
	sessions[0].OnMessage(func(text string) { gotBA <- text })

	if err := sessions[0].SendText("hello-from-A"); err != nil {
		t.Fatalf("A SendText: %v", err)
	}
	if err := sessions[1].SendText("hi-from-B"); err != nil {
		t.Fatalf("B SendText: %v", err)
	}

	checkMsg := func(ch <-chan string, want string, dir string) {
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("%s: got %q want %q", dir, got, want)
			}
			t.Logf("%s: %q received", dir, got)
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: timeout waiting for %q", dir, want)
		}
	}
	checkMsg(gotAB, "hello-from-A", "A→B")
	checkMsg(gotBA, "hi-from-B", "B→A")

	// 6. 收尾：关 listener，等 accept 循环 + 在飞 handle 退出，避免 goroutine 泄漏。
	ln.Close()
	<-acceptDone
	handleWG.Wait()
	t.Log("e2e v4-relay: bidirectional SendText over relay succeeded — PASS")
}
