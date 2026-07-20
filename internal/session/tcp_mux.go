package session

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ErrResync is returned by ReadFrame when the stream was resynchronised.
// The caller should retry ReadFrame rather than treating it as a fatal error.
var ErrResync = errors.New("tcp-mux: stream resynchronised")

// TCP frame multiplexing:
//
// The single TCP byte stream carries interleaved text and binary frames.
//
//   Text frame:   any printable ASCII line ending with \n
//   Binary frame: \x00 M A G I C [tunnelID 4B] [length 4B] [data N bytes]
//                 where MAGIC = 0x4E 0x54 0x54 0x56 ("NTTV")
//
// \x00 never appears as the first byte of a text line, so the receiver
// can dispatch by reading one byte.  The 4-byte magic after the marker
// enables resynchronisation: if the reader ever reads a binary frame
// whose magic doesn't match, it scans forward for the next \x00 + MAGIC
// boundary and recovers without dropping the connection.

const (
	frameBinaryMarker  = 0x00
	frameSyncMagic     = 0x4E545456 // "NTTV"
	frameHeaderSize    = 1 + 4 + 4 + 4 + 4 // marker + magic + tunnelID + connID + length
	maxTunnelFrameSize = 65536          // 64 KB sanity cap for tunnel data
	rawSkipReadTimeout = 60 * time.Second // per-read deadline during raw-skip (speedtest/file)
)

var frameSyncBytes = []byte{0x4E, 0x54, 0x54, 0x56} // "NTTV" in big-endian

// ---- Writer ----

// tcpWriter provides thread-safe frame writing over a TCP connection.
type tcpWriter struct {
	conn net.Conn
	mu   sync.Mutex
}

func newTCPWriter(conn net.Conn) *tcpWriter { return &tcpWriter{conn: conn} }

// TCPWriter is the exported alias for thread-safe TCP writing.
type TCPWriter = tcpWriter

// NewTCPWriter creates a thread-safe TCP frame writer.
func NewTCPWriter(conn net.Conn) *tcpWriter { return newTCPWriter(conn) }

// NewTCPReader creates a stateful TCP frame reader.
func NewTCPReader(conn net.Conn) *tcpReader { return newTCPReader(conn) }

// SetFileRX sets the file receiver for handling incoming FILE transfers.
func (r *tcpReader) SetFileRX(rx *tcpFileRX) { r.fileRX = rx }

// CheckFileRX feeds a text line to the file receiver. Returns true if consumed.
func (r *tcpReader) CheckFileRX(line string) bool {
	if r.fileRX == nil {
		return false
	}
	ok, _ := r.fileRX.feedLine(line)
	return ok
}

// TCPFileRX is the exported file receiver for TCP.
type TCPFileRX = tcpFileRX

// WriteText writes a text line (appends \n if missing).
func (w *tcpWriter) WriteText(msg string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(msg) == 0 || msg[len(msg)-1] != '\n' {
		msg += "\n"
	}
	if _, err := w.conn.Write([]byte(msg)); err != nil {
		return fmt.Errorf("tcp write line: %w", err)
	}
	return nil
}

// WriteTunnel writes a tunnel data frame with sync magic. connID identifies
// the specific local connection within the tunnel（多路复用：一个 tunnel 映射本地端口，
// 多条本地连接通过 connID 区分，避免数据串流）。
func (w *tcpWriter) WriteTunnel(tunnelID, connID uint32, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	header := make([]byte, frameHeaderSize)
	header[0] = frameBinaryMarker
	binary.BigEndian.PutUint32(header[1:5], frameSyncMagic)
	binary.BigEndian.PutUint32(header[5:9], tunnelID)
	binary.BigEndian.PutUint32(header[9:13], connID)
	binary.BigEndian.PutUint32(header[13:17], uint32(len(data)))
	if _, err := w.conn.Write(header); err != nil {
		return fmt.Errorf("tcp write tunnel header: %w", err)
	}
	if _, err := w.conn.Write(data); err != nil {
		return fmt.Errorf("tcp write tunnel data: %w", err)
	}
	return nil
}

// WriteRaw writes raw bytes (for file transfer, speedtest data).
func (w *tcpWriter) WriteRaw(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.conn.Write(data)
	if err != nil {
		return n, fmt.Errorf("tcp write raw: %w", err)
	}
	return n, nil
}

// WriteFile sends a complete file over TCP atomically (holds lock for duration).
func (w *tcpWriter) WriteFile(path string) (FileTransferResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return sendFileRaw(w.conn, path)
}

