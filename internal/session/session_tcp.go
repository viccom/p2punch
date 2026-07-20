package session

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"p2punch/internal/crypto"
	"p2punch/internal/heartbeat"
	"p2punch/internal/tunnel"
)

// tcpSession implements Session over a TCP connection using the FrameIO
// multiplexer (text lines + binary frames interleaved on a single byte
// stream). See tcp_mux.go for the framing protocol.
type tcpSession struct {
	conn net.Conn
	cb   *callbacks

	// Built in constructor; used by all goroutines.
	writer *tcpWriter
	reader *tcpReader
	frx    *tcpFileRX
	ts     *tcpTunnelState
	ht     *heartbeat.Tracker

	// readDeadline 控制 reader 的 per-frame 超时；relay 模式用更宽容的值。
	readDeadline time.Duration

	ctx       context.Context
	cancel    context.CancelFunc
	closed    atomic.Bool
	done      chan struct{}
	closeOnce sync.Once
}

func newTCPSession(out *Outcome, opts *sessionOpts) (Session, error) {
	if out.TCPConn == nil {
		return nil, errors.New("tcp session: outcome.TCPConn is nil")
	}
	conn := out.TCPConn
	var connNet net.Conn = conn
	if opts.key != nil {
		enc, err := crypto.NewEncryptedConn(conn, opts.key)
		if err != nil {
			return nil, fmt.Errorf("tcp session crypto: %w", err)
		}
		connNet = enc
	}
	writer := newTCPWriter(connNet)
	reader := newTCPReader(connNet)
	frx := &tcpFileRX{}
	reader.SetFileRX(frx)
	ts := &tcpTunnelState{
		tunnels: make(map[uint32]*tunnelAdapter),
		writer:  writer,
	}
	// relay 模式下 VPS 中转可能拥塞（1-10Mbps），用更宽容的 ReadTimeout
	// 防止单 frame 间隔 >35s 误判为断线。
	readDeadline := ReadTimeout
	if out.IsRelay {
		readDeadline = RelayReadTimeout
	}
	// 预建 ctx/cancel，使 CreateTunnel/SendText 等可在 Run 之前调用（对齐
	// session_quic.go:66-69）。Run 会 cancel 这个 placeholder 并派生基于传入
	// ctx 的子 ctx。
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &tcpSession{
		conn:         connNet,
		cb:           &opts.cb,
		writer:       writer,
		reader:       reader,
		frx:          frx,
		ts:           ts,
		ht:           heartbeat.NewTracker(),
		readDeadline: readDeadline,
		ctx:          bgCtx,
		cancel:       bgCancel,
		done:         make(chan struct{}),
	}, nil
}

func (s *tcpSession) Transport() string { return "tcp" }

// ---- Text ----

func (s *tcpSession) SendText(text string) error {
	if s.closed.Load() {
		return ErrSessionClosed
	}
	return s.writer.WriteText(msgPrefix + text)
}

func (s *tcpSession) OnMessage(cb func(string)) {
	s.cb.mu.Lock()
	s.cb.onMessage = cb
	s.cb.mu.Unlock()
}

// ---- File ----

func (s *tcpSession) SendFile(path string) (FileTransferResult, error) {
	if s.closed.Load() {
		return FileTransferResult{}, ErrSessionClosed
	}
	return s.writer.WriteFile(path)
}

func (s *tcpSession) OnFileReceived(cb func(FileTransferResult)) {
	s.cb.mu.Lock()
	s.cb.onFileReceived = cb
	s.cb.mu.Unlock()
}

// ---- Speedtest ----

func (s *tcpSession) RunSpeedtest(sizeMB int) (SpeedtestResult, error) {
	if s.closed.Load() {
		return SpeedtestResult{}, ErrSessionClosed
	}
	if sizeMB < 1 {
		sizeMB = 1
	}
	if sizeMB > 1000 {
		sizeMB = 1000
	}
	return RunSpeedtestTCPResult(s.writer, sizeMB), nil
}

func (s *tcpSession) OnSpeedtestReceived(cb func(SpeedtestResult)) {
	s.cb.mu.Lock()
	s.cb.onSpeedtestRecv = cb
	s.cb.mu.Unlock()
}

// ---- Tunnels ----

func (s *tcpSession) CreateTunnel(p tunnel.Params) (TunnelInfo, error) {
	if s.closed.Load() {
		return TunnelInfo{}, ErrSessionClosed
	}
	if p.Protocol != "tcp" {
		return TunnelInfo{}, ErrUnsupported
	}
	ta, err := s.ts.Create(p.Protocol, p.LocalPort, p.TargetHost, p.TargetPort)
	if err != nil {
		return TunnelInfo{}, err
	}

	// Wait synchronously for the peer's TUNNEL:OK so the returned
	// TunnelInfo refers to a fully-activated tunnel. The TUNNEL:OK
	// handler (handleControl) also starts the local listener via
	// startTCPTunnelListener once ta.active is set.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ta.active.Load() {
			break
		}
		select {
		case <-s.ctx.Done():
			s.ts.CloseTunnel(ta.ID)
			return TunnelInfo{}, ErrSessionClosed
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !ta.active.Load() {
		s.ts.CloseTunnel(ta.ID)
		return TunnelInfo{}, errors.New("tunnel activation timeout (peer did not acknowledge)")
	}
	return tunnelInfoFromAdapter(ta), nil
}

