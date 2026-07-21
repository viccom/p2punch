package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"

	"p2punch/internal/crypto"
	"p2punch/internal/easyp2p"
	"p2punch/internal/netx"
	"p2punch/internal/session"
	"p2punch/internal/transport"
)

// ModeV4QUIC: IPv4 UDP hole punch (NAT-aware) → QUIC upgrade.
func ModeV4QUIC(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	info, err := easyp2p.Easy_P2P_MP(ctx, "udp4", "", deps.Room, false, nil, logWriter(deps), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("quic-v4 punch: %w", err)
	}
	if len(info.Conns) == 0 {
		return nil, nil, errors.New("quic-v4: no conn returned")
	}
	rawConn := info.Conns[0]
	log.Printf("[quic-v4] punched conn: type=%T remote=%v local=%v",
		rawConn, rawConn.RemoteAddr(), rawConn.LocalAddr())

	udpConn := unwrapUDP(rawConn)
	if udpConn == nil {
		return nil, nil, errors.New("quic-v4: punched conn is not UDP")
	}
	log.Printf("[quic-v4] unwrapUDP: type=%T remote=%v local=%v connected=%v",
		udpConn, udpConn.RemoteAddr(), udpConn.LocalAddr(), udpConn.RemoteAddr() != nil)

	peerAddr := rawConn.RemoteAddr()

	// gonc's hole-punch conn may be CONNECTED (net.DialUDP); quic-go's Transport
	// requires UNCONNECTED (WriteToUDP). Rebind unconnected on the same port.
	if udpConn.RemoteAddr() != nil {
		localAddr := udpConn.LocalAddr().(*net.UDPAddr)
		log.Printf("[quic-v4] connected → rebind unconnected on %s (SO_REUSEADDR)", localAddr)
		udpConn.Close()
		lc := net.ListenConfig{Control: netx.ControlUDP}
		pc, err := lc.ListenPacket(ctx, "udp4", localAddr.String())
		if err != nil {
			return nil, nil, fmt.Errorf("quic-v4 rebind: %w", err)
		}
		udpConn = pc.(*net.UDPConn)
		log.Printf("[quic-v4] rebound: local=%v", udpConn.LocalAddr())
	}

	transport.ClearUDPDeadlines(udpConn)
	transport.TuneUDPBuffers(udpConn)
	isServer := !info.IsClient

	var dialAddr net.Addr
	if !isServer {
		dialAddr = peerAddr
	}
	log.Printf("[quic-v4] quicUpgrade: isServer=%v dialAddr=%v", isServer, dialAddr)

	quicConn, err := quicUpgrade(udpConn, dialAddr, isServer)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("quic-v4 quic: %w", err)
	}
	log.Printf("[quic-v4] ✓ connected via quic: %s ↔ %s", quicConn.LocalAddr(), quicConn.RemoteAddr())

	return &session.Outcome{
		QuicConn:  quicConn,
		UDPConn:   udpConn,
		Transport: "quic",
		IsServer:  isServer,
		Local:     udpConn.LocalAddr(),
		Remote:    peerAddr,
	}, &info.SharedKey, nil
}
