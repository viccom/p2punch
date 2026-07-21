package engine

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/quic-go/quic-go"

	"p2punch/internal/crypto"
	"p2punch/internal/easyp2p"
	"p2punch/internal/netutil"
	"p2punch/internal/session"
	"p2punch/internal/transport"
)

// ModeV6QUIC: IPv6 direct over UDP6 + QUIC. Fallback when tcp-v6 is unusable.
//
// Uses a BIDIRECTIONAL probe (same rationale as tcp-v6): IPv6 routing is
// frequently asymmetric (A→B reachable but B→A not). Both peers listen+accept
// AND dial; first successful connection wins. In the asymmetric case only one
// direction succeeds, so both peers' race independently settles on the same
// (only) connection — naturally paired.
func ModeV6QUIC(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	guas := discoverGlobalIPv6Addrs()
	log.Printf("[v6-quic] local GUAs (%d): %v", len(guas), guas)
	if len(guas) == 0 {
		return nil, nil, errors.New("v6-quic: no global unicast IPv6 address")
	}

	udpConn, err := net.ListenUDP("udp6", &net.UDPAddr{Port: deps.ListenPort})
	if err != nil {
		return nil, nil, fmt.Errorf("v6-quic udp6 listen: %w", err)
	}
	transport.ClearUDPDeadlines(udpConn)
	transport.TuneUDPBuffers(udpConn)
	port := udpConn.LocalAddr().(*net.UDPAddr).Port
	localAddrs := make([]string, 0, len(guas))
	for _, gua := range guas {
		localAddrs = append(localAddrs, net.JoinHostPort(gua, fmt.Sprint(port)))
	}
	log.Printf("[v6-quic] UDP6 socket %s, advertising %v", udpConn.LocalAddr(), localAddrs)

	myKey, err := crypto.GenerateECDHEKey()
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6-quic ecdhe: %w", err)
	}

	local := &easyp2p.IPv6DirectPayload{
		Addrs:  localAddrs,
		PubKey: base64.StdEncoding.EncodeToString(myKey.PublicKeyBytes()),
	}
	log.Printf("[v6-quic] exchanging addresses over MQTT (room=%s)...", deps.Room)
	remote, err := easyp2p.ExchangeIPv6Address(ctx, deps.Room, local, 60*time.Second, logWriter(deps))
	if err != nil {
		udpConn.Close()
		return nil, nil, err
	}
	log.Printf("[v6-quic] peer GUAs (%d): %v", len(remote.Addrs), remote.Addrs)

	peerPubBytes, err := base64.StdEncoding.DecodeString(remote.PubKey)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6-quic peer pubkey decode: %w", err)
	}
	peerPub, err := crypto.FromPublicKeyBytes(peerPubBytes)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6-quic peer pubkey parse: %w", err)
	}
	sharedKey, err := myKey.DeriveSharedKey(peerPub)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6-quic ecdh: %w", err)
	}

	peerAddrs := make([]*net.UDPAddr, 0, len(remote.Addrs))
	for _, a := range remote.Addrs {
		if ua, e := net.ResolveUDPAddr("udp6", a); e == nil {
			peerAddrs = append(peerAddrs, ua)
		}
	}
	if len(peerAddrs) == 0 {
		udpConn.Close()
		return nil, nil, errors.New("v6-quic: no valid peer IPv6 address")
	}

	log.Printf("[v6-quic] bidirectional probe: accept + dial %d addr(s), timeout 15s", len(peerAddrs))
	quicConn, via, err := quicProbeV6Bidirectional(udpConn, peerAddrs, 15*time.Second)
	if err != nil {
		udpConn.Close()
		log.Printf("[v6-quic] ✗ failed: %v", err)
		return nil, nil, fmt.Errorf("v6-quic: %w", err)
	}
	log.Printf("[v6-quic] ✓ connected via %s", via)

	// isServer for QUIC main-stream coordination (OpenStream vs AcceptStream).
	isServer := strings.Join(sortedCopy(localAddrs), ",") < strings.Join(sortedCopy(remote.Addrs), ",")

	return &session.Outcome{
		QuicConn:  quicConn,
		UDPConn:   udpConn,
		Transport: "quic",
		IsServer:  isServer,
		Local:     udpConn.LocalAddr(),
		Remote:    peerAddrs[0],
	}, sharedKey, nil
}

