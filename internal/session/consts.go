package session

import (
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

// Time constants for session heartbeat and read timeouts.
const (
	HeartbeatFreq    = 10 * time.Second
	ReadTimeout      = 35 * time.Second
	RelayReadTimeout = 120 * time.Second // p2punch 无 relay；保留供 session_tcp 分支（恒用 ReadTimeout）
)

// Outcome is what a successful connection mode produces; the session layer
// wraps it into a Session. Mirrors the relevant fields of a connection result
// (signal-client dropped — p2punch has no signal server).
type Outcome struct {
	TCPConn   *net.TCPConn
	QuicConn  *quic.Conn
	UDPConn   *net.UDPConn // underlying socket QUIC wrapped; closed in Session.Close
	Transport string       // "quic" | "tcp"
	IsServer  bool
	IsRelay   bool // always false in p2punch (no relay); kept for session_tcp parity
	Local     net.Addr
	Remote    net.Addr
}
