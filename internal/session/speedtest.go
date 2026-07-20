package session

import (
	"errors"
	"fmt"
	"io"
	"log"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"p2punch/internal/netutil"
)

// SpeedtestActive is set true during speedtest to suppress heartbeat send logging.
var SpeedtestActive atomic.Bool

// SpeedtestResult holds the outcome of a speedtest run.
type SpeedtestResult struct {
	SizeMB  int
	Elapsed time.Duration
	Mbps    float64
}

// RunSpeedtestQUICResult runs a speedtest and returns the structured result.
// Blocks until complete.
func RunSpeedtestQUICResult(conn *quic.Conn, totalMB int) SpeedtestResult {
	SpeedtestActive.Store(true)
	defer SpeedtestActive.Store(false)

	const chunkSize = 524288 // 512 KB
	totalBytes := totalMB * 1024 * 1024

	st, err := conn.OpenStream()
	if err != nil {
		log.Printf("[SPEEDTEST] open stream: %v", err)
		return SpeedtestResult{SizeMB: totalMB}
	}
	defer st.Close()

	payload := make([]byte, chunkSize)
	for i := range payload {
		payload[i] = byte(i % 256)
	}

	start := time.Now()
	sent := 0
	for sent < totalBytes {
		n := chunkSize
		if sent+n > totalBytes {
			n = totalBytes - sent
		}
		if _, e := st.Write(payload[:n]); e != nil {
			log.Printf("[SPEEDTEST] write: %v", e)
			return SpeedtestResult{SizeMB: totalMB, Elapsed: time.Since(start)}
		}
		sent += n
	}
	st.Close()
	elapsed := time.Since(start)
	mbps := float64(sent) * 8 / elapsed.Seconds() / 1_000_000
	log.Printf("[SPEEDTEST] sent %d MB in %v = %.2f Mbps",
		sent/(1024*1024), elapsed.Round(time.Millisecond), mbps)
	return SpeedtestResult{SizeMB: totalMB, Elapsed: elapsed, Mbps: mbps}
}

// RunSpeedtestTCPResult runs a TCP speedtest and returns the structured result.
//
// Frame format: "SPEEDTEST:<bytes>\n<payload>"
// Receiver parses the header line then switches to raw-skip counting mode.
// Payload chunk is 512 KB (empirically tuned; reduces syscalls vs 32 KB default).
//
// 经 tcpWriter 并在整个传输期间持有 w.mu：speedtest 是裸字节流，与 tunnel 帧
// （header+data 两次 Write）不能交错，否则接收端 rawSkip 会把 tunnel 字节算进
// speedtest 计数导致数据腐败。持锁期间心跳/tunnel 写会等待——speedtest 本就是
// 独占带宽的短时测试，可接受。与 WriteFile 的"持锁整个文件"模式一致。
func RunSpeedtestTCPResult(w *tcpWriter, totalMB int) SpeedtestResult {
	totalBytes := totalMB * 1024 * 1024
	log.Printf("[SPEEDTEST] sending %d MB to peer...", totalMB)
	payload := make([]byte, 524288)
	for i := range payload {
		payload[i] = byte(i % 256)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	header := []byte(fmt.Sprintf("SPEEDTEST:%d\n", totalBytes))
	if _, err := w.conn.Write(header); err != nil {
		return SpeedtestResult{SizeMB: totalMB}
	}

	start := time.Now()
	sent := 0
	for sent < totalBytes {
		n := len(payload)
		if sent+n > totalBytes {
			n = totalBytes - sent
		}
		if _, err := w.conn.Write(payload[:n]); err != nil {
			return SpeedtestResult{SizeMB: totalMB, Elapsed: time.Since(start)}
		}
		sent += n
	}
	elapsed := time.Since(start)
	mbps := float64(sent) * 8 / elapsed.Seconds() / 1_000_000
	log.Printf("[SPEEDTEST] sent %d MB in %v = %.2f Mbps (TCP)",
		sent/(1024*1024), elapsed.Round(time.Millisecond), mbps)
	return SpeedtestResult{SizeMB: totalMB, Elapsed: elapsed, Mbps: mbps}
}

// HandleSpeedtestRX receives QUIC speedtest stream data and computes throughput.
//
// initial is the already-read 4-byte header (non-FileMagic → speedtest).
// Logs progress every 2s; prints final rate when stream closes.
// onComplete is invoked with the final result when the stream closes
// (may be nil for no callback).
func HandleSpeedtestRX(st *quic.Stream, initial []byte, onComplete func(SpeedtestResult)) {
	start := time.Now()
	received := int64(len(initial))
	buf := make([]byte, 65535)
	lastLog := time.Now()
	for {
		n, err := st.Read(buf)
		received += int64(n)
		if time.Since(lastLog) > 2*time.Second {
			log.Printf("[SPEEDTEST] rx %s (%.1f MB/s)",
				netutil.FormatSize(received),
				float64(received)/time.Since(start).Seconds()/(1<<20))
			lastLog = time.Now()
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.Printf("[SPEEDTEST] error: %v", err)
			}
			break
		}
	}
	if received <= int64(len(initial)) {
		return
	}
	elapsed := time.Since(start)
	mbps := float64(received) * 8 / elapsed.Seconds() / 1_000_000
	log.Printf("[SPEEDTEST] rx %s in %v = %.2f Mbps",
		netutil.FormatSize(received), elapsed.Round(time.Millisecond), mbps)
	if onComplete != nil {
		onComplete(SpeedtestResult{
			SizeMB:  int(received) / (1024 * 1024),
			Elapsed: elapsed,
			Mbps:    mbps,
		})
	}
}