func discoverGlobalIPv6Addrs() []string {
	var out []string
	for _, la := range netutil.DiscoverAllLocalAddrs() {
		// IsGlobalUnicast() returns true for ULA (fc00::/7) — exclude IsPrivate().
		if la.IsIPv6 && la.IP.IsGlobalUnicast() && !la.IP.IsPrivate() {
			out = append(out, la.IP.String())
		}
	}
	return out
}

func sortedCopy(s []string) []string {
	cp := append([]string(nil), s...)
	sort.Strings(cp)
	return cp
}

// quicProbeV6Bidirectional runs accept (peer→me) and dial (me→peer) concurrently
// over ONE shared quic.Transport; first successful connection wins.
func quicProbeV6Bidirectional(udpConn *net.UDPConn, peerAddrs []*net.UDPAddr, timeout time.Duration) (*quic.Conn, string, error) {
	tlsConf := transport.GenerateQUICTLS()
	quicCfg := transport.TuneQUIC()
	tr := &quic.Transport{Conn: udpConn}
	ln, err := tr.Listen(tlsConf, quicCfg)
	if err != nil {
		tr.Close()
		return nil, "", fmt.Errorf("listen: %w", err)
	}

	type res struct {
		conn *quic.Conn
		via  string
	}
	ch := make(chan res, 2)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		c, e := ln.Accept(ctx)
		if e != nil {
			ch <- res{nil, "accept: " + e.Error()}
			return
		}
		ch <- res{c, "accept (peer→me)"}
	}()
	go func() {
		c, e := quicDialRaceSharedTR(tr, tlsConf, quicCfg, peerAddrs, timeout)
		if e != nil {
			ch <- res{nil, "dial: " + e.Error()}
			return
		}
		ch <- res{c, "dial (me→peer)"}
	}()

	var winner *quic.Conn
	var via string
	var errs []string
	for i := 0; i < 2; i++ {
		r := <-ch
		if r.conn != nil {
			if winner == nil {
				winner = r.conn
				via = r.via
			} else {
				r.conn.CloseWithError(0, "")
			}
		} else {
			errs = append(errs, r.via)
		}
	}
	ln.Close()
	if winner != nil {
		return winner, via, nil
	}
	return nil, "", fmt.Errorf("both directions failed: %s", strings.Join(errs, "; "))
}

// quicDialRaceSharedTR concurrently dials each peer via the shared Transport.
func quicDialRaceSharedTR(tr *quic.Transport, tlsConf *tls.Config, quicCfg *quic.Config, peerAddrs []*net.UDPAddr, timeout time.Duration) (*quic.Conn, error) {
	if len(peerAddrs) == 0 {
		return nil, errors.New("no peer addrs")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	type res struct {
		conn *quic.Conn
		err  error
	}
	ch := make(chan res, len(peerAddrs))
	for _, peer := range peerAddrs {
		go func(p *net.UDPAddr) {
			c, e := tr.Dial(ctx, p, tlsConf, quicCfg)
			ch <- res{c, e}
		}(peer)
	}
	var firstConn *quic.Conn
	var errs []string
	for i := 0; i < len(peerAddrs); i++ {
		r := <-ch
		if r.err == nil {
			if firstConn == nil {
				firstConn = r.conn
			} else {
				r.conn.CloseWithError(0, "")
			}
		} else {
			errs = append(errs, r.err.Error())
		}
	}
	if firstConn != nil {
		return firstConn, nil
	}
	return nil, fmt.Errorf("all dials failed: %s", strings.Join(errs, "; "))
}