// tcpHandshake performs a quick bidirectional handshake to verify the TCP
// connection is alive and both ends are talking to each other (not mismatched).
func tcpHandshake(conn net.Conn, timeout time.Duration) error {
	conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write([]byte("P2P:HELLO\n")); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	conn.SetDeadline(time.Time{})
	if string(buf[:n]) != "P2P:HELLO\n" {
		return fmt.Errorf("unexpected response: %q", string(buf[:n]))
	}
	return nil
}

// ---- Reader ----

// tcpReader provides stateful frame reading over a TCP connection.
// It handles interleaved text lines and binary tunnel frames, as well
// as raw byte passthrough for file transfers and speedtests.
type tcpReader struct {
	conn net.Conn
	buf  bytes.Buffer // unprocessed bytes from last read

	// File receive state (set externally by the caller)
	fileRX *tcpFileRX

	// Raw-skip mode: when > 0, ReadFrame consumes and discards this many
	// bytes before resuming normal framing.  Used by speedtest receive
	// to consume the raw payload after the SPEEDTEST: header line.
	rawSkip atomic.Int64
}

func newTCPReader(conn net.Conn) *tcpReader {
	return &tcpReader{conn: conn}
}

// StartRawSkip arms raw-skip mode for n bytes.  The next n bytes read from
// the TCP stream by ReadFrame will be consumed and discarded.  Callers
// (speedtest receiver) should call this immediately after detecting the
// header line, then poll until n bytes have been consumed.
func (r *tcpReader) StartRawSkip(n int64) {
	r.rawSkip.Store(n)
}

// RawSkipRemaining returns the number of bytes still to consume in raw-skip mode.
func (r *tcpReader) RawSkipRemaining() int64 { return r.rawSkip.Load() }

// ReadFrame reads and returns the next frame from the TCP stream.
//
// If a file transfer is active (fileRX.active()), raw bytes are passed
// through to the file receiver. Otherwise, the reader dispatches:
//
//	\x00 → binary tunnel frame
//	else → text line (read until \n)
//
// Returns io.EOF when the connection is closed.
func (r *tcpReader) ReadFrame() (*Frame, error) {
	for {
		// Raw-skip mode: consume speedtest payload bytes
		if r.rawSkip.Load() > 0 {
			if err := r.consumeRawSkip(); err != nil {
				return nil, err
			}
			continue
		}

		// If file receive is active, feed buffered data first, then network
		if r.fileRX != nil && r.fileRX.active() {
			// Consume buffered data first
			if r.buf.Len() > 0 {
				raw := r.buf.Bytes()
				n := r.fileRX.ProcessTCPRaw(raw)
				r.buf.Next(n)
				if r.fileRX.active() {
					continue // need more data
				}
				// File transfer done; fall through to process remaining text lines
				continue
			}
			// Buffer empty, read from network
			raw := make([]byte, 65535)
			n, err := r.conn.Read(raw)
			if err != nil {
				return nil, fmt.Errorf("tcp read frame: %w", err)
			}
			consumed := r.fileRX.ProcessTCPRaw(raw[:n])
			// Always preserve unconsumed bytes — when fileRX is still active
			// but ProcessTCPRaw only ate part of the buffer (e.g. finished
			// the filename header but not the file content), the remainder
			// belongs to the active transfer and must be fed back through
			// the buf path on the next loop iteration.
			if consumed < n {
				r.buf.Write(raw[consumed:n])
			}
			continue
		}

		// Ensure we have at least 1 byte to peek
		if r.buf.Len() == 0 {
			chunk := make([]byte, 65535)
			n, err := r.conn.Read(chunk)
			if err != nil {
				return nil, fmt.Errorf("tcp read chunk: %w", err)
			}
			r.buf.Write(chunk[:n])
		}

		first, _ := r.buf.ReadByte()
		if first == frameBinaryMarker {
			fr, err := r.readBinaryFrame()
			if err != nil {
				// If resync succeeded, retry the whole frame read
				if errors.Is(err, ErrResync) {
					continue
				}
				return nil, err
			}
			return fr, nil
		}
		// Text line: put the byte back and read until \n
		r.buf.UnreadByte()
		return r.readLine()
	}
}

