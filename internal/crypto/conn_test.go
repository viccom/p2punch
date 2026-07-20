package crypto

import (
	"bytes"
	"io"
	"net"
	"testing"
)

func TestEncryptedConn_RoundTrip(t *testing.T) {
	key, _ := DeriveKey("pw", "test")
	a, b := net.Pipe()
	ecA, err := NewEncryptedConn(a, key)
	if err != nil {
		t.Fatal(err)
	}
	ecB, err := NewEncryptedConn(b, key)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("hello p2punch over AES-256-GCM")
	go func() { _, _ = ecA.Write(msg) }()

	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(ecB, buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, msg) {
		t.Fatalf("got %q want %q", buf, msg)
	}
}

func TestEncryptedConn_LargePayload(t *testing.T) {
	key, _ := DeriveKey("pw", "test")
	a, b := net.Pipe()
	ecA, _ := NewEncryptedConn(a, key)
	ecB, _ := NewEncryptedConn(b, key)
	msg := make([]byte, 100000)
	for i := range msg {
		msg[i] = byte(i)
	}
	go func() { _, _ = ecA.Write(msg) }()
	got, err := io.ReadAll(io.LimitReader(ecB, int64(len(msg))))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatal("large payload mismatch")
	}
}

func TestEncryptedConn_WireDiffersFromPlaintext(t *testing.T) {
	key, _ := DeriveKey("pw", "test")
	a, b := net.Pipe()
	ecA, _ := NewEncryptedConn(a, key)
	msg := []byte("plaintext-secret")
	done := make(chan struct{})
	go func() { _, _ = ecA.Write(msg); close(done) }()
	// Wire frame for a 16B plaintext: 4B len + 12B nonce + 16B plaintext + 16B GCM tag = 48B.
	wire := make([]byte, 48)
	if _, err := io.ReadFull(b, wire); err != nil {
		t.Fatal(err)
	}
	<-done
	if bytes.Contains(wire, msg) {
		t.Fatal("plaintext leaked onto wire")
	}
}
