package main

import (
	"encoding/json"
	"log"
	"net/http"
	"sync"

	"p2punch/internal/session"
)

// SSE 事件名（后端前端锁定，勿改）。对应 desktop 的 evt* 常量：
//   status  ← evtStatusChanged
//   modeLog ← evtModeLog
//   message ← evtMessageIn
//   file    ← evtFileIn
//   speed   ← evtSpeedIn
const (
	evtStatus  = "status"
	evtModeLog = "modeLog"
	evtMessage = "message"
	evtFile    = "file"
	evtSpeed   = "speed"
)

// sseHub 维护一组 SSE 订阅 channel，broadcast 推送事件给所有订阅者（对标桌面 a.emit）。
// best-effort：订阅 channel 满则丢该条（前端轮询 /api/status 兜底，不会永久错过状态）。
type sseHub struct {
	mu   sync.RWMutex
	subs map[chan event]struct{}
}

// event 是一条 SSE 事件：Name 对应前端 addEventListener 名，Data 序列化为 JSON。
type event struct {
	Name string `json:"name"`
	Data any `json:"data"`
}

func newSSEHub() *sseHub { return &sseHub{subs: make(map[chan event]struct{})} }

func (h *sseHub) subscribe() chan event {
	ch := make(chan event, 64)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[ch] = struct{}{}
	return ch
}

func (h *sseHub) unsubscribe(ch chan event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[ch]; !ok {
		return
	}
	delete(h.subs, ch)
	close(ch)
}

// broadcast 推送事件给所有订阅者；channel 满（订阅者消费慢）则丢该条，不阻塞发送方。
func (h *sseHub) broadcast(name string, data any) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs {
		select {
		case ch <- event{Name: name, Data: data}:
		default:
		}
	}
}

// handler 是 /api/events 的 SSE 端点：注册订阅 → 循环写 event 流 → 请求取消则退订。
func (h *sseHub) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	fl, _ := w.(http.Flusher)

	ch := h.subscribe()
	defer h.unsubscribe(ch)
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			payload, _ := json.Marshal(ev.Data)
			_, _ = w.Write([]byte("event: " + ev.Name + "\ndata: " + string(payload) + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
	}
}

// ---- Daemon 推送辅助（对标桌面 a.emit / emitStatus / Status / currentSession） ----

// emit 推送一条 SSE 事件给所有订阅者。
//
// modeLog 额外打到 stdout：daemon 模式下 headless 终端也能看到连接过程（trying/failed/
// connected/MQTT 日志），不依赖 Web UI SSE 订阅——AutoConnect 在浏览器订阅前就 emit 了
// 早期日志，SSE 无回放会丢，stdout 兜底让终端始终可见。status 频繁、message/file/speed
// 是数据流，不在此打印（避免刷屏）。
func (d *Daemon) emit(name string, data any) {
	d.hub.broadcast(name, data)
	if name == evtModeLog {
		log.Printf("[mode] %v", data)
	}
}

// emitStatus 推送当前连接状态快照（status 事件）。
func (d *Daemon) emitStatus() { d.emit(evtStatus, d.statusSnapshot()) }

// statusSnapshot 在持锁下返回当前连接状态的可序列化快照。
func (d *Daemon) statusSnapshot() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Status{State: d.state, Transport: d.transport, Mode: d.mode, Local: d.local, Remote: d.remote}
}

// currentSession 在持锁下返回当前 session（可能 nil）。
func (d *Daemon) currentSession() session.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sess
}