func (s *tcpSession) CloseTunnel(id uint32) error {
	if s.closed.Load() {
		return ErrSessionClosed
	}
	return s.ts.CloseTunnel(id)
}

func (s *tcpSession) ListTunnels() []TunnelInfo {
	list := s.ts.List()
	out := make([]TunnelInfo, 0, len(list))
	for _, ta := range list {
		out = append(out, tunnelInfoFromAdapter(ta))
	}
	return out
}

// ---- Lifecycle ----

func (s *tcpSession) Run(ctx context.Context) error {
	// 派生基于传入 ctx 的子 ctx。不在开头 cancel 占位 ctx——否则与并发的 CreateTunnel
	// 竞态：CreateTunnel 的等待 select 可能已绑定占位 ctx.Done()，开头 cancel 会让它误判
	// ErrSessionClosed（重连重建首条隧道随机失败）。占位 ctx 留到 Run 结束再 cancel 释放。
	oldCancel := s.cancel
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer oldCancel()
	defer close(s.done)
	defer s.Close()

	// Wire the file-RX callback now (cb may be set after construction
	// via OnFileReceived, but frx.OnComplete is set once here and forwards
	// through s.cb so later registrations still take effect).
	s.frx.OnComplete = func(name, savePath string, size int64, elapsed time.Duration) {
		s.cb.fireFile(FileTransferResult{FileName: name, Path: savePath, Size: size, Elapsed: elapsed})
	}

	var wg sync.WaitGroup

	// Heartbeat ticker.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(HeartbeatFreq)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				if s.ht.ShouldBeat(HeartbeatFreq) {
					if err := s.writer.WriteText("HB:1"); err != nil {
						log.Printf("[session tcp] heartbeat write: %v", err)
						s.cancel()
						return
					}
					s.ht.OnWrite()
				}
			}
		}
	}()

	// Frame reader: text + tunnel-data + raw-skip (speedtest/file payload).
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer s.cancel()
		for {
			// Refresh read deadline per frame to detect dead peers.
			s.conn.SetReadDeadline(time.Now().Add(s.readDeadline))
			frame, err := s.reader.ReadFrame()
			if err != nil {
				if errors.Is(err, ErrResync) {
					continue
				}
				log.Printf("[session tcp] read: %v", err)
				return
			}
			s.ht.OnRead()
			switch frame.Type {
			case 'L':
				line := strings.TrimSpace(frame.Text)
				if line == "" || isHeartbeat(line) {
					continue
				}
				if consumed, _ := s.frx.feedLine(line); consumed {
					continue
				}
				if strings.HasPrefix(line, "TUNNEL:") {
					s.ts.HandleControl(line)
					continue
				}
				if strings.HasPrefix(line, "SPEEDTEST:") {
					HandleTCPRXSpeedtest(s.reader, line, func(sizeMB int, elapsed time.Duration, mbps float64) {
						s.cb.fireSpeedtest(SpeedtestResult{SizeMB: sizeMB, Elapsed: elapsed, Mbps: mbps})
					})
					continue
				}
				if isProtocolNoise(line) {
					continue
				}
				if strings.HasPrefix(line, msgPrefix) {
					text := strings.TrimPrefix(line, msgPrefix)
					log.Printf("[RECV] %s", text)
					s.cb.fireMessage(text)
				} else {
					log.Printf("[RECV] %s", line)
				}
			case 'T':
				s.ts.HandleData(frame)
			}
		}
	}()

	wg.Wait()
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("session ctx: %w", err)
	}
	return nil
}

func (s *tcpSession) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if s.cancel != nil {
			s.cancel()
		}
		// Stop all local tunnel listeners so their accept loops exit
		// and bound ports are released. bridgeTCPTunnel goroutines for
		// already-accepted conns will wind down when either side closes
		// the underlying TCP conn (next line) or the peer disconnects.
		s.ts.shutdownAll()
		// Close conn to unblock reader.ReadFrame and writer.WriteText.
		s.conn.Close()
	})
	return nil
}

func (s *tcpSession) Done() <-chan struct{} { return s.done }

// tunnelInfoFromAdapter copies the public fields of a *tunnelAdapter into
// a lock-free TunnelInfo. statsIn/Out are read atomically because they are
// written via atomic.AddUint64 in tunnelAdapter.addIn/addOut.
func tunnelInfoFromAdapter(ta *tunnelAdapter) TunnelInfo {
	return TunnelInfo{
		ID: ta.ID, Label: ta.Label, Protocol: "tcp",
		LocalPort: ta.LocalPort, TargetHost: ta.TargetHost, TargetPort: ta.TargetPort,
		BytesIn:  atomic.LoadUint64(&ta.statsIn),
		BytesOut: atomic.LoadUint64(&ta.statsOut),
	}
}
