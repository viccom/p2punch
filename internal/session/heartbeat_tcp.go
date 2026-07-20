package session

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"p2punch/internal/netutil"
	"p2punch/internal/tunnel"
)

// HandleTCPRXSpeedtest reads raw speedtest data from the TCP stream.
// onDone is called with (sizeMB, elapsed, mbps) when complete, or nil for no callback.
// It arms raw-skip mode and starts a background goroutine
// that waits for completion and computes throughput.  Must be called
// synchronously from the frame-reader goroutine to avoid a race where
// ReadFrame() consumes speedtest payload before rawSkip is armed.
func HandleTCPRXSpeedtest(reader *tcpReader, headerLine string, onDone func(int, time.Duration, float64)) {
	var totalBytes int
	fmt.Sscanf(headerLine, "SPEEDTEST:%d", &totalBytes)
	if totalBytes <= 0 {
		return
	}
	sizeMB := totalBytes / (1024 * 1024)
	start := time.Now()

	// Arm immediately so the next ReadFrame call drains the payload.
	reader.StartRawSkip(int64(totalBytes))

	// Overall cap: 1 MB/s floor + 30s slack. If rawSkip doesn't drain by
	// then, the receive path is stuck (sender stalled, conn half-closed,
	// etc.) — report failure instead of hanging the waiter forever.
	deadline := time.Now().Add(time.Duration(totalBytes/(1<<20))*2*time.Second + 30*time.Second)
	if remain := time.Until(deadline); remain < 30*time.Second {
		deadline = time.Now().Add(30 * time.Second)
	}

	// Wait for completion in background.
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for reader.RawSkipRemaining() > 0 {
			select {
			case <-ticker.C:
			case <-time.After(time.Until(deadline)):
				remaining := reader.RawSkipRemaining()
				log.Printf("[SPEEDTEST] rx timeout: %s of %s missing",
					netutil.FormatSize(remaining), netutil.FormatSize(int64(totalBytes)))
				return
			}
		}
		elapsed := time.Since(start)
		mbps := float64(totalBytes) * 8 / elapsed.Seconds() / 1_000_000
		log.Printf("[SPEEDTEST] rx %s in %v = %.2f Mbps",
			netutil.FormatSize(int64(totalBytes)), elapsed.Round(time.Millisecond), mbps)
		if onDone != nil {
			onDone(sizeMB, elapsed, mbps)
		}
	}()
}

// ---- TCP tunnel state ----

// tcpTunnelState manages tunnels over a TCP transport using binary frame multiplexing.
type tcpTunnelState struct {
	mu      sync.Mutex
	tunnels map[uint32]*tunnelAdapter
	writer  *tcpWriter
	nextID  uint32
}

// TCPTunnelState is the exported alias for external use.
type TCPTunnelState = tcpTunnelState

// NewTCPTunnelState creates a tunnel manager for TCP transport.
func NewTCPTunnelState(w *tcpWriter) *TCPTunnelState {
	return &TCPTunnelState{tunnels: make(map[uint32]*tunnelAdapter), writer: w}
}

// Create initiates a tunnel (TCP transport). Returns the adapter
// immediately; the caller is responsible for waiting on ta.active
// (set by the TUNNEL:OK handler) before assuming the tunnel is usable.
func (ts *TCPTunnelState) Create(proto string, localPort int, targetHost string, targetPort int) (*tunnelAdapter, error) {
	uid := ts.allocID()
	ta := &tunnelAdapter{
		ID: uid, Label: fmt.Sprintf("tun-%d", uid),
		LocalPort: localPort, TargetHost: targetHost, TargetPort: targetPort,
		done:   make(chan struct{}),
		writer: ts.writer,
		conns:  make(map[uint32]*connBridge), // initiator: 按 connID 维护本地连接
	}
	ts.mu.Lock()
	ts.tunnels[uid] = ta
	ts.mu.Unlock()

	ts.writer.WriteText(fmt.Sprintf("TUNNEL:OPEN:%d:%s:%d:%s:%d", uid, proto, localPort, targetHost, targetPort))
	log.Printf("[tunnel] tun-%d created (initiator :%d → %s:%d), sent OPEN uid=%d, waiting peer OK", uid, localPort, targetHost, targetPort, uid)
	return ta, nil
}

// HandleControl processes a tunnel control message (text line).
func (ts *TCPTunnelState) HandleControl(line string) { ts.handleControl(line, ts.writer) }

// HandleData processes a tunnel data frame.
func (ts *TCPTunnelState) HandleData(frame *Frame) { ts.handleData(frame) }

