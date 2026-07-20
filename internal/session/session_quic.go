package session

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"p2punch/internal/heartbeat"
	"p2punch/internal/tunnel"
)

// quicSession implements Session over a QUIC connection.
//
// Layout: a main bidirectional stream carries text control messages
// (HB / MSG / TUNNEL:) and heartbeats. Separate streams carry file
// transfer, speedtest, and tunnel data — dispatched by a 4-byte magic.
//
// Ownership note: outcome.UDPConn is the underlying socket that
// quic.Transport wrapped. quic-go's CloseWithError does NOT close this
// socket — the session holds a reference and closes it explicitly in
// Close() to avoid fd leaks across reconnects. See dep.go:71.
type quicSession struct {
	conn     *quic.Conn
	udpConn  *net.UDPConn // underlying socket (may be nil if QUIC didn't wrap one); closed in Close
	isServer bool
	cb       *callbacks

	// Set by Run before reader/sender goroutines start.
	mainStream *quic.Stream
	writeMu    sync.Mutex
	tm         *tunnel.Manager
	ht         *heartbeat.Tracker

	// Lifecycle.
	ctx       context.Context
	cancel    context.CancelFunc
	closed    atomic.Bool
	done      chan struct{}
	closeOnce sync.Once
}

func newQUICSession(ctx context.Context, out *Outcome, opts *sessionOpts) (Session, error) {
	if out.QuicConn == nil {
		return nil, errors.New("quic session: outcome.QuicConn is nil")
	}
	s := &quicSession{
		conn:     out.QuicConn,
		udpConn:  out.UDPConn,
		isServer: out.IsServer,
		cb:       &opts.cb,
		ht:       heartbeat.NewTracker(),
		done:     make(chan struct{}),
	}
	// Derive s.ctx now so CreateTunnel / SendText etc. can use it
	// before Run is called. Run will replace this with a ctx derived
	// from its own argument (see Run).
	s.ctx, s.cancel = context.WithCancel(ctx)

	// Open the main control stream synchronously so that NewSession
	// returns a fully-usable session — SendText / CreateTunnel can be
	// called immediately, without a Run-before-ready race. After this
	// point s.mainStream is immutable, so reads from other goroutines
	// need no synchronisation (NewSession returning happens-before any
	// caller method invocation).
	var err error
	if s.isServer {
		s.mainStream, err = s.conn.AcceptStream(s.ctx)
	} else {
		s.mainStream, err = s.conn.OpenStreamSync(s.ctx)
	}
	if err != nil {
		s.cancel()
		s.conn.CloseWithError(0, "")
		if s.udpConn != nil {
			s.udpConn.Close()
		}
		return nil, fmt.Errorf("quic main stream: %w", err)
	}
	s.mainStream.SetReadDeadline(time.Now().Add(ReadTimeout))

	s.tm = tunnel.NewManager(s.conn, func(msg string) {
		s.writeMu.Lock()
		fmt.Fprintf(s.mainStream, "%s\n", msg)
		s.writeMu.Unlock()
	})

	return s, nil
}

func (s *quicSession) Transport() string { return "quic" }

// ---- Text messaging ----

func (s *quicSession) SendText(text string) error {
	if s.closed.Load() {
		return ErrSessionClosed
	}
	if s.mainStream == nil {
		return ErrSessionClosed
	}
	s.writeMu.Lock()
	_, err := fmt.Fprintf(s.mainStream, "%s%s\n", msgPrefix, text)
	s.writeMu.Unlock()
	if err != nil {
		return fmt.Errorf("send text: %w", err)
	}
	return nil
}

func (s *quicSession) OnMessage(cb func(string)) {
	s.cb.mu.Lock()
	s.cb.onMessage = cb
	s.cb.mu.Unlock()
}

// ---- File transfer ----

func (s *quicSession) SendFile(path string) (FileTransferResult, error) {
	if s.closed.Load() {
		return FileTransferResult{}, ErrSessionClosed
	}
	return SendFileQUICResult(s.conn, path)
}

