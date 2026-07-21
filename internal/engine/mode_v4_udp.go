package engine

import (
	"context"
	"errors"
	"fmt"
	"net"

	"p2punch/internal/crypto"
	"p2punch/internal/easyp2p"
	"p2punch/internal/netx"
	"p2punch/internal/session"
	"p2punch/internal/transport"
)

// ModeV4QUIC: IPv4 UDP hole punch (NAT-aware, low-TTL/爬TTL, 600-port birthday
// paradox) → QUIC upgrade. p2punch's primary IPv4 NAT-traversal mode.
func ModeV4QUIC(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	info, err := easyp2p.Easy_P2P_MP(ctx, "udp4", "", deps.Room, false, nil, logWriter(deps), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("v4-quic punch: %w", err)
	}
	if len(info.Conns) == 0 {
		return nil, nil, errors.New("v4-quic: no conn returned")
	}
	rawConn := info.Conns[0]
	udpConn := unwrapUDP(rawConn)
	if udpConn == nil {
		return nil, nil, errors.New("v4-quic: punched conn is not UDP")
	}
	peerAddr := rawConn.RemoteAddr() // hole-punch peer (used by client dial)

	// gonc's hole-punch conn may be CONNECTED (net.DialUDP) — but quic-go's
	// Transport requires UNCONNECTED (it calls WriteToUDP, which fails on a
	// pre-connected socket: "use of WriteTo with pre-connected connection").
	// Rebind an unconnected socket on the SAME local port (SO_REUSEADDR; UDP
	// has no TIME_WAIT so rebind is instant — the NAT mapping survives the
	// sub-millisecond gap). This is the fix for the connected-conn bug.
	if udpConn.RemoteAddr() != nil {
		localAddr := udpConn.LocalAddr().(*net.UDPAddr)
		udpConn.Close()
		lc := net.ListenConfig{Control: netx.ControlUDP}
		pc, err := lc.ListenPacket(ctx, "udp4", localAddr.String())
		if err != nil {
			return nil, nil, fmt.Errorf("v4-quic rebind unconnected on %s: %w", localAddr, err)
		}
		udpConn = pc.(*net.UDPConn)
	}

	transport.ClearUDPDeadlines(udpConn)
	transport.TuneUDPBuffers(udpConn)
	isServer := !info.IsClient

	var dialAddr net.Addr
	if !isServer {
		dialAddr = peerAddr // client dials the hole-punch peer
	}
	quicConn, err := quicUpgrade(udpConn, dialAddr, isServer)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v4-quic quic: %w", err)
	}
	return &session.Outcome{
		QuicConn:  quicConn,
		UDPConn:   udpConn,
		Transport: "quic",
		IsServer:  isServer,
		Local:     udpConn.LocalAddr(),
		Remote:    peerAddr,
	}, &info.SharedKey, nil
}
