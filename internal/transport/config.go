// Package transport provides QUIC and TCP transport configuration helpers.
package transport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptoRand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"log"
	"math/big"
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

// GenerateQUICTLS creates an ephemeral self-signed TLS config with h3 ALPN.
func GenerateQUICTLS() *tls.Config {
	key, err := ecdsa.GenerateKey(elliptic.P256(), cryptoRand.Reader)
	if err != nil {
		log.Printf("[tls] key generation failed: %v — using insecure fallback", err)
		// Fallback: generate insecurely (should never happen; entropy exhaustion is
		// a system-level failure that can't be recovered from at this layer)
		return nil
	}
	serial, err := cryptoRand.Int(cryptoRand.Reader, big.NewInt(1<<62))
	if err != nil {
		log.Printf("[tls] serial generation failed: %v", err)
		return nil
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "nattraversal"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	certDER, err := x509.CreateCertificate(cryptoRand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		log.Printf("[tls] certificate creation failed: %v", err)
		return nil
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{certDER},
			PrivateKey:  key,
		}},
		NextProtos:         []string{"h3", "nattraversal"},
		InsecureSkipVerify: true, // P2P: no PKI; authenticity relies on TOFU / out-of-band verification
		MinVersion:         tls.VersionTLS13,
	}
}

// TuneQUIC returns a QUIC config with tuned flow-control windows.
//
// Default window (~512 KB) limits throughput to ~3.83 Mbps. These values are
// empirically tuned for high-speed links. Do not change back to defaults.
func TuneQUIC() *quic.Config {
	return &quic.Config{
		MaxIdleTimeout:                 60 * time.Second,
		KeepAlivePeriod:                15 * time.Second,
		InitialStreamReceiveWindow:     20 * 1024 * 1024,
		MaxStreamReceiveWindow:         40 * 1024 * 1024,
		InitialConnectionReceiveWindow: 30 * 1024 * 1024,
		MaxConnectionReceiveWindow:     60 * 1024 * 1024,
	}
}

// TuneUDPBuffers increases UDP socket buffer to 16 MB.
//
// Windows default is only 64 KB, far below BDP (~6 MB for 1 Gbps × 50 ms RTT).
// 16 MB exceeds BDP, preventing kernel drops during high-speed QUIC transfers.
func TuneUDPBuffers(c *net.UDPConn) {
	c.SetReadBuffer(16 * 1024 * 1024)
	c.SetWriteBuffer(16 * 1024 * 1024)
}

// ClearUDPDeadlines removes any residual read/write deadlines on the socket.
//
// Critical invariant: hole-punch phase sets 1s ReadDeadline; QUIC takeover
// must clear it first or QUIC reads will time out immediately.
func ClearUDPDeadlines(c *net.UDPConn) {
	c.SetReadDeadline(time.Time{})
	c.SetWriteDeadline(time.Time{})
}

// TuneTCPConn tunes a TCP connection: 4 MB send/recv buffer + NoDelay.
//
// Windows default SO_SNDBUF/SO_RCVBUF ≈ 8 KB, far below BDP (~6 MB),
// causing sender to stall waiting for ACK. 4 MB is enough for gigabit links.
func TuneTCPConn(c *net.TCPConn) {
	if err := c.SetWriteBuffer(4 * 1024 * 1024); err != nil {
		log.Printf("[tcp] set write buffer: %v (using OS default)", err)
	}
	if err := c.SetReadBuffer(4 * 1024 * 1024); err != nil {
		log.Printf("[tcp] set read buffer: %v (using OS default)", err)
	}
	if err := c.SetNoDelay(true); err != nil {
		log.Printf("[tcp] set nodelay: %v", err)
	}
}