// List returns all active tunnels.
func (ts *TCPTunnelState) List() []*tunnelAdapter {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	out := make([]*tunnelAdapter, 0, len(ts.tunnels))
	for _, ta := range ts.tunnels {
		out = append(out, ta)
	}
	return out
}

// allocID 分配一个随机 tunnel ID。用 crypto/rand 而非递增计数——两端都从 1 开始递增
// 时，对端 OPEN 的 tunnelID 会与本端 initiator 碰撞，acceptor handleControl 不检查
// 冲突直接 ts.tunnels[uid]=ta 覆盖本端 initiator，导致该 tunnel 永远等不到自己的 OK
// （实测 :6670 待连接根因）。随机 uint32 碰撞概率 ~1/2^32，多隧道仍极低；仍跳已占用
// + 避 0 + OPEN 冲突检测（下方 handleControl）三重保险。
func (ts *tcpTunnelState) allocID() uint32 {
	for {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			id := atomic.AddUint32(&ts.nextID, 1)
			log.Printf("[tunnel] allocID=%d (⚠️ CRYPTO RAND FAILED, fallback 递增——两端可能碰撞)", id)
			return id
		}
		id := binary.BigEndian.Uint32(b[:])
		if id == 0 {
			continue
		}
		ts.mu.Lock()
		occupied := ts.tunnels[id] != nil
		ts.mu.Unlock()
		if !occupied {
			log.Printf("[tunnel] allocID=%d (crypto/rand 随机)", id)
			return id
		}
		log.Printf("[tunnel] allocID=%d occupied, retry", id)
	}
}

func (ts *tcpTunnelState) handleControl(line string, w *tcpWriter) {
	switch {
	case strings.HasPrefix(line, "TUNNEL:OPEN:"):
		// Use the IPv6-safe parser from the tunnel package: SplitN(":")
		// would mis-parse an IPv6 literal targetHost.
		fields, err := tunnel.ParseTunnelOpen(strings.TrimPrefix(line, "TUNNEL:OPEN:"))
		if err != nil {
			log.Printf("[tunnel] bad OPEN: %v", err)
			return
		}
		var uid uint32
		fmt.Sscanf(fields[0], "%d", &uid)
		proto := fields[1]
		if proto != "tcp" {
			log.Printf("[tunnel] rejected unsupported proto %q from peer", proto)
			return
		}
		var lport, rport int
		fmt.Sscanf(fields[2], "%d", &lport)
		host := fields[3]
		fmt.Sscanf(fields[4], "%d", &rport)

		ta := &tunnelAdapter{
			ID: uid, Label: fmt.Sprintf("tun-%d", uid),
			LocalPort: lport, TargetHost: host, TargetPort: rport,
			done:    make(chan struct{}),
			writer:  ts.writer,
			targets: make(map[uint32]net.Conn), // acceptor: 按 connID 维护 target
		}
		ts.mu.Lock()
		if _, exists := ts.tunnels[uid]; exists {
			// 冲突：uid 已被本地 initiator 占用（两端随机碰撞，极罕见）。
			// 不覆盖——回 CLOSE 让发起方重试换 ID，避免 initiator 状态丢失。
			ts.mu.Unlock()
			log.Printf("[tunnel] OPEN uid=%d conflicts with local tunnel, reject", uid)
			w.WriteText(fmt.Sprintf("TUNNEL:CLOSE:%d", uid))
			return
		}
		ts.tunnels[uid] = ta
		ts.mu.Unlock()
		w.WriteText(fmt.Sprintf("TUNNEL:OK:%d", uid))
		log.Printf("[tunnel] accepted %s (%s -> %s:%d)", ta.Label, proto, host, rport)

	case strings.HasPrefix(line, "TUNNEL:OK:"):
		var uid uint32
		fmt.Sscanf(strings.TrimPrefix(line, "TUNNEL:OK:"), "%d", &uid)
		ts.mu.Lock()
		ta, ok := ts.tunnels[uid]
		ts.mu.Unlock()
		if ok {
			// 同步 listen：失败（端口占用/权限不足）时回滚并通知对端，绝不假装
			// active——否则 CreateTunnel 的等待循环会拿到假成功，用户连本地端口
			// 直接 refused。成功后再标记 active。net.Listen 本就快，不阻塞 reader。
			// 对齐 QUIC 路径(session_quic.go:196-202)的同步 listen + 失败回滚。
			if err := startTCPTunnelListener(ta, w); err != nil {
				log.Printf("[tunnel] %s listen failed: %v", ta.Label, err)
				ts.mu.Lock()
				delete(ts.tunnels, uid)
				ts.mu.Unlock()
				w.WriteText(fmt.Sprintf("TUNNEL:CLOSE:%d", uid))
				return
			}
			ta.active.Store(true)
			log.Printf("[tunnel] %s activated", ta.Label)
		}

	case strings.HasPrefix(line, "TUNNEL:CLOSE:"):
		var uid uint32
		fmt.Sscanf(strings.TrimPrefix(line, "TUNNEL:CLOSE:"), "%d", &uid)
		ts.mu.Lock()
		ta, ok := ts.tunnels[uid]
		if ok { delete(ts.tunnels, uid) }
		ts.mu.Unlock()
		if ok {
			ta.stop()
			w.WriteText(fmt.Sprintf("TUNNEL:CLOSED:%d", uid))
			log.Printf("[tunnel] %s closed by peer", ta.Label)
		}

	case strings.HasPrefix(line, "TUNNEL:CLOSED:"):
		var uid uint32
		fmt.Sscanf(strings.TrimPrefix(line, "TUNNEL:CLOSED:"), "%d", &uid)
		ts.mu.Lock()
		ta, ok := ts.tunnels[uid]
		if ok { delete(ts.tunnels, uid) }
		ts.mu.Unlock()
		if ok { ta.stop(); log.Printf("[tunnel] %s closed", ta.Label) }

	case strings.HasPrefix(line, "TUNNEL:CONNCLOSE:"):
		// 一端某条 conn 断（本地断 / target 断 / dial 失败），通知对端关对应 conn/target。
		// 格式 TUNNEL:CONNCLOSE:tunnelID:connID
		rest := strings.TrimPrefix(line, "TUNNEL:CONNCLOSE:")
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) != 2 {
			break
		}
		var uid, connID uint32
		fmt.Sscanf(parts[0], "%d", &uid)
		fmt.Sscanf(parts[1], "%d", &connID)
		ts.mu.Lock()
		ta, ok := ts.tunnels[uid]
		ts.mu.Unlock()
		if !ok {
			break
		}
		ta.connMu.Lock()
		if ta.conns != nil { // initiator: 关 connBridge（关 local 触发 bridge 退出 + 清 conns）
			if cb, ok := ta.conns[connID]; ok {
				cb.local.Close()
			}
		}
		if ta.targets != nil { // acceptor: 关 target
			if target, ok := ta.targets[connID]; ok {
				target.Close()
				delete(ta.targets, connID)
			}
		}
		ta.connMu.Unlock()
	}
}

