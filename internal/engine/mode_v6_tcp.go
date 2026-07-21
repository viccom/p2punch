package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"time"

	"p2punch/internal/crypto"
	"p2punch/internal/easyp2p"
	"p2punch/internal/session"
	"p2punch/internal/transport"
)

// ModeV6TCP: IPv6 direct connection over TCP6 (no NAT, no STUN, no hole-punch).
// The most reliable IPv6 path — plain TCP6 is verified end-to-end reachable.
//
// Uses a BIDIRECTIONAL probe: BOTH peers listen+accept AND dial each other,
// first successful connection wins. This is mandatory because IPv6 routing is
// frequently ASYMMETRIC (A→B reachable but B→A not, or vice versa — see
// NAT_P2P_PRACTICAL_GUIDE). A one-way role (server-only / client-only) fails
// whenever the chosen direction is the blocked one. Bidirectional covers both.
//
// Pairing: in the asymmetric case only ONE direction succeeds, so both peers'
// race independently settles on the same (only) connection — naturally paired.
// (Both-directions-reachable case is rare; if it ever mismatches we'd add a
// deterministic preference then.)
func ModeV6TCP(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	guas := discoverGlobalIPv6Addrs()
	log.Printf("[v6-tcp] local GUAs (%d): %v", len(guas), guas)
	if len(guas) == 0 {
		return nil, nil, errors.New("v6-tcp: no global unicast IPv6 address")
	}

	ln, err := net.Listen("tcp6", "[::]:0")
	if err != nil {
		return nil, nil, fmt.Errorf("v6-tcp listen: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	localAddrs := make([]string, 0, len(guas))
	for _, gua := range guas {
		localAddrs = append(localAddrs, net.JoinHostPort(gua, fmt.Sprint(port)))
	}
	log.Printf("[v6-tcp] listener %s, advertising %v", ln.Addr(), localAddrs)

	myKey, err := crypto.GenerateECDHEKey()
	if err != nil {
		ln.Close()
		return nil, nil, fmt.Errorf("v6-tcp ecdhe: %w", err)
	}

	local := &easyp2p.IPv6DirectPayload{
		Addrs:  localAddrs,
		PubKey: base64.StdEncoding.EncodeToString(myKey.PublicKeyBytes()),
	}
	log.Printf("[v6-tcp] exchanging addresses over MQTT (room=%s)...", deps.Room)
	remote, err := easyp2p.ExchangeIPv6Address(ctx, deps.Room, local, 60*time.Second, logWriter(deps))
	if err != nil {
		ln.Close()
		return nil, nil, err
	}
	log.Printf("[v6-tcp] peer GUAs (%d): %v", len(remote.Addrs), remote.Addrs)

	peerPubBytes, err := base64.StdEncoding.DecodeString(remote.PubKey)
	if err != nil {
		ln.Close()
		return nil, nil, fmt.Errorf("v6-tcp peer pubkey decode: %w", err)
	}
	peerPub, err := crypto.FromPublicKeyBytes(peerPubBytes)
	if err != nil {
		ln.Close()
		return nil, nil, fmt.Errorf("v6-tcp peer pubkey parse: %w", err)
	}
	sharedKey, err := myKey.DeriveSharedKey(peerPub)
	if err != nil {
		ln.Close()
		return nil, nil, fmt.Errorf("v6-tcp ecdh: %w", err)
	}

	peerAddrs := make([]*net.TCPAddr, 0, len(remote.Addrs))
	for _, a := range remote.Addrs {
		if ta, e := net.ResolveTCPAddr("tcp6", a); e == nil {
			peerAddrs = append(peerAddrs, ta)
		}
	}
	if len(peerAddrs) == 0 {
		ln.Close()
		return nil, nil, errors.New("v6-tcp: no valid peer IPv6 address")
	}

	log.Printf("[v6-tcp] bidirectional probe: accept + dial %d addr(s), timeout 15s", len(peerAddrs))
	tcpConn, via, err := tcpProbeV6Bidirectional(ln, peerAddrs, 15*time.Second)
	if err != nil {
		log.Printf("[v6-tcp] ✗ failed: %v", err)
		return nil, nil, fmt.Errorf("v6-tcp connect: %w", err)
	}
	transport.TuneTCPConn(tcpConn)
	log.Printf("[v6-tcp] ✓ connected via %s: %s ↔ %s", via, tcpConn.LocalAddr(), tcpConn.RemoteAddr())

	return &session.Outcome{
		TCPConn:   tcpConn,
		Transport: "tcp",
		Local:     tcpConn.LocalAddr(),
		Remote:    tcpConn.RemoteAddr(),
	}, sharedKey, nil
}

// tcpProbeV6Bidirectional runs accept (peer→me) and dial (me→peer) concurrently;
// first successful connection wins. Robust against asymmetric IPv6 routing.
func tcpProbeV6Bidirectional(ln net.Listener, peerAddrs []*net.TCPAddr, timeout time.Duration) (*net.TCPConn, string, error) {
	type res struct {
		conn *net.TCPConn
		via  string
	}
	ch := make(chan res, 2)

	go func() {
		c, err := tcpAcceptV6(ln, timeout)
		if err != nil {
			ch <- res{nil, "accept: " + err.Error()}
			return
		}
		ch <- res{c, "accept (peer→me)"}
	}()
	go func() {
		c, err := tcpDialRaceV6(peerAddrs, timeout)
		if err != nil {
			ch <- res{nil, "dial: " + err.Error()}
			return
		}
		ch <- res{c, "dial (me→peer)"}
	}()

	var winner *net.TCPConn
	var via string
	var errs []string
	for i := 0; i < 2; i++ {
		r := <-ch
		if r.conn != nil {
			if winner == nil {
				winner = r.conn
				via = r.via
			} else {
				r.conn.Close() // loser
			}
		} else {
			errs = append(errs, r.via)
		}
	}
	if winner != nil {
		return winner, via, nil
	}
	return nil, "", fmt.Errorf("both directions failed: %s", strings.Join(errs, "; "))
}

// tcpAcceptV6 accepts one incoming TCP6 connection within timeout.
func tcpAcceptV6(ln net.Listener, timeout time.Duration) (*net.TCPConn, error) {
	done := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		done <- c
	}()
	select {
	case c := <-done:
		ln.Close()
		if c == nil {
			return nil, errors.New("accept failed")
		}
		return c.(*net.TCPConn), nil
	case <-time.After(timeout):
		ln.Close()
		return nil, errors.New("accept timeout (peer did not dial)")
	}
}

// tcpDialRaceV6 concurrently dials each peer TCP6 address, returns the first
// successful connection (closing losers). Handles multi-GUA peers.
func tcpDialRaceV6(peerAddrs []*net.TCPAddr, timeout time.Duration) (*net.TCPConn, error) {
	if len(peerAddrs) == 0 {
		return nil, errors.New("no peer addrs")
	}
	type res struct {
		conn *net.TCPConn
		err  error
	}
	ch := make(chan res, len(peerAddrs))
	dialer := &net.Dialer{Timeout: timeout}
	for _, peer := range peerAddrs {
		go func(p *net.TCPAddr) {
			c, e := dialer.Dial("tcp6", p.String())
			if e == nil {
				ch <- res{c.(*net.TCPConn), nil}
			} else {
				ch <- res{nil, e}
			}
		}(peer)
	}
	var firstConn *net.TCPConn
	var errs []string
	for i := 0; i < len(peerAddrs); i++ {
		r := <-ch
		if r.err == nil {
			if firstConn == nil {
				firstConn = r.conn
			} else {
				r.conn.Close()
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
