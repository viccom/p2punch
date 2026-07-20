package tunnel

import (
	"fmt"
	"io"
	"log"
	"net"

	"github.com/quic-go/quic-go"
)

// StartTCPListener starts a TCP listener for the tunnel (initiator side).
//
// For each accepted connection, opens a new QUIC stream and bridges
// the local TCP connection to the remote peer through it.
// Blocks until t.done is closed.
func StartTCPListener(t *Tunnel, conn *quic.Conn) error {
	addr := fmt.Sprintf(":%d", t.Params.LocalPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen tcp :%d: %w", t.Params.LocalPort, err)
	}
	t.closer = ln
	log.Printf("[tunnel] %s listening on :%d", t.StringID(), t.Params.LocalPort)

	go func() {
		defer ln.Close()
		for {
			localConn, err := ln.Accept()
			if err != nil {
				select {
				case <-t.done:
					return
				default:
					log.Printf("[tunnel] %s accept: %v", t.StringID(), err)
					return
				}
			}
			go t.bridgeTCP(conn, localConn.(*net.TCPConn))
		}
	}()
	return nil
}

// bridgeTCP opens a new QUIC stream and bridges the local TCP connection
// to the remote peer.
func (t *Tunnel) bridgeTCP(conn *quic.Conn, local *net.TCPConn) {
	st, err := conn.OpenStream()
	if err != nil {
		log.Printf("[tunnel] %s open stream: %v", t.StringID(), err)
		local.Close()
		return
	}

	// Write header: magic + tunnel ID
	header := make([]byte, 8)
	putUint32(header[0:4], TCPMagic)
	putUint32(header[4:8], t.ID)
	if _, err := st.Write(header); err != nil {
		log.Printf("[tunnel] %s write header: %v", t.StringID(), err)
		st.Close()
		local.Close()
		return
	}

	// Bidirectional copy
	go func() {
		defer st.Close()
		defer local.Close()
		done := make(chan struct{}, 2)
		go func() {
			n, _ := io.Copy(st, local)
			t.addOut(uint64(n))
			done <- struct{}{}
		}()
		go func() {
			n, _ := io.Copy(local, st)
			t.addIn(uint64(n))
			done <- struct{}{}
		}()
		<-done
	}()
}

// handleTCPStream handles an incoming TCP data stream (acceptor side).
func handleTCPStream(t *Tunnel, st *quic.Stream) {
	defer st.Close()

	target := net.JoinHostPort(t.Params.TargetHost, fmt.Sprint(t.Params.TargetPort))
	remote, err := net.Dial("tcp", target)
	if err != nil {
		log.Printf("[tunnel] %s dial %s: %v", t.StringID(), target, err)
		return
	}
	defer remote.Close()

	// Bidirectional copy between remote target and QUIC stream
	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(st, remote)
		t.addOut(uint64(n))
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(remote, st)
		t.addIn(uint64(n))
		done <- struct{}{}
	}()
	<-done
}