func (ts *tcpTunnelState) handleData(frame *Frame) {
	ts.mu.Lock()
	ta, ok := ts.tunnels[frame.TunnelID]
	ts.mu.Unlock()
	if !ok {
		return
	}
	// 多路复用：按 (tunnelID, connID) 路由。conns!=nil 表示 initiator 侧。
	if ta.conns != nil {
		// initiator: 路由到对应 connBridge 的 respCh（阻塞 send，建立端到端回压）。
		ta.connMu.Lock()
		cb, ok := ta.conns[frame.ConnID]
		ta.connMu.Unlock()
		if !ok {
			return
		}
		cb.respCh <- frame.Data
		ta.addIn(uint64(len(frame.Data)))
	} else {
		// acceptor: 按 connID 转发到 target（handleTCPTunnelData 维护 per-conn target）
		handleTCPTunnelData(ta, frame.ConnID, frame.Data)
	}
}

func (ts *tcpTunnelState) close(uid uint32) {
	ts.mu.Lock()
	ta, ok := ts.tunnels[uid]
	if ok { delete(ts.tunnels, uid) }
	ts.mu.Unlock()
	if ok {
		ta.stop()
		ts.writer.WriteText(fmt.Sprintf("TUNNEL:CLOSE:%d", uid))
		log.Printf("[tunnel] %s closed", ta.Label)
	}
}

// CloseTunnel is the exported alias for closing a TCP tunnel by ID.
func (ts *TCPTunnelState) CloseTunnel(uid uint32) error {
	ts.mu.Lock()
	_, ok := ts.tunnels[uid]
	ts.mu.Unlock()
	if !ok {
		return fmt.Errorf("tunnel tun-%d not found", uid)
	}
	ts.close(uid)
	return nil
}

// shutdownAll stops every active tunnel (local listener + done channel).
// Called by tcpSession.Close to release ports and break accept loops.
func (ts *tcpTunnelState) shutdownAll() {
	ts.mu.Lock()
	adapters := make([]*tunnelAdapter, 0, len(ts.tunnels))
	for _, ta := range ts.tunnels {
		adapters = append(adapters, ta)
	}
	ts.tunnels = make(map[uint32]*tunnelAdapter)
	ts.mu.Unlock()
	for _, ta := range adapters {
		ta.stop()
	}
}
