package engine

import (
	"context"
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

// ModeV6: IPv6 direct connection (no NAT) → QUIC over udp6.
//
// IPv6 has no NAT: the local GUA is globally reachable, so no STUN/hole-punch.
// Flow:
//  1. Enumerate all local GUAs (exclude link-local/loopback/ULA)
//  2. Bind UDP6 socket on [::] (kernel picks source GUA per route)
//  3. ECDHE keypair → MQTT-exchange GUAs+port+pubkey with peer
//  4. Derive PFS shared key
//  5. Bidirectional QUIC race: BOTH peers listen (accept incoming) AND dial
//     every peer GUA — first connection wins. No fragile one-way role:
//     if one direction is firewalled but the other is reachable, still connects.
//  6. Deterministic isServer (lexicographic) only for main-stream coordination.
func ModeV6(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	guas := discoverGlobalIPv6Addrs()
	log.Printf("[v6] local GUAs (%d): %v", len(guas), guas)
	if len(guas) == 0 {
		return nil, nil, errors.New("v6: no global unicast IPv6 address on this host")
	}

	udpConn, err := net.ListenUDP("udp6", &net.UDPAddr{Port: deps.ListenPort})
	if err != nil {
		return nil, nil, fmt.Errorf("v6 udp6 listen: %w", err)
	}
	transport.ClearUDPDeadlines(udpConn)
	transport.TuneUDPBuffers(udpConn)
	port := udpConn.LocalAddr().(*net.UDPAddr).Port
	localAddrs := make([]string, 0, len(guas))
	for _, gua := range guas {
		localAddrs = append(localAddrs, net.JoinHostPort(gua, fmt.Sprint(port)))
	}
	log.Printf("[v6] UDP6 socket bound %s, advertising %v", udpConn.LocalAddr(), localAddrs)

	myKey, err := crypto.GenerateECDHEKey()
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6 ecdhe: %w", err)
	}

	local := &easyp2p.IPv6DirectPayload{
		Addrs:  localAddrs,
		PubKey: base64.StdEncoding.EncodeToString(myKey.PublicKeyBytes()),
	}
	log.Printf("[v6] exchanging addresses over MQTT (room=%s)...", deps.Room)
	remote, err := easyp2p.ExchangeIPv6Address(ctx, deps.Room, local, 60*time.Second, logWriter(deps))
	if err != nil {
		udpConn.Close()
		return nil, nil, err
	}
	log.Printf("[v6] peer GUAs (%d): %v", len(remote.Addrs), remote.Addrs)

	peerPubBytes, err := base64.StdEncoding.DecodeString(remote.PubKey)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6 peer pubkey decode: %w", err)
	}
	peerPub, err := crypto.FromPublicKeyBytes(peerPubBytes)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6 peer pubkey parse: %w", err)
	}
	sharedKey, err := myKey.DeriveSharedKey(peerPub)
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6 ecdh: %w", err)
	}

	peerAddrs := make([]*net.UDPAddr, 0, len(remote.Addrs))
	for _, a := range remote.Addrs {
		if udp, e := net.ResolveUDPAddr("udp6", a); e == nil {
			peerAddrs = append(peerAddrs, udp)
		}
	}
	if len(peerAddrs) == 0 {
		udpConn.Close()
		return nil, nil, errors.New("v6: no valid peer IPv6 address")
	}

	log.Printf("[v6] bidirectional QUIC race: listen + dial %d peer addr(s), timeout 15s", len(peerAddrs))
	quicConn, via, err := quicConnectV6Race(udpConn, peerAddrs, 15*time.Second)
	if err != nil {
		udpConn.Close()
		log.Printf("[v6] ✗ race failed: %v", err)
		return nil, nil, fmt.Errorf("v6 quic: %w", err)
	}
	log.Printf("[v6] ✓ connected via %s", via)

	// Deterministic role ONLY for main-stream coordination (who OpenStream vs
	// AcceptStream on the established conn). The conn itself is bidirectional-raced.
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

// discoverGlobalIPv6Addrs returns all globally-routable IPv6 addresses (GUAs),
// excluding link-local (fe80::), loopback (::1), and ULA (fc00::/7).
func discoverGlobalIPv6Addrs() []string {
	var out []string
	for _, la := range netutil.DiscoverAllLocalAddrs() {
		if la.IsIPv6 && la.IP.IsGlobalUnicast() {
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

// quicConnectV6Race does a BIDIRECTIONAL race over one udp6 socket:
//   - listens + Accepts incoming (peer dials us)
//   - concurrently dials every peer GUA (we dial peer)
//
// First successful connection wins. Robust against asymmetric firewalling:
// if A→B is blocked but B→A is reachable (or vice versa), still connects.
// The caller computes a separate deterministic role only for main-stream
// Open/Accept coordination.
func quicConnectV6Race(udpConn *net.UDPConn, peerAddrs []*net.UDPAddr, timeout time.Duration) (*quic.Conn, string, error) {
	if len(peerAddrs) == 0 {
		return nil, "", errors.New("no peer addrs")
	}
	tlsConf := transport.GenerateQUICTLS()
	quicCfg := transport.TuneQUIC()
	tr := &quic.Transport{Conn: udpConn}
	ln, err := tr.Listen(tlsConf, quicCfg)
	if err != nil {
		tr.Close()
		return nil, "", fmt.Errorf("listen: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	type res struct {
		conn *quic.Conn
		via  string
		err  error
	}
	acceptCh := make(chan res, 1)
	dialCh := make(chan res, len(peerAddrs))

	// Inbound: peer dials us.
	go func() {
		c, e := ln.Accept(ctx)
		acceptCh <- res{c, "accept-incoming", e}
	}()
	// Outbound: we dial each peer GUA.
	for _, peer := range peerAddrs {
		go func(p *net.UDPAddr) {
			c, e := tr.Dial(ctx, p, tlsConf, quicCfg)
			dialCh <- res{c, "dial " + p.String(), e}
		}(peer)
	}

	total := 1 + len(peerAddrs)
	var errs []string
	for received := 0; received < total; received++ {
		select {
		case r := <-acceptCh:
			if r.err == nil {
				ln.Close()
				return r.conn, r.via, nil
			}
			errs = append(errs, "accept: "+r.err.Error())
		case r := <-dialCh:
			if r.err == nil {
				ln.Close()
				return r.conn, r.via, nil
			}
			errs = append(errs, r.via+": "+r.err.Error())
		}
	}
	ln.Close()
	return nil, "", fmt.Errorf("all paths failed: %s", strings.Join(errs, "; "))
}