func (s *quicSession) OnFileReceived(cb func(FileTransferResult)) {
	s.cb.mu.Lock()
	s.cb.onFileReceived = cb
	s.cb.mu.Unlock()
}

// ---- Speedtest ----

func (s *quicSession) RunSpeedtest(sizeMB int) (SpeedtestResult, error) {
	if s.closed.Load() {
		return SpeedtestResult{}, ErrSessionClosed
	}
	if sizeMB < 1 {
		sizeMB = 1
	}
	if sizeMB > 1000 {
		sizeMB = 1000
	}
	return RunSpeedtestQUICResult(s.conn, sizeMB), nil
}

func (s *quicSession) OnSpeedtestReceived(cb func(SpeedtestResult)) {
	s.cb.mu.Lock()
	s.cb.onSpeedtestRecv = cb
	s.cb.mu.Unlock()
}

// ---- Tunnels ----

func (s *quicSession) CreateTunnel(p tunnel.Params) (TunnelInfo, error) {
	if s.closed.Load() {
		return TunnelInfo{}, ErrSessionClosed
	}
	if s.tm == nil {
		return TunnelInfo{}, ErrSessionClosed
	}
	t, err := s.tm.Create(p)
	if err != nil {
		return TunnelInfo{}, fmt.Errorf("tunnel create: %w", err)
	}

	// Wait synchronously for the peer's TUNNEL:OK so that the returned
	// TunnelInfo refers to a usable tunnel. Without this the HTTP 201
	// response would advertise a tunnel whose listener hasn't started
	// yet, and the user's first connection attempt would fail.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if t.Status() == tunnel.StatusActive {
			break
		}
		select {
		case <-s.ctx.Done():
			s.tm.Close(t.ID)
			return TunnelInfo{}, ErrSessionClosed
		case <-time.After(100 * time.Millisecond):
		}
	}
	if t.Status() != tunnel.StatusActive {
		s.tm.Close(t.ID)
		return TunnelInfo{}, errors.New("tunnel activation timeout (peer did not acknowledge)")
	}

	switch p.Protocol {
	case "tcp":
		if err := tunnel.StartTCPListener(t, s.conn); err != nil {
			s.tm.Close(t.ID)
			return TunnelInfo{}, fmt.Errorf("start tcp listener: %w", err)
		}
	case "udp":
		go tunnel.StartUDPListener(t, s.conn)
	default:
		s.tm.Close(t.ID)
		return TunnelInfo{}, fmt.Errorf("unsupported protocol %q", p.Protocol)
	}
	return tunnelInfoFromTunnel(t), nil
}

func (s *quicSession) CloseTunnel(id uint32) error {
	if s.closed.Load() {
		return ErrSessionClosed
	}
	if s.tm == nil {
		return ErrSessionClosed
	}
	if err := s.tm.Close(id); err != nil {
		return fmt.Errorf("tunnel close: %w", err)
	}
	return nil
}

func (s *quicSession) ListTunnels() []TunnelInfo {
	if s.tm == nil {
		return nil
	}
	out := make([]TunnelInfo, 0, 4)
	for _, t := range s.tm.List() {
		out = append(out, tunnelInfoFromTunnel(t))
	}
	return out
}

// ---- Lifecycle ----

