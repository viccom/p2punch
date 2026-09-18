package main

import (
	"testing"
	"time"
)

func TestSSEHubBroadcast(t *testing.T) {
	h := newSSEHub()
	ch := h.subscribe()

	// 正常推送：订阅者收到
	h.broadcast(evtModeLog, "hello")
	select {
	case ev := <-ch:
		if ev.Name != evtModeLog {
			t.Errorf("event name = %q, want %q", ev.Name, evtModeLog)
		}
		if s, ok := ev.Data.(string); !ok || s != "hello" {
			t.Errorf("event data = %v, want \"hello\"", ev.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("did not receive broadcast within 1s")
	}
}

func TestSSEHubBroadcastNoSubs(t *testing.T) {
	// 无订阅者时 broadcast 不应 panic、不阻塞
	h := newSSEHub()
	h.broadcast(evtStatus, "x")
}

func TestSSEHubBroadcastFullDropped(t *testing.T) {
	// 订阅者 channel 缓冲 64：塞满后再 broadcast 应丢弃（default 分支），不阻塞发送方
	h := newSSEHub()
	ch := h.subscribe()
	for i := 0; i < 64; i++ {
		ch <- event{Name: evtModeLog, Data: i}
	}
	done := make(chan struct{})
	go func() {
		h.broadcast(evtModeLog, "overflow") // 满 → default 丢弃，立即返回
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("broadcast blocked on full channel (should have dropped)")
	}
}

func TestSSEHubUnsubscribeClosesChannel(t *testing.T) {
	h := newSSEHub()
	ch := h.subscribe()
	h.unsubscribe(ch)
	if _, ok := <-ch; ok {
		t.Error("unsubscribe should close the channel")
	}
}

func TestSSEHubUnsubscribeIdempotent(t *testing.T) {
	// 重复 unsubscribe（如 handler defer + 显式调用）不应 double-close panic
	h := newSSEHub()
	ch := h.subscribe()
	h.unsubscribe(ch)
	h.unsubscribe(ch) // 第二次：channel 已不在 subs，应早 return 不 close 已关闭 channel
}

func TestReconnectBackoff(t *testing.T) {
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{1, 5 * time.Second},
		{2, 10 * time.Second},
		{3, 20 * time.Second}, // ≥20s：UDP conntrack 超时 ~30s 稳态安全
		{4, 40 * time.Second},
		{5, 60 * time.Second},
		{6, 60 * time.Second}, // 上限封顶
		{100, 60 * time.Second},
	}
	for _, c := range cases {
		if got := reconnectBackoff(c.failures); got != c.want {
			t.Errorf("reconnectBackoff(%d) = %v, want %v", c.failures, got, c.want)
		}
	}
}