// consumeRawSkip drains up to rawSkip bytes from the buffer and connection.
//
// 返回值区分两类情况，对应 ReadFrame 的两种处理：
//   - 瞬时超时（deadline expired）：返回 nil，保留 rawSkip > 0。speedtest 接收方
//     （HandleTCPRXSpeedtest）据此观察"仍在传输"；ReadFrame 会 continue 重试。
//   - 持久错误（conn closed / EOF / reset）：返回该 error，ReadFrame 上抛、reader
//     退出。否则 conn.Close 之后每次 Read 立即返回持久错误，ReadFrame 无限 continue
//     会 CPU 100% 死循环、Session 永久挂死。
//
// 每次网络读续 deadline，慢发送方（NAT 背压、GC 暂停）不会中途触发帧读的 35s 上限。
func (r *tcpReader) consumeRawSkip() error {
	// Drain buffer first
	if r.buf.Len() > 0 {
		n := int64(r.buf.Len())
		if rem := r.rawSkip.Load(); n > rem {
			n = rem
		}
		r.buf.Next(int(n))
		r.rawSkip.Add(-n)
		if r.rawSkip.Load() == 0 {
			return nil
		}
	}

	// Drain from network in chunks
	buf := make([]byte, 65535)
	for r.rawSkip.Load() > 0 {
		chunk := buf
		rem := r.rawSkip.Load()
		if int64(len(chunk)) > rem {
			chunk = buf[:rem]
		}
		// Extend deadline per read so a long speedtest doesn't trip the
		// frame reader's idle timeout.
		r.conn.SetReadDeadline(time.Now().Add(rawSkipReadTimeout))
		n, err := r.conn.Read(chunk)
		if err != nil {
			// Reset deadline so subsequent ReadFrame calls don't inherit it.
			r.conn.SetReadDeadline(time.Now().Add(ReadTimeout))
			// 瞬时超时：保留 rawSkip，返回 nil（speedtest 仍在跑）
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return nil
			}
			// 持久错误：上抛，reader 退出，避免死循环
			return fmt.Errorf("tcp read raw: %w", err)
		}
		r.rawSkip.Add(-int64(n))
	}
	return nil
}

func (r *tcpReader) readLine() (*Frame, error) {
	const maxLineLen = 65536
	var line bytes.Buffer
	for {
		b, err := r.buf.ReadByte()
		if err != nil {
			chunk := make([]byte, 65535)
			n, readErr := r.conn.Read(chunk)
			if readErr != nil {
				if line.Len() > 0 {
					return &Frame{Type: 'L', Text: line.String()}, nil
				}
				return nil, fmt.Errorf("tcp read line: %w", readErr)
			}
			if line.Len()+n > maxLineLen {
				return nil, fmt.Errorf("text line too long: %d bytes", line.Len()+n)
			}
			r.buf.Write(chunk[:n])
			continue
		}
		if b == '\n' {
			return &Frame{Type: 'L', Text: line.String()}, nil
		}
		if line.Len() >= maxLineLen {
			return nil, fmt.Errorf("text line exceeds max length %d", maxLineLen)
		}
		line.WriteByte(b)
	}
}

func (r *tcpReader) readBinaryFrame() (*Frame, error) {
	// Read and verify sync magic (4 bytes)
	magic := make([]byte, 4)
	if _, err := io.ReadFull(io.MultiReader(&r.buf, r.conn), magic); err != nil {
		return nil, fmt.Errorf("tunnel frame magic: %w", err)
	}
	magicVal := binary.BigEndian.Uint32(magic)
	if magicVal != frameSyncMagic {
		log.Printf("[tcp-mux] bad magic 0x%08X, resyncing...", magicVal)
		if err := r.resync(); err != nil {
			return nil, fmt.Errorf("resync: %w", err)
		}
		return nil, ErrResync
	}

	// Read tunnelID + connID + dataLen (12 bytes)
	header := make([]byte, 12)
	if _, err := io.ReadFull(io.MultiReader(&r.buf, r.conn), header); err != nil {
		return nil, fmt.Errorf("tunnel frame header: %w", err)
	}
	tunnelID := binary.BigEndian.Uint32(header[0:4])
	connID := binary.BigEndian.Uint32(header[4:8])
	dataLen := binary.BigEndian.Uint32(header[8:12])
	if dataLen > maxTunnelFrameSize {
		log.Printf("[tcp-mux] bad frame length %d (max %d), resyncing...", dataLen, maxTunnelFrameSize)
		if err := r.resync(); err != nil {
			return nil, fmt.Errorf("resync: %w", err)
		}
		return nil, ErrResync
	}
	data := make([]byte, dataLen)
	if _, err := io.ReadFull(io.MultiReader(&r.buf, r.conn), data); err != nil {
		return nil, fmt.Errorf("tunnel frame data: %w", err)
	}
	return &Frame{Type: 'T', TunnelID: tunnelID, ConnID: connID, Data: data}, nil
}

