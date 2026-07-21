package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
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
// Unlike v4 modes (which use gonc's STUN-based hole punching), IPv6 has no
// NAT: the local GUA is globally reachable. So we exchange ALL local GUAs
// over MQTT and dial directly. gonc's Easy_P2P_MP fails for udp6 because its
// address discovery relies on STUN, and public STUN servers are IPv4-only —
// udp6 STUN dial fails, yielding "no common usable network types".
//
// Flow:
//  1. Enumerate all local GUAs (exclude link-local/loopback/ULA)
//  2. Bind one UDP6 socket on [::] (kernel picks source GUA when dialing)
//  3. ECDHE keypair → publish GUAs+port + pubkey over MQTT, receive peer's
//  4. Derive PFS shared key from peer's pubkey
//  5. Deterministic role (lexicographic, both sides agree)
//  6. server: quic listen+accept; client: race-dial every peer GUA, keep first
func ModeV6(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
	guas := discoverGlobalIPv6Addrs()
	if len(guas) == 0 {
		return nil, nil, errors.New("v6: no global unicast IPv6 address on this host")
	}

	// Bind UDP6 on [::] — listens on all IPv6 interfaces; the kernel selects
	// the source GUA per-route when the peer dials in / we dial out.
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

	// ECDHE keypair for PFS transport key.
	myKey, err := crypto.GenerateECDHEKey()
	if err != nil {
		udpConn.Close()
		return nil, nil, fmt.Errorf("v6 ecdhe: %w", err)
	}

	// MQTT exchange: publish all local GUAs + pubkey, receive peer's.
	local := &easyp2p.IPv6DirectPayload{
		Addrs:  localAddrs,
		PubKey: base64.StdEncoding.EncodeToString(myKey.PublicKeyBytes()),
	}
	remote, err := easyp2p.ExchangeIPv6Address(ctx, deps.Room, local, 60*time.Second, logWriter(deps))
	if err != nil {
		udpConn.Close()
		return nil, nil, err
	}

	// Derive shared key from peer's ECDHE pubkey.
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

	// Deterministic role: lexicographic comparison of sorted address lists
	// (both peers compute the same isServer — A<→B agree).
	isServer := strings.Join(sortedCopy(localAddrs), ",") < strings.Join(sortedCopy(remote.Addrs), ",")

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

	var quicConn *quic.Conn
	if isServer {
		quicConn, err = quicUpgrade(udpConn, nil, true) // listen + accept
	} else {
		quicConn, err = quicDialRaceV6(udpConn, peerAddrs, 12*time.Second)
	}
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
		Remote:    peerAddrs[0],
	}, sharedKey, nil
}

// discoverGlobalIPv6Addrs returns all globally-routable IPv6 addresses (GUAs)
// on this host — excludes link-local (fe80::), loopback (::1), and ULA
// (fc00::/7, private, not reachable cross-network).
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

// quicDialRaceV6 concurrently dials each peer GUA over the shared udp6 socket
// and returns the first successful connection, closing the losers. Used by the
// IPv6 client side to handle multi-GUA peers (stable + privacy/temp + multi-NIC).
func quicDialRaceV6(udpConn *net.UDPConn, peerAddrs []*net.UDPAddr, timeout time.Duration) (*quic.Conn, error) {
	if len(peerAddrs) == 0 {
		return nil, errors.New("no peer addrs")
	}
	tlsConf := transport.GenerateQUICTLS()
	quicCfg := transport.TuneQUIC()
	tr := &quic.Transport{Conn: udpConn}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	type res struct {
		conn *quic.Conn
		err  error
	}
	ch := make(chan res, len(peerAddrs))
	for _, peer := range peerAddrs {
		go func(p *net.UDPAddr) {
			conn, err := tr.Dial(ctx, p, tlsConf, quicCfg)
			ch <- res{conn, err}
		}(peer)
	}

	var firstConn *quic.Conn
	var lastErr error
	for i := 0; i < len(peerAddrs); i++ {
		r := <-ch
		if r.err == nil {
			if firstConn == nil {
				firstConn = r.conn
			} else {
				r.conn.CloseWithError(0, "")
			}
		} else {
			lastErr = r.err
		}
	}
	if firstConn != nil {
		return firstConn, nil
	}
	return nil, lastErr
}
