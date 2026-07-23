package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Relay 模块：把同 token 两个 client 的 TCP conn 双向 io.Copy 桥接。
//
// 用途：当 v4-quic / v6-* 等 P2P 直连模式都失败时，作为兜底——
// 只要两端能连上 signal server，就能通过 VPS 中转通信。
//
// 高并发设计：
//   - 每个 session = 2 个 conn + 2 个 goroutine（双向 io.Copy）
//   - sync.Pool 复用 32KB buffer，避免 GC 压力
//   - 一端断开 → 立即 Close 对端 → 双向 read 都返回 → goroutine 退出
//   - max sessions 限制 + TCP KeepAlive 30s，防僵尸占资源
//   - 启动时调 raiseFDLimit 提升进程 fd 上限（Linux 默认 1024 不够）

const (
	DefaultMaxRelaySessions = 10000
	DefaultMaxPending       = 1000 // pending 上限：防止攻击者发 RELAY 但不 JOIN 配对耗尽 fd
	RelayKeepAlivePeriod    = 30 * time.Second
	RelayBufferSize         = 32 * 1024
	FDTarget                = 65535
	RelayPendingTimeout     = 2 * time.Minute // 第一端 RELAY 后等配对的最大时长；超时清理防 pending 泄漏
)

// relayPendingTimeout 是实际用于超时控制的变量（默认 = RelayPendingTimeout）。
// 设计为 var 而非 const 是为了测试可注入短超时；生产代码不修改它。
// 注意：超时由调用方（Phase 1 的 handle）在 <-notify 时用 time.After 触发，
// RelayManager 自身不主动清理 pending；该变量供 handle 读取。
var relayPendingTimeout = RelayPendingTimeout

var relayBufPool = sync.Pool{
	New: func() interface{} {
		b := make([]byte, RelayBufferSize)
		return &b
	},
}

// relaySession 是一对中转连接。
type relaySession struct {
	id        string
	a, b      net.Conn
	createdAt time.Time
	bytesA2B  uint64 // atomic
	bytesB2A  uint64 // atomic
}

func (s *relaySession) run(m *RelayManager) {
	var wg sync.WaitGroup
	wg.Add(2)
	// a→b / b→a 各记方向：先结束（src EOF/error）的方向 = 先断的源端，
	// 用于定位 relay 透传下 ~8-10s 断连的源端（a 还是 b）。
	go func() { defer wg.Done(); s.copy(s.b, s.a, &s.bytesA2B, "a→b") }()
	go func() { defer wg.Done(); s.copy(s.a, s.b, &s.bytesB2A, "b→a") }()
	wg.Wait()

	total := atomic.LoadUint64(&s.bytesA2B) + atomic.LoadUint64(&s.bytesB2A)
	atomic.AddUint64(&m.totalBytes, total)

	m.mu.Lock()
	delete(m.active, s.id)
	m.mu.Unlock()

	log.Printf("[%s] closed (a→b=%s, b→a=%s, total=%s, duration=%v)",
		s.id,
		humanBytes(atomic.LoadUint64(&s.bytesA2B)),
		humanBytes(atomic.LoadUint64(&s.bytesB2A)),
		humanBytes(total),
		time.Since(s.createdAt).Round(time.Second))
}

// copy 是单向 io.CopyBuffer，结束后关闭两端 conn。
// 关闭对端是为了让另一方向的 copy 也能立即从 read 退出（避免半开）。
// 关闭 src 是为了让另一方向的 copy（它把 src 当 dst）也能立即从 write 退出。
func (s *relaySession) copy(dst, src net.Conn, counter *uint64, direction string) {
	bufPtr := relayBufPool.Get().(*[]byte)
	defer relayBufPool.Put(bufPtr)
	buf := *bufPtr

	n, err := io.CopyBuffer(dst, src, buf)
	// err=nil: src 正常 EOF（src 端 client 主动 FIN，即应用层 session.Close）；
	// err≠nil: 读/写错误（如 reset by peer / broken pipe = src 端 TCP 被网络 RST/切断）。
	// 先打印结束的方向 = 先断的源端，是定位 relay 透传 8-10s 断连源端的关键证据。
	log.Printf("[%s] copy %s ended: bytes=%d err=%v", s.id, direction, n, err)
	atomic.AddUint64(counter, uint64(n))
	dst.Close()
	src.Close()
}