// resync scans the stream forward to find the next \x00 + MAGIC sequence,
// consuming and discarding bytes until a valid sync point is found.  After
// resync the buffer contains bytes after the sync marker, ready for a fresh
// frame read.
func (r *tcpReader) resync() error {
	r.buf.Reset()

	var skipped int
	scanBuf := make([]byte, 65535)
	target := []byte{frameBinaryMarker, frameSyncBytes[0], frameSyncBytes[1], frameSyncBytes[2], frameSyncBytes[3]}
	overlap := len(target) - 1 // bytes to retain for cross-chunk matching

	// Start: position 0 is free for new data
	readStart := 0

	for {
		n, err := r.conn.Read(scanBuf[readStart:])
		if err != nil {
			return fmt.Errorf("read during resync (skipped %d bytes): %w", skipped, err)
		}
		skipped += n
		searchEnd := readStart + n

		idx := bytes.Index(scanBuf[:searchEnd], target)
		if idx >= 0 {
			if idx+len(target) < searchEnd {
				r.buf.Write(scanBuf[idx+len(target):searchEnd])
			}
			log.Printf("[tcp-mux] resynced after %d skipped bytes", skipped-(searchEnd-idx))
			return nil
		}

		// Preserve last 'overlap' bytes at the start for the next read
		if searchEnd > overlap {
			copy(scanBuf[:overlap], scanBuf[searchEnd-overlap:searchEnd])
			readStart = overlap
		} else {
			readStart = searchEnd
		}
	}
}

// ---- Frame ----

// Frame is a decoded frame from the TCP stream.
type Frame struct {
	Type     byte   // 'L' = text line, 'T' = tunnel binary
	Text     string // for Type='L'
	TunnelID uint32 // for Type='T'
	ConnID   uint32 // for Type='T'：同一 tunnel 下区分多条本地连接（多路复用）
	Data     []byte // for Type='T'
}

// ---- TCP Tunnel Listener ----

// startTCPTunnelListener starts a TCP listener for a tunnel (initiator side),
// using the frame writer to send data to the peer. The listener is stored
// on the tunnelAdapter so tcpSession.Close can shut it down via stop().
func startTCPTunnelListener(t *tunnelAdapter, w *tcpWriter) error {
	addr := fmt.Sprintf(":%d", t.LocalPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen tcp :%d: %w", t.LocalPort, err)
	}
	log.Printf("[tunnel] %s listening on TCP :%d", t.Label, t.LocalPort)
	t.lnMu.Lock()
	t.ln = ln
	t.lnMu.Unlock()
	go func() {
		defer ln.Close()
		for {
			conn, err := ln.Accept()
			if err != nil {
				select {
				case <-t.done:
					return
				default:
					log.Printf("[tunnel] %s accept: %v", t.Label, err)
					return
				}
			}
			// 多路复用：每个本地连接独立 connID + connBridge，数据按 connID 区分。
			connID := atomic.AddUint32(&t.nextConnID, 1)
			cb := &connBridge{id: connID, local: conn.(*net.TCPConn), respCh: make(chan []byte, 64)}
			t.connMu.Lock()
			t.conns[connID] = cb
			t.connMu.Unlock()
			go bridgeConn(t, w, cb)
		}
	}()
	return nil
}

// bridgeConn 桥接一条本地连接（connBridge）到 P2P 通道。双向：local→remote 读 local
// 写 tunnel 帧（带 connID）；remote→local 从 cb.respCh 写 local。任一方向退出即结束，
// 清理 conns + 通知对端 CONNCLOSE 关对应 conn/target。
func bridgeConn(t *tunnelAdapter, w *tcpWriter, cb *connBridge) {
	defer func() {
		cb.local.Close()
		t.connMu.Lock()
		delete(t.conns, cb.id)
		t.connMu.Unlock()
		_ = w.WriteText(fmt.Sprintf("TUNNEL:CONNCLOSE:%d:%d", t.ID, cb.id))
	}()

	done := make(chan struct{}, 2)

	// t.done（P2P 断开）时关 local，唤醒阻塞的 Read。
	go func() { <-t.done; cb.local.Close() }()

	// local → remote
	go func() {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32768)
		for {
			n, err := cb.local.Read(buf)
			if err != nil {
				return
			}
			if err := w.WriteTunnel(t.ID, cb.id, buf[:n]); err != nil {
				log.Printf("[tunnel] %s conn-%d write: %v", t.Label, cb.id, err)
				return
			}
			t.addOut(uint64(n))
		}
	}()

	// remote → local（cb.respCh 由 handleData 按 connID 路由填入）
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			select {
			case <-t.done:
				return
			case data, ok := <-cb.respCh:
				if !ok {
					return
				}
				if _, err := cb.local.Write(data); err != nil {
					return
				}
				t.addIn(uint64(len(data)))
			}
		}
	}()

	<-done
}

