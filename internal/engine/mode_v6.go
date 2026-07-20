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

// ModeV6: IPv6 direct connection (no NAT) → QUIC over udp6.
func ModeV6(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	info, err := easyp2p.Easy_P2P_MP(ctx, "udp6", "", deps.Room, false, nil, logWriter(deps), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("v6 punch: %w", err)
	}
	if len(info.Conns) == 0 {
		return nil, nil, errors.New("v6: no conn returned")
	}
	udpConn := unwrapUDP(info.Conns[0])
	if udpConn == nil {
		return nil, nil, errors.New("v6: punched conn is not UDP")
	}
	transport.ClearUDPDeadlines(udpConn)
	transport.TuneUDPBuffers(udpConn)
	isServer := !info.IsClient
	quicConn, err := quicUpgrade(udpConn, info.Conns[0].RemoteAddr(), isServer)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6 quic: %w", err)
	}
	return &session.Outcome{
		QuicConn:  quicConn,
		UDPConn:   udpConn,
		Transport: "quic",
		IsServer:  isServer,
		Local:     udpConn.LocalAddr(),
		Remote:    info.Conns[0].RemoteAddr(),
	}, &info.SharedKey, nil
}
