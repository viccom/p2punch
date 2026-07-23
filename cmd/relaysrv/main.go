package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// relaysrv：p2punch relay 兜底服务器（v4-relay mode 的服务端）。
//
// 职责：接受两端 TCP，按 token 配对，io.Copy 双向透传（不解密）；可选内嵌 STUN +
// admin HTTP。串联 Phase 0 的 RelayManager / raiseFDLimit / startSTUN 为可运行二进制。
//
// 与 nattraversal signal server 的精简（spec §5.1）——p2puch relay 无房间地址协议：
//   - 无 JOIN/MYADDR/PEER —— 仅 RELAY <token> 配对（token = HKDF(ECDHE sharedKey)）
//   - 无加密握手 —— relay 纯 io.Copy 透传，加密由两端 TLS PSK 端到端完成
//   - 无心跳 sweeper —— relay 客户端用裸 TCP 连接，不发 PING
//   - admin HTTP 仅 /health + /stats（token 配对无 room/peer 概念）

// shutdownGrace 是 SIGTERM/SIGINT 后等在飞 handle goroutine 退出的最长时间。
const shutdownGrace = 10 * time.Second

func main() {
	relayAddr := flag.String("relay", ":9999", "relay TCP listen address")
	stunAddr := flag.String("stun", "", "built-in STUN UDP responder address (empty=disabled)")
	adminAddr := flag.String("admin", "", "admin HTTP API address (empty=disabled, e.g. 127.0.0.1:9998)")
	flag.Parse()

	// 1. 提升 fd 上限 → 动态下调 maxSessions/maxPending 防 EMFILE（移植 nattraversal）。
	// 每 relay session = 2 conn，加 listener + STUN + 余量，保守按 fdLimit/3 估 session 上限。
	cur, fdErr := raiseFDLimit(FDTarget)
	if fdErr != nil {
		log.Printf("[warn] raise fd limit: %v (cur=%d)", fdErr, cur)
	} else {
		log.Printf("[ok] fd limit = %d", cur)
	}
	dynamicMax := int(cur / 3)
	maxSessions := DefaultMaxRelaySessions
	if dynamicMax > 0 && dynamicMax < maxSessions {
		maxSessions = dynamicMax
	}
	maxPending := DefaultMaxPending
	if dynamicMax > 0 && dynamicMax < maxPending {
		maxPending = dynamicMax
	}

	// 2. RelayManager（配对 + io.Copy 桥接 + 监控计数）
	relay := NewRelayManager(maxSessions, maxPending)
	log.Printf("[ok] relay module: max sessions=%d, max pending=%d, buffer=%dKB, keepalive=%v",
		maxSessions, maxPending, RelayBufferSize/1024, RelayKeepAlivePeriod)

	// 3. 可选内嵌 STUN 响应器
	if *stunAddr != "" {
		if _, err := startSTUN(*stunAddr); err != nil {
			log.Printf("[warn] STUN responder: %v (port busy, skipping)", err)
		}
	}

	// 4. 可选 admin HTTP API（/health + /stats）
	var adminServer *http.Server
	if *adminAddr != "" {
		adminServer = startAdmin(*adminAddr, relay)
	}

	// 5. relay TCP listener
	ln, err := net.Listen("tcp", *relayAddr)
	if err != nil {
		log.Fatalf("relay listen %q: %v", *relayAddr, err)
	}
	log.Printf("=== relaysrv listening on %s (TCP) ===", *relayAddr)
	log.Printf("Protocol: RELAY <token>  ->  RELAY_READY | ERROR <msg>")

	// 6. graceful shutdown：SIGTERM/SIGINT → 关 listener（触发 Accept 返回 ErrClosed）
	//    + 关 admin；accept 循环退出后 main 等在飞 handle goroutine（最多 grace）。
	var handleWG sync.WaitGroup
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-sigCh
		log.Printf("[server] received %v, shutting down (grace=%v)...", sig, shutdownGrace)
		if err := ln.Close(); err != nil {
			log.Printf("[server] close listener: %v", err)
		}
	}()

	// 7. accept 循环：每 conn 开 KeepAlive（30s 探测回收僵尸 conn）→ go handle
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				log.Printf("[server] listener closed, accept loop exiting")
				break
			}
			log.Printf("[server] accept: %v", err)
			continue
		}
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			tcpConn.SetKeepAlive(true)
			tcpConn.SetKeepAlivePeriod(RelayKeepAlivePeriod)
		}
		log.Printf("new connection from %s", conn.RemoteAddr())
		handleWG.Add(1) // 必须在 go 之前 Add，否则 WaitGroup 契约违规（见 handle 注释）
		go handle(conn, relay, &handleWG)
	}

	// 8. 关 admin HTTP（优雅）
	if adminServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := adminServer.Shutdown(ctx); err != nil {
			log.Printf("[admin] HTTP shutdown: %v", err)
		}
		cancel()
	}

	// 9. 等在飞 handle goroutine 退出（最多 grace，超时强制返回）
	done := make(chan struct{})
	go func() { handleWG.Wait(); close(done) }()
	select {
	case <-done:
		log.Printf("[server] graceful shutdown: all handlers returned")
	case <-time.After(shutdownGrace):
		log.Printf("[server] shutdown grace exceeded, forcing exit")
	}
}