func (s *quicSession) Run(ctx context.Context) error {
	// Replace the ctx created in NewSession with one derived from Run's
	// argument. Cancel the old one first to release its resources; the
	// mainStream opened against the old ctx remains valid (QUIC streams
	// are bound to the conn, not the ctx).
	// 不在开头 cancel 占位 ctx（与并发 CreateTunnel 的 s.ctx.Done() 竞态，重连重建首条
	// 隧道会误判 ErrSessionClosed）。占位 ctx 留到 Run 结束再 cancel 释放。
	oldCancel := s.cancel
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer oldCancel()
	defer close(s.done)
	defer s.Close()
	defer s.tm.Shutdown()

	var wg sync.WaitGroup
	// streamWG tracks detached per-stream goroutines (HandleFileRX,
	// HandleSpeedtestRX). We wait on it AFTER wg so that in-flight
	// transfers observe the closed conn and exit before Run returns.
	var streamWG sync.WaitGroup

	// Reader: heartbeat, MSG, TUNNEL: control on main stream.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer s.cancel()
		scanner := bufio.NewScanner(s.mainStream)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || isProtocolNoise(line) {
				continue
			}
			s.mainStream.SetReadDeadline(time.Now().Add(ReadTimeout))
			s.ht.OnRead()
			if isHeartbeat(line) {
				continue
			}
			if strings.HasPrefix(line, "TUNNEL:") {
				s.tm.HandleControl(line)
				continue
			}
			if strings.HasPrefix(line, msgPrefix) {
				text := strings.TrimPrefix(line, msgPrefix)
				log.Printf("[RECV] %s", text)
				s.cb.fireMessage(text)
			} else {
				log.Printf("[RECV] %s", line)
			}
		}
		if e := scanner.Err(); e != nil {
			log.Printf("[session quic] read: %v", e)
		}
	}()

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
					val := rand.Intn(900000) + 100000
					s.writeMu.Lock()
					fmt.Fprintf(s.mainStream, "HB:%d\n", val)
					s.writeMu.Unlock()
					s.ht.OnWrite()
				}
			}
		}
	}()

	// Incoming stream accept: file / speedtest / tunnel-data.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer s.cancel()
		for {
			st, e := s.conn.AcceptStream(s.ctx)
			if e != nil {
				log.Printf("[session quic] accept stream: %v", e)
				return
			}
			header := make([]byte, 4)
			if _, e := io.ReadFull(st, header); e != nil {
				log.Printf("[session quic] stream header: %v", e)
				st.Close()
				continue
			}
			magic := binary.BigEndian.Uint32(header)
			switch magic {
			case FileMagic:
				streamWG.Add(1)
				go func(st *quic.Stream) {
					defer streamWG.Done()
					HandleFileRX(st, func(name, savePath string, size int64, elapsed time.Duration) {
						s.cb.fireFile(FileTransferResult{FileName: name, Path: savePath, Size: size, Elapsed: elapsed})
					})
				}(st)
			case tunnel.TCPMagic, tunnel.UDPMagic:
				s.tm.HandleDataStream(magic, st)
			default:
				streamWG.Add(1)
				go func(st *quic.Stream, init []byte) {
					defer streamWG.Done()
					HandleSpeedtestRX(st, init, func(r SpeedtestResult) {
						s.cb.fireSpeedtest(r)
					})
				}(st, header)
			}
		}
	}()

	wg.Wait()
	streamWG.Wait()
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("session ctx: %w", err)
	}
	return nil
}

func (s *quicSession) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if s.cancel != nil {
			s.cancel()
		}
		if s.mainStream != nil {
			s.mainStream.Close()
		}
		// Close QUIC conn so AcceptStream returns immediately.
		// Closing may race with reader detecting ctx cancellation;
		// quic-go tolerates concurrent CloseWithError.
		s.conn.CloseWithError(0, "")
		// quic-go's CloseWithError does NOT close the underlying UDP socket
		// that quic.Transport wrapped — we own it (see dep.go:71) and must
		// close it explicitly to avoid fd leaks on reconnect.
		if s.udpConn != nil {
			s.udpConn.Close()
		}
	})
	return nil
}

func (s *quicSession) Done() <-chan struct{} { return s.done }

// tunnelInfoFromTunnel copies the public fields of a *tunnel.Tunnel into
// a lock-free TunnelInfo. Stats are read with atomic.LoadUint64 because
// they are written via atomic.AddUint64 in tunnel.addIn/addOut — a plain
// read is a race per the Go memory model.
func tunnelInfoFromTunnel(t *tunnel.Tunnel) TunnelInfo {
	return TunnelInfo{
		ID: t.ID, Label: t.StringID(), Protocol: t.Params.Protocol,
		LocalPort: t.Params.LocalPort, TargetHost: t.Params.TargetHost, TargetPort: t.Params.TargetPort,
		BytesIn:  atomic.LoadUint64(&t.Stats.BytesIn),
		BytesOut: atomic.LoadUint64(&t.Stats.BytesOut),
	}
}
