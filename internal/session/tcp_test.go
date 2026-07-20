package session

import (
	"context"
	"net"
	"testing"
	"time"
)

// TestTCPSession_SendTextRoundTrip verifies the core session plumbing over TCP:
// NewSession → Run (reader+heartbeat goroutines) → SendText → peer's OnMessage
// callback fires. Exercises tcp_mux framing, the reader loop, and message
// dispatch. File/speedtest/tunnel paths are validated end-to-end in stage 5.
func TestTCPSession_SendTextRoundTrip(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	got := make(chan string, 1)
	srvReady := make(chan error, 1)

	// Server: accept, wrap, run.
	go func() {
		c, err := ln.Accept()
		if err != nil {
			srvReady <- err
			return
		}
		out := &Outcome{TCPConn: c.(*net.TCPConn), Transport: "tcp", IsServer: true}
		s, err := NewSession(context.Background(), out, WithOnMessage(func(msg string) {
			got <- msg
		}))
		if err != nil {
			srvReady <- err
			return
		}
		close(srvReady)
		_ = s.Run(context.Background())
	}()

	// Client: dial, wrap, run.
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cli, err := NewSession(context.Background(), &Outcome{
		TCPConn:   c.(*net.TCPConn),
		Transport: "tcp",
		IsServer:  false,
	})
	if err != nil {
		t.Fatal(err)
	}
	go cli.Run(context.Background())

	if err := <-srvReady; err != nil {
		t.Fatalf("server: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // let reader goroutines start

	if err := cli.SendText("hello-p2punch"); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case msg := <-got:
		if msg != "hello-p2punch" {
			t.Fatalf("got %q, want hello-p2punch", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for message round-trip")
	}
	_ = cli.Close()
}
