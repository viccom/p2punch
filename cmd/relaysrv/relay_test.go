package main

import (
	"io"
	"net"
	"testing"
	"time"
)

// TestRelay_SessionCleanup 是 C1 的回归门。
// 修复前 relaySession.run() 的 wg.Add(2) 后 go s.copy(...)，而 copy() 从不调用
// wg.Done() → wg.Wait() 永久阻塞 → delete(m.active, s.id) 永不执行。后果：每个
// relay session 结束后 goroutine 泄漏 + active map 条目永不回收，达 maxSessions 后
// 所有 RequestRelay 被拒。修复后 copy 改闭包 defer wg.Done()，session 结束应能清理。
//
// 测试：两端配对（drain 掉 RELAY_READY 解除 Fprintf 阻塞）→ close 一端 → io.Copy
// EOF → copy 关闭两端 → wg.Wait 返回 → active 归零。修复前此处会卡到超时失败。
func TestRelay_SessionCleanup(t *testing.T) {
	m := NewRelayManager(10, 10)
	connA, connB := net.Pipe()

	// drain 持续读两端输出（RELAY_READY + relay 数据），解除 RequestRelay 内
	// fmt.Fprintf 的阻塞（net.Pipe 同步无缓冲）。读到的内容丢弃，本测试不验证数据流。
	drain := func(c net.Conn) { io.Copy(io.Discard, c) }
	go drain(connA)
	go drain(connB)

	// 第一端：pending 等待配对
	_, notify, err := m.RequestRelay("token", connA)
	if err != nil {
		t.Fatalf("RequestRelay A: %v", err)
	}
	if notify == nil {
		t.Fatal("第一端应进入 pending（notify != nil）")
	}

	// 第二端：配对成功，内部发 RELAY_READY（drain 读掉）并 go sess.run
	paired, _, err := m.RequestRelay("token", connB)
	if err != nil {
		t.Fatalf("RequestRelay B: %v", err)
	}
	if !paired {
		t.Fatal("第二端应配对成功（paired=true）")
	}

	// 等 relay session 进入 active（sess.run 启动）
	if !waitFor(time.Second, func() bool { return m.Snapshot().Active == 1 }) {
		t.Fatalf("配对后 active 应为 1，实际 %d", m.Snapshot().Active)
	}
	t.Logf("relay session paired, active=1")

	// 触发 teardown：关 connA → 两个方向的 io.Copy 相继 EOF → copy 关闭两端 →
	// wg.Done ×2 → wg.Wait 返回 → delete(active)
	connA.Close()

	// C1 核心：active 必须归零。修复前 wg.Wait 永不返回，这里会超时失败。
	if !waitFor(3*time.Second, func() bool { return m.Snapshot().Active == 0 }) {
		t.Fatalf("close 后 active 未归零（=%d）—— wg.Wait 未返回，C1 回归", m.Snapshot().Active)
	}
	connB.Close() // 清理 drain goroutine
	t.Log("relay session cleaned up after close (wg.Wait 返回, delete(active) 执行) — PASS")
}

// waitFor 轮询条件，最多等 timeout。避免测试 flaky。
func waitFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}