// RelayManager 管理 pending 等待队列和 active session 表。
type RelayManager struct {
	mu          sync.Mutex
	pending     map[string]*relayPending // token → 第一端
	active      map[string]*relaySession
	nextID      uint64
	maxSessions int
	maxPending  int

	// 累计监控计数（atomic）
	totalSessions uint64
	totalBytes    uint64
}

type relayPending struct {
	conn   net.Conn
	notify chan struct{} // 配对成功后 close，唤醒第一端的 handle goroutine
}

func NewRelayManager(maxSessions, maxPending int) *RelayManager {
	if maxSessions <= 0 {
		maxSessions = DefaultMaxRelaySessions
	}
	if maxPending <= 0 {
		maxPending = DefaultMaxPending
	}
	return &RelayManager{
		pending:     make(map[string]*relayPending),
		active:      make(map[string]*relaySession),
		maxSessions: maxSessions,
		maxPending:  maxPending,
	}
}

// RequestRelay 处理客户端的 RELAY 命令。
//
// 返回 (paired, notify, error)：
//   - paired=true：本端是第二端，已启动桥接 goroutine。调用方应立即 return。
//   - paired=false, notify!=nil：本端先到，已 pending。调用方应阻塞 <-notify 等待配对。
//   - error!=nil：失败（session 超限等），调用方应关闭 conn。
//
// 注意：成功配对后 conn 由 relaySession 接管，用于 io.Copy 透传。
// 调用方按 paired 结果自行通过 signal 通道发送 RELAY_READY（以便支持加密信令通道）。
//
// 并发设计：锁内只更新 pending/active map，避免慢 client 阻塞其他配对。
func (m *RelayManager) RequestRelay(token string, conn net.Conn) (bool, chan struct{}, error) {
	m.mu.Lock()

	if len(m.active) >= m.maxSessions {
		m.mu.Unlock()
		return false, nil, fmt.Errorf("relay full (max %d sessions)", m.maxSessions)
	}

	peer, ok := m.pending[token]
	if !ok {
		// 本端先到，pending。检查 pending 上限防攻击。
		if len(m.pending) >= m.maxPending {
			m.mu.Unlock()
			return false, nil, fmt.Errorf("relay pending full (max %d)", m.maxPending)
		}
		ch := make(chan struct{})
		m.pending[token] = &relayPending{conn: conn, notify: ch}
		m.mu.Unlock()
		log.Printf("[relay] pending token='%s' waiting for peer", token)
		return false, ch, nil
	}

	// 对端已 pending，本端是第二端。
	// 锁内只更新数据结构 + 准备 io.Copy 任务，不做 I/O。
	delete(m.pending, token)

	sid := atomic.AddUint64(&m.nextID, 1)
	atomic.AddUint64(&m.totalSessions, 1)
	sess := &relaySession{
		id:        fmt.Sprintf("relay-%d", sid),
		a:         peer.conn,
		b:         conn,
		createdAt: time.Now(),
	}
	m.active[sess.id] = sess
	activeCount := len(m.active)
	peerNotify := peer.notify
	m.mu.Unlock()

	// RELAY_READY 由调用方 (handle) 通过信令通道发送，
	// 以便支持加密/非加密混合模式。这里只负责启动 io.Copy 桥接。
	close(peerNotify)
	go sess.run(m)

	log.Printf("[%s] paired (token='%s', active=%d)", sess.id, token, activeCount)
	return true, nil, nil
}

// CancelRelay 在 pending 状态时调用方放弃（如 client 断开）。
func (m *RelayManager) CancelRelay(token string, conn net.Conn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.pending[token]; ok && p.conn == conn {
		delete(m.pending, token)
		log.Printf("[relay] cancelled pending token='%s'", token)
	}
}

// RelayStats 是 RelayManager 的监控快照。
// JSON tag 供 admin /stats HTTP API（snake_case，与 nattraversal admin API 约定一致）。
type RelayStats struct {
	Active        int    `json:"active"`
	Pending       int    `json:"pending"`
	TotalSessions uint64 `json:"total_sessions"` // 累计配对过的 session 数
	TotalBytes    uint64 `json:"total_bytes"`    // 累计中转字节
}

// Snapshot 返回当前监控数据。
func (m *RelayManager) Snapshot() RelayStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return RelayStats{
		Active:        len(m.active),
		Pending:       len(m.pending),
		TotalSessions: atomic.LoadUint64(&m.totalSessions),
		TotalBytes:    atomic.LoadUint64(&m.totalBytes),
	}
}

func humanBytes(n uint64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1fMB", float64(n)/1024/1024)
	default:
		return fmt.Sprintf("%.2fGB", float64(n)/1024/1024/1024)
	}
}