// handle 处理一条 relay 客户端连接（spec §5.1 handle 6 步 + §6 协议）。
//
// 协议：Client → "RELAY <token>\n" → Server 回 "RELAY_READY\n"（配对成功）或
// "ERROR <msg>\n"（满/超时/非法）。配对成功后 conn 由 relaySession io.Copy 透传，
// handle 不再触碰它（transferred 标志阻止 defer 误关已转交的 conn）。
//
// transferred 标志的语义：RequestRelay 成功后 conn 所有权离开 handle（pending 队列或
// io.Copy），defer 不再关闭；pending 超时路径由 handle 显式 Close 通知 client。
//
// WaitGroup 契约：wg.Add(1) 必须在 main 的 accept 循环里 go handle 之前调用，不能
// 放到本函数首行——否则 shutdown 时 Wait 可能在尚未调度的 handle goroutine 之前返回。
func handle(conn net.Conn, relay *RelayManager, wg *sync.WaitGroup) {
	defer wg.Done()

	rawConn := conn // saved before任何包装（预留：本实现 conn 无包装，rawConn == conn）
	transferred := false
	defer func() {
		if !transferred {
			rawConn.Close()
		}
	}()

	// 1. 读首行（10s 超时，防慢攻击）→ 期望 "RELAY <token>"
	line, err := readLineStrict(conn, time.Now().Add(10*time.Second))
	if err != nil {
		return // 慢攻击 / 断开：静默关闭（defer）
	}
	parts := strings.SplitN(line, " ", 2)
	if len(parts) != 2 || parts[0] != "RELAY" {
		fmt.Fprintln(conn, "ERROR usage: RELAY <token>")
		return
	}
	token := parts[1]

	// 2. RequestRelay：返回 (paired, notify, err)
	paired, notify, err := relay.RequestRelay(token, rawConn)
	if err != nil {
		fmt.Fprintf(conn, "ERROR %s\n", err)
		return
	}
	// conn 已交 relay 模块（pending 队列或 io.Copy 透传），defer 不再关闭
	transferred = true

	// 3. 第二端：配对成功，io.Copy 已启动，发 RELAY_READY 退出
	if paired {
		fmt.Fprintln(conn, "RELAY_READY")
		return
	}

	// 4. 第一端：pending 等配对，超时兜底防泄漏（spec §7）。
	//    pending 期间不读 conn，无法靠 Read 感知 client 断开（TCP KeepAlive 信号无处
	//    落地），用 relayPendingTimeout（默认 2min）给 pending 泄漏加上界。
	select {
	case <-notify:
		// 配对成功：通过信令通道发 RELAY_READY（client 收到后开始 TLS 握手）
		fmt.Fprintln(conn, "RELAY_READY")
		return
	case <-time.After(relayPendingTimeout):
		relay.CancelRelay(token, rawConn)
		fmt.Fprintf(conn, "ERROR relay timeout (no peer within %v)\n", relayPendingTimeout)
		log.Printf("[relay] pending token='%s' timed out after %v", token, relayPendingTimeout)
		conn.Close() // 主动关让 client 感知（transferred=true 已阻止 defer 双关）
		return
	}
}

// readLineStrict 按字节读取直到 \n（1024 上限，SetReadDeadline）。
// 移植自 nattraversal cmd/signal/main.go：避免 bufio.Reader 预读污染后续 io.Copy 数据。
func readLineStrict(conn net.Conn, deadline time.Time) (string, error) {
	// 清除首行读取设的 ReadDeadline：配对成功后 conn 交 io.Copy 透传，若不清除，残留的
	// deadline（now+10s）会在 10s 后到期，使 io.Copy 读返回 i/o timeout，relay 每 10s
	// 必断（已由 copy err 日志证实：err=... i/o timeout, duration=10s）。
	defer conn.SetReadDeadline(time.Time{})
	var buf [1]byte
	var line []byte
	for {
		conn.SetReadDeadline(deadline)
		_, err := conn.Read(buf[:])
		if err != nil {
			return "", fmt.Errorf("relay read byte: %w", err)
		}
		if buf[0] == '\n' {
			return strings.TrimSpace(string(line)), nil
		}
		line = append(line, buf[0])
		if len(line) > 1024 {
			return "", fmt.Errorf("line too long (>1024 bytes)")
		}
	}
}

// ---------- admin HTTP API ----------

// startAdmin 启动 /health + /stats 的 HTTP 服务（后台 goroutine），返回 server 实例
// 供 main graceful shutdown。仅本地监听（部署时应配 127.0.0.1，不暴露外网）。
func startAdmin(addr string, relay *RelayManager) *http.Server {
	mux := http.NewServeMux()

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(relay.Snapshot())
	})

	srv := &http.Server{Addr: addr, Handler: mux}
	go func() {
		log.Printf("[admin] HTTP API listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("[admin] HTTP server: %v", err)
		}
	}()
	return srv
}
