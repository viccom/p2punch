package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/quic-go/quic-go"

	"p2punch/internal/netx"
	"p2punch/internal/transport"
)

// logWriter returns the progress-log writer passed to easyp2p calls.
func logWriter(deps Deps) io.Writer {
	if deps.Verbose {
		return os.Stderr
	}
	return io.Discard
}

// unwrapUDP extracts the underlying *net.UDPConn from a punched conn.
// gonc returns *netx.ConnFromPacketConn (embeds *net.UDPConn) for UDP
// hole-punch results, or a bare *net.UDPConn in some direct paths.
func unwrapUDP(c net.Conn) *net.UDPConn {
	switch v := c.(type) {
	case *net.UDPConn:
		return v
	case *netx.ConnFromPacketConn:
		if u, ok := v.PacketConn.(*net.UDPConn); ok {
			return u
		}
	}
	return nil
}

// unwrapTCP extracts a *net.TCPConn from a punched conn (TCP hole-punch / LAN).
func unwrapTCP(c net.Conn) *net.TCPConn {
	if t, ok := c.(*net.TCPConn); ok {
		return t
	}
	return nil
}

// quicUpgrade performs a QUIC handshake over an already-punched UDP socket.
// isServer listens + accepts; client dials peerAddr. Mirrors nattraversal
// engine.quicUpgrade (design doc §10: quic.Transport{Conn: udpConn}, not the
// legacy quic.Listen API).
func quicUpgrade(udpConn *net.UDPConn, peerAddr net.Addr, isServer bool) (*quic.Conn, error) {
	tlsConf := transport.GenerateQUICTLS()
	quicCfg := transport.TuneQUIC()
	tr := &quic.Transport{Conn: udpConn}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if isServer {
		ln, err := tr.Listen(tlsConf, quicCfg)
		if err != nil {
			tr.Close()
			return nil, fmt.Errorf("quic listen: %w", err)
		}
		conn, err := ln.Accept(ctx)
		if err != nil {
			ln.Close()
			tr.Close()
			return nil, fmt.Errorf("quic accept: %w", err)
		}
		return conn, nil
	}
	peerUDP, err := net.ResolveUDPAddr("udp", peerAddr.String())
	if err != nil {
		tr.Close()
		return nil, fmt.Errorf("resolve peer: %w", err)
	}
	conn, err := tr.Dial(ctx, peerUDP, tlsConf, quicCfg)
	if err != nil {
		tr.Close()
		return nil, fmt.Errorf("quic dial: %w", err)
	}
	return conn, nil
}
