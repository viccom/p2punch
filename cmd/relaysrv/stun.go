package main

import (
	"fmt"
	"log"
	"net"

	"github.com/pion/stun/v3"
)

// ---------- Built-in STUN responder ----------

// startSTUN 在 addr 启动内嵌 STUN 响应器，返回实际监听地址（支持 ":0" 随机端口，
// 供测试使用）。响应循环跑在内部 goroutine 里，函数立即返回。
func startSTUN(addr string) (*net.UDPAddr, error) {
	udpAddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("stun resolve %q: %w", addr, err)
	}
	conn, err := net.ListenUDP("udp4", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("stun listen %q: %w", addr, err)
	}
	local := conn.LocalAddr().(*net.UDPAddr)
	log.Printf("STUN responder listening on %s (UDP)", local)

	go func() {
		defer conn.Close()
		buf := make([]byte, 1500)
		for {
			n, remote, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}

			req := &stun.Message{Raw: buf[:n]}
			if err := req.Decode(); err != nil {
				continue
			}
			if req.Type != stun.BindingRequest {
				continue
			}

			resp := stun.MustBuild(
				stun.NewTransactionIDSetter(req.TransactionID),
				stun.BindingSuccess,
				&stun.XORMappedAddress{
					IP:   remote.IP,
					Port: remote.Port,
				},
			)

			if _, err := conn.WriteToUDP(resp.Raw, remote); err != nil {
				log.Printf("STUN: write err: %v", err)
			}
		}
	}()
	return local, nil
}
