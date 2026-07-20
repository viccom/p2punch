package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	cryptoRand "crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// MaxPayloadSize caps a single encrypted frame's plaintext to 1 MiB.
const MaxPayloadSize = 1 << 20

// NewEncryptedConn wraps conn with AES-256-GCM encryption using key.
//
// Wire format per Write:
//
//	[4B plaintext length (big-endian uint32)]
//	[12B random nonce]
//	[16B GCM tag || ciphertext (len = plaintextLen)]
//
// Total overhead per frame: 32 bytes. Satisfies net.Conn.
func NewEncryptedConn(conn net.Conn, key *[KeyLen]byte) (net.Conn, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("crypto: aes: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("crypto: gcm: %w", err)
	}
	return &encryptedConn{conn: conn, aead: aead}, nil
}

type encryptedConn struct {
	conn     net.Conn
	aead     cipher.AEAD
	rdMu     sync.Mutex
	wrMu     sync.Mutex
	plainBuf []byte
}

func (e *encryptedConn) Read(b []byte) (int, error) {
	e.rdMu.Lock()
	defer e.rdMu.Unlock()

	if len(e.plainBuf) > 0 {
		n := copy(b, e.plainBuf)
		e.plainBuf = e.plainBuf[n:]
		return n, nil
	}

	var lenBuf [4]byte
	if _, err := io.ReadFull(e.conn, lenBuf[:]); err != nil {
		return 0, err
	}
	payloadLen := binary.BigEndian.Uint32(lenBuf[:])
	if payloadLen < 28 || payloadLen > MaxPayloadSize+28 {
		return 0, fmt.Errorf("crypto: bad payload length %d", payloadLen)
	}
	frame := make([]byte, payloadLen)
	if _, err := io.ReadFull(e.conn, frame); err != nil {
		return 0, err
	}
	nonce := frame[:12]
	ciphertext := frame[12:]
	plaintext, err := e.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return 0, fmt.Errorf("crypto: decrypt: %w", err)
	}
	e.plainBuf = plaintext
	n := copy(b, e.plainBuf)
	e.plainBuf = e.plainBuf[n:]
	return n, nil
}

func (e *encryptedConn) Write(b []byte) (int, error) {
	e.wrMu.Lock()
	defer e.wrMu.Unlock()

	nonce := make([]byte, 12)
	if _, err := cryptoRand.Read(nonce); err != nil {
		return 0, fmt.Errorf("crypto: random: %w", err)
	}
	ciphertext := e.aead.Seal(nil, nonce, b, nil)
	payloadLen := uint32(12 + len(ciphertext))
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], payloadLen)

	wire := make([]byte, 0, 4+12+len(ciphertext))
	wire = append(wire, hdr[:]...)
	wire = append(wire, nonce...)
	wire = append(wire, ciphertext...)
	if _, err := e.conn.Write(wire); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (e *encryptedConn) Close() error              { return e.conn.Close() }
func (e *encryptedConn) LocalAddr() net.Addr       { return e.conn.LocalAddr() }
func (e *encryptedConn) RemoteAddr() net.Addr      { return e.conn.RemoteAddr() }
func (e *encryptedConn) SetDeadline(t time.Time) error      { return e.conn.SetDeadline(t) }
func (e *encryptedConn) SetReadDeadline(t time.Time) error  { return e.conn.SetReadDeadline(t) }
func (e *encryptedConn) SetWriteDeadline(t time.Time) error { return e.conn.SetWriteDeadline(t) }
