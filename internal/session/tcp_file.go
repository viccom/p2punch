package session

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"p2punch/internal/netutil"
)

// TCP file transfer protocol:
//
// Sender writes: "FILE:<nameLen>:<fileSize>\n" + raw fileName + raw file content.
// Receiver detects "FILE:" prefix, switches to raw mode for the specified
// byte counts, then returns to line-based text mode.

// sendFileRaw writes a file to conn using the FILE protocol. The caller
// must hold any required write lock (e.g. tcpWriter.mu) — this function
// does no synchronisation.
func sendFileRaw(conn net.Conn, path string) (FileTransferResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return FileTransferResult{}, fmt.Errorf("open: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return FileTransferResult{}, fmt.Errorf("stat: %w", err)
	}
	fileName := filepath.Base(path)
	fileSize := fi.Size()

	// Write header line
	header := fmt.Sprintf("FILE:%d:%d\n", len(fileName), fileSize)
	if _, err := conn.Write([]byte(header)); err != nil {
		return FileTransferResult{}, fmt.Errorf("write header: %w", err)
	}
	// Write raw filename
	if _, err := conn.Write([]byte(fileName)); err != nil {
		return FileTransferResult{}, fmt.Errorf("write filename: %w", err)
	}

	// Write file content
	start := time.Now()
	written, err := io.Copy(conn, f)
	if err != nil {
		return FileTransferResult{}, fmt.Errorf("copy: %w", err)
	}

	elapsed := time.Since(start)
	mbps := float64(written) * 8 / elapsed.Seconds() / 1_000_000
	log.Printf("[SEND] %s sent via TCP: %s in %v = %.2f Mbps",
		fileName, netutil.FormatSize(written), elapsed.Round(time.Millisecond), mbps)
	return FileTransferResult{FileName: fileName, Path: absPath(path), Size: written, Elapsed: elapsed, Mbps: mbps}, nil
}

// ---- TCP receive state machine ----

type tcpFileRX struct {
	nameLen  int
	fileSize int64
	fileName string
	received int64
	file     *os.File

	hdrBuf  []byte
	hdrNeed int

	// OnComplete is called when a file transfer finishes successfully;
	// savePath is the absolute on-disk path of the saved file.
	OnComplete func(fileName, savePath string, size int64, elapsed time.Duration)
	startTime  time.Time
}

// feedLine processes a text line received on the TCP connection.
// Returns true if the line was consumed as a FILE header.
func (rx *tcpFileRX) feedLine(line string) (consumed bool, err error) {
	if !strings.HasPrefix(line, "FILE:") {
		return false, nil
	}
	rest := strings.TrimPrefix(line, "FILE:")
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 {
		return true, fmt.Errorf("bad FILE header: %q", line)
	}
	nameLen, err := strconv.Atoi(parts[0])
	if err != nil || nameLen < 0 || nameLen > 255 {
		return true, fmt.Errorf("bad FILE nameLen: %q", parts[0])
	}
	fileSize, err := strconv.ParseInt(parts[1], 10, 64)
	// Enforce the shared receive cap (MaxFileSize); a larger TCP cap invites
	// OOM from a hostile peer.
	if err != nil || fileSize < 0 || fileSize > MaxFileSize {
		return true, fmt.Errorf("bad FILE fileSize: %q", parts[1])
	}
	rx.nameLen = nameLen
	rx.fileSize = fileSize
	rx.received = 0
	rx.startTime = time.Now()
	rx.hdrBuf = make([]byte, nameLen)
	rx.hdrNeed = nameLen
	return true, nil
}

// feedRaw feeds raw bytes for the file name and content.
// Returns true when the file is complete.
func (rx *tcpFileRX) feedRaw(buf []byte) (done bool, err error) {
	// Phase 1: read file name
	if rx.hdrNeed > 0 {
		n := len(buf)
		if n > rx.hdrNeed {
			n = rx.hdrNeed
		}
		copy(rx.hdrBuf[rx.nameLen-rx.hdrNeed:], buf[:n])
		rx.hdrNeed -= n
		buf = buf[n:]
		if rx.hdrNeed > 0 {
			return false, nil
		}
		rx.fileName = string(rx.hdrBuf)
		rx.fileName = filepath.Base(rx.fileName)
		if strings.ContainsAny(rx.fileName, "/\\") {
			return true, fmt.Errorf("suspicious file name: %q", rx.fileName)
		}
		if isWindowsReservedName(rx.fileName) {
			return true, fmt.Errorf("reserved device name: %q", rx.fileName)
		}
		rx.file, err = os.Create(rx.fileName)
		if err != nil {
			return true, fmt.Errorf("create %s: %w", rx.fileName, err)
		}
		log.Printf("[RECV] incoming via TCP: %s (%s)...", rx.fileName, netutil.FormatSize(rx.fileSize))
	}

	// Phase 2: read file content
	if len(buf) > 0 {
		n, wErr := rx.file.Write(buf)
		rx.received += int64(n)
		if wErr != nil {
			rx.file.Close()
			os.Remove(rx.fileName)
			return true, fmt.Errorf("write: %w", wErr)
		}
	}

	if rx.received >= rx.fileSize {
		rx.file.Close()
		elapsed := time.Since(rx.startTime)
		log.Printf("[RECV] %s saved via TCP: %s in %v (%.1f Mbps)",
			rx.fileName, netutil.FormatSize(rx.received), elapsed.Round(time.Millisecond),
			float64(rx.received)*8/elapsed.Seconds()/1_000_000)
		if rx.OnComplete != nil {
			rx.OnComplete(rx.fileName, absPath(rx.fileName), rx.received, elapsed)
		}
		rx.reset()
		return true, nil
	}
	return false, nil
}

func (rx *tcpFileRX) active() bool { return rx.hdrNeed > 0 || rx.file != nil }

func (rx *tcpFileRX) reset() {
	if rx.file != nil {
		rx.file.Close()
	}
	rx.file = nil
	rx.hdrNeed = 0
	rx.hdrBuf = nil
	rx.nameLen = 0
	rx.fileSize = 0
	rx.received = 0
	rx.fileName = ""
}

// ProcessTCPRaw handles raw bytes from the TCP connection for file transfer.
// If a file transfer is active, it feeds the bytes to the file receiver.
// Returns the number of bytes consumed (the rest should be processed as lines).
func (rx *tcpFileRX) ProcessTCPRaw(buf []byte) (consumed int) {
	if !rx.active() {
		return 0
	}
	remaining := rx.fileSize - rx.received
	need := int(remaining)
	if rx.hdrNeed > 0 {
		need = rx.hdrNeed
	}
	if len(buf) < need {
		need = len(buf)
	}
	done, err := rx.feedRaw(buf[:need])
	if err != nil {
		log.Printf("[tcp] file rx error: %v", err)
		rx.reset()
	}
	if done {
		rx.reset()
	}
	return need
}
