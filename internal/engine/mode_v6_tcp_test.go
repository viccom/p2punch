package engine

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// v6ProbeOutcome 是一次双向探测的结果。
type v6ProbeOutcome struct {
	conn *net.TCPConn
	err  error
}

// probeBothSides 在两个 loopback TCP6 listener 上并发跑一次双向探测，模拟真实
// tcp-v6 两端同时 accept + dial 的对称场景（`::1` 即可，无需全局 IPv6——本测试
// 校验的是配对语义，不是 NAT 穿透）。
//
// preferDialA / preferDialB 即两端各自的角色，真实调用中由互补的 isClient 传入。
func probeBothSides(t *testing.T, preferDialA, preferDialB bool) (a, b v6ProbeOutcome) {
	t.Helper()

	lnA, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatalf("listen A: %v", err)
	}
	lnB, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		lnA.Close()
		t.Fatalf("listen B: %v", err)
	}
	portA := lnA.Addr().(*net.TCPAddr).Port
	portB := lnB.Addr().(*net.TCPAddr).Port

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	chA := make(chan v6ProbeOutcome, 1)
	chB := make(chan v6ProbeOutcome, 1)

	go func() {
		c, _, e := tcpProbeV6Bidirectional(ctx, lnA,
			[]*net.TCPAddr{{IP: net.IPv6loopback, Port: portB}}, 5*time.Second, preferDialA)
		chA <- v6ProbeOutcome{c, e}
	}()
	go func() {
		c, _, e := tcpProbeV6Bidirectional(ctx, lnB,
			[]*net.TCPAddr{{IP: net.IPv6loopback, Port: portA}}, 5*time.Second, preferDialB)
		chB <- v6ProbeOutcome{c, e}
	}()

	a, b = <-chA, <-chB
	t.Cleanup(func() {
		if a.conn != nil {
			a.conn.Close()
		}
		if b.conn != nil {
			b.conn.Close()
		}
		// listener 正常路径下已被 tcpAcceptV6 关闭，重复 Close 无害
		lnA.Close()
		lnB.Close()
	})
	return a, b
}

// roundTrip 在 a 侧写入并尝试从 b 侧读出。返回 true 表示两端持有的确实是
// 同一条物理连接的两端（配对成功）。
func roundTrip(a, b *net.TCPConn) bool {
	payload := []byte("pairing-probe")
	if _, err := a.Write(payload); err != nil {
		return false
	}
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(b, buf); err != nil {
		return false
	}
	return string(buf) == string(payload)
}

// TestTcpProbeV6Bidirectional_ComplementaryPrefers_Pair 覆盖上游 §3.2 记录的
// 配对错位缺陷：对称路由下两端各自 accept + dial 都成功，若各按「先到者胜」选择，
// 可能各自持有不同的物理连接并关掉对方保留的那条 → 握手失败。
//
// 互补 preferDial（一端保留自己拨出的、对端保留自己接受的）必须稳定落到同一条
// 连接。这是本修复的核心不变量：时间序不再影响结果。
func TestTcpProbeV6Bidirectional_ComplementaryPrefers_Pair(t *testing.T) {
	for _, tc := range []struct {
		name              string
		preferDialA       bool
		preferDialB       bool
		wantAKeepsDialVia string
	}{
		{"A 拨出/B 接受", true, false, "dial"},
		{"A 接受/B 拨出", false, true, "accept"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := probeBothSides(t, tc.preferDialA, tc.preferDialB)
			if a.err != nil || b.err != nil {
				t.Fatalf("probe failed: A=%v B=%v", a.err, b.err)
			}
			if !roundTrip(a.conn, b.conn) {
				t.Fatalf("complementary preferDial(%v,%v) did not pair: "+
					"两端持有的不是同一条物理连接", tc.preferDialA, tc.preferDialB)
			}
		})
	}
}

// TestTcpProbeV6Bidirectional_SamePrefers_Mismatch 反向锁定 preferDial 的语义：
// 两端同向（都保留拨出）时必然各自持有不同连接，数据无法互通。此测试说明
// preferDial 必须由两端互补的值驱动——即调用方必须用 isClient 这类
// 「两端结果相反」的量传入，而不是任意布尔。
func TestTcpProbeV6Bidirectional_SamePrefers_Mismatch(t *testing.T) {
	a, b := probeBothSides(t, true, true)
	if a.err != nil || b.err != nil {
		t.Fatalf("probe failed: A=%v B=%v", a.err, b.err)
	}
	if roundTrip(a.conn, b.conn) {
		t.Fatal("两端同向 preferDial 却配到了同一条连接：preferDial 未生效")
	}
}

// TestTcpProbeV6Bidirectional_SingleDirectionAsymmetric 覆盖上游注释所述的非对称
// 场景：只有单方向成功时无需配对决策，直接返回唯一连接。用「对端 listener 已关闭」
// 模拟 dial 不可能成功（accept 仍会等到入站 dial）。
func TestTcpProbeV6Bidirectional_SingleDirectionAsymmetric(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// 对端地址指向一个刚被关闭的端口：dial 必失败
	deadLn, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatalf("listen dead: %v", err)
	}
	deadPort := deadLn.Addr().(*net.TCPAddr).Port
	deadLn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	got := make(chan v6ProbeOutcome, 1)
	go func() {
		c, via, e := tcpProbeV6Bidirectional(ctx, ln,
			[]*net.TCPAddr{{IP: net.IPv6loopback, Port: deadPort}}, 3*time.Second, true)
		t.Logf("via=%s", via)
		got <- v6ProbeOutcome{c, e}
	}()

	// 从「对端」位置主动 dial 进来，构成唯一成功的 accept 方向
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp6", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial in: %v", err)
	}
	defer conn.Close()

	res := <-got
	if res.err != nil {
		t.Fatalf("single-direction probe should succeed via accept, got: %v", res.err)
	}
	if res.conn == nil {
		t.Fatal("expected non-nil conn")
	}
	defer res.conn.Close()

	// 该连接应对端可读写：验证返回的确实是那条入站连接
	msg := []byte("asym")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = res.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(res.conn, buf); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(buf) != string(msg) {
		t.Fatalf("got %q", buf)
	}
}

// TestTcpProbeV6Bidirectional_BothFail 两端都不可达时返回错误，不返回半成品连接。
func TestTcpProbeV6Bidirectional_BothFail(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	deadLn, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatalf("listen dead: %v", err)
	}
	deadPort := deadLn.Addr().(*net.TCPAddr).Port
	deadLn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, _, err := tcpProbeV6Bidirectional(ctx, ln,
		[]*net.TCPAddr{{IP: net.IPv6loopback, Port: deadPort}}, 500*time.Millisecond, true)
	if err == nil {
		if conn != nil {
			conn.Close()
		}
		t.Fatal("expected error when both directions fail")
	}
	if conn != nil {
		conn.Close()
		t.Fatal("must not return a conn alongside an error")
	}
	var empty string
	if err.Error() == empty {
		t.Fatal("error message should describe the failure")
	}
	_ = errors.Is(err, context.DeadlineExceeded) // 错误链允许包裹 ctx 错误
}
