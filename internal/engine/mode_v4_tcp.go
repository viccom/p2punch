package engine

import (
	"context"
	"errors"
	"fmt"

	"p2punch/internal/crypto"
	"p2punch/internal/easyp2p"
	"p2punch/internal/session"
	"p2punch/internal/transport"
)

// ModeV4TCP: IPv4 TCP hole punch (port offset +100, 600-port birthday paradox,
// 800 workers, SO_REUSEADDR simultaneous open). Lower success than v4-udp on
// Windows (no SO_REUSEPORT), kept as a secondary mode.
func ModeV4TCP(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	info, err := easyp2p.Easy_P2P_MP(ctx, "tcp4", "", deps.Room, false, nil, logWriter(deps), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("v4-tcp punch: %w", err)
	}
	if len(info.Conns) == 0 {
		return nil, nil, errors.New("v4-tcp: no conn returned")
	}
	tcpConn := unwrapTCP(info.Conns[0])
	if tcpConn == nil {
		return nil, nil, errors.New("v4-tcp: punched conn is not TCP")
	}
	transport.TuneTCPConn(tcpConn)
	return &session.Outcome{
		TCPConn:   tcpConn,
		Transport: "tcp",
		IsServer:  !info.IsClient,
		Local:     tcpConn.LocalAddr(),
		Remote:    tcpConn.RemoteAddr(),
	}, &info.SharedKey, nil
}