// handleTCPTunnelData 处理 acceptor 侧入站隧道数据（按 connID 维护独立 target 连接，
// 多路复用）。target dial/read/write 任一失败发 CONNCLOSE 通知 initiator（H2，防静默死）。
func handleTCPTunnelData(t *tunnelAdapter, connID uint32, data []byte) {
	t.addIn(uint64(len(data)))
	t.connMu.Lock()
	target, exists := t.targets[connID]
	t.connMu.Unlock()
	if !exists {
		targetAddr := net.JoinHostPort(t.TargetHost, fmt.Sprint(t.TargetPort))
		c, err := net.Dial("tcp", targetAddr)
		if err != nil {
			log.Printf("[tunnel] %s conn-%d dial %s: %v", t.Label, connID, targetAddr, err)
			_ = t.writer.WriteText(fmt.Sprintf("TUNNEL:CONNCLOSE:%d:%d", t.ID, connID))
			return
		}
		target = c
		t.connMu.Lock()
		t.targets[connID] = target
		t.connMu.Unlock()
		// target → tunnel（带 connID）
		go func() {
			defer target.Close()
			buf := make([]byte, 32768)
			for {
				n, err := target.Read(buf)
				if err != nil {
					_ = t.writer.WriteText(fmt.Sprintf("TUNNEL:CONNCLOSE:%d:%d", t.ID, connID))
					t.connMu.Lock()
					delete(t.targets, connID)
					t.connMu.Unlock()
					return
				}
				t.addOut(uint64(n))
				if werr := t.writer.WriteTunnel(t.ID, connID, buf[:n]); werr != nil {
					return
				}
			}
		}()
	}
	if _, err := target.Write(data); err != nil {
		log.Printf("[tunnel] %s conn-%d write target: %v", t.Label, connID, err)
		_ = t.writer.WriteText(fmt.Sprintf("TUNNEL:CONNCLOSE:%d:%d", t.ID, connID))
		t.connMu.Lock()
		delete(t.targets, connID)
		t.connMu.Unlock()
	}
}

// ---- Tunnel adapter (shared between TCP and QUIC tunnels) ----

// connBridge 是 initiator 侧一条本地连接的桥接状态：每条 accept 的本地 TCP 连接
// 分配独立 connID + respCh，使同一 tunnel 下多条本地连接数据按 connID 区分、互不串流。
type connBridge struct {
	id     uint32
	local  *net.TCPConn
	respCh chan []byte
}

type tunnelAdapter struct {
	ID         uint32
	Label      string
	LocalPort  int
	TargetHost string
	TargetPort int

	// writer 是共享 TCP 帧写器（initiator + acceptor 都用）。
	writer *tcpWriter

	done chan struct{}

	// ln 是 initiator 侧本地 TCP listener。
	lnMu sync.Mutex
	ln   net.Listener

	// statsIn/Out 原子访问。
	statsIn  uint64
	statsOut uint64

	// TUNNEL:OK 收到后置 true。
	active atomic.Bool

	// 多路复用：同一 tunnel 下按 connID 维护多条连接。conns!=nil 表示 initiator 侧
	//（Create 时建），targets!=nil 表示 acceptor 侧（handleControl TUNNEL:OPEN 时建）。
	connMu     sync.Mutex
	conns      map[uint32]*connBridge // initiator: connID → bridge
	targets    map[uint32]net.Conn    // acceptor:  connID → target
	nextConnID uint32                 // initiator: atomic.AddUint32 分配
}

func (t *tunnelAdapter) addIn(n uint64)  { atomic.AddUint64(&t.statsIn, n) }
func (t *tunnelAdapter) addOut(n uint64) { atomic.AddUint64(&t.statsOut, n) }

// stop signals the tunnel to shut down by closing its done channel and
// the local listener (if any). It is idempotent.
func (t *tunnelAdapter) stop() {
	select {
	case <-t.done:
	default:
		close(t.done)
	}
	t.lnMu.Lock()
	if t.ln != nil {
		t.ln.Close()
		t.ln = nil
	}
	t.lnMu.Unlock()
	// 关闭所有本地连接（initiator conns）和 target 连接（acceptor targets），
	// 让对应 goroutine 因 Read/Write 错误退出，避免泄漏（H1）。
	t.connMu.Lock()
	for _, cb := range t.conns {
		cb.local.Close()
	}
	for _, target := range t.targets {
		target.Close()
	}
	t.connMu.Unlock()
}
