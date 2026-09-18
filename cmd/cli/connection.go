package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"p2punch/internal/engine"
	"p2punch/internal/session"
	"p2punch/internal/tunnel"
)

// runConnection 是重连循环。逐 mode 尝试，成功进入 session.Run；
// session 结束后延迟重试，直到 Disconnect 或被新 Connect 取代（loopID 不匹配）。
//
// 对标桌面 cmd/desktop/connection.go runConnection，emit 目标从 wails EventsEmit 换成 SSE。
func (d *Daemon) runConnection(opts ConnectOpts, modeList []string, loopID uint64) {
	// 注入 effective 服务器列表到 easyp2p 包级全局（Easy_P2P_MP 内部读全局，不接收参数）。
	// 用户偏好（opts.STUN/MQTTBrokers）前置 + 默认兜底，去重——让前端填的服务器真正生效。
	engine.SetServers(
		mergeServers(parseCommaList(opts.STUN), engine.DefaultSTUNServers()),
		mergeServers(parseCommaList(opts.MQTTBrokers), engine.DefaultMQTTBrokers()),
	)
	deps := engine.Deps{
		Room:        opts.Room,
		Modes:       modeList,
		RelayServer: opts.RelayServer,
		ListenPort:  opts.ListenPort,
		Verbose:     true,
		OnModeLog:   func(s string) { d.emit(evtModeLog, s) },
	}

	// 连续打洞失败计数 → 指数退避。打洞每轮向对端随机端口发大量 UDP 包，每包在
	// 路由器建一条 conntrack；无限快重连会让条目只增不减，累积爆表致本地网络瘫痪。
	// 失败越多退避越长，间隔 ≥20s 才稳态安全。
	var failures int
	for {
		if d.isStopping(loopID) {
			return
		}

		connected := d.tryConnect(deps, modeList, loopID)

		if d.isStopping(loopID) {
			return // 被 disconnect / 新 Connect 取消
		}

		if connected {
			// 连上过 session（已结束）：重置退避，快速重连
			failures = 0
			d.emit(evtModeLog, "session ended, reconnecting in 3s...")
			d.sleepWithStop(loopID, 3*time.Second)
		} else {
			// 所有 mode 打洞失败：指数退避，防 conntrack 爆表
			failures++
			delay := reconnectBackoff(failures)
			d.emit(evtModeLog, fmt.Sprintf("all modes failed (%d×), retrying in %v...", failures, delay))
			d.sleepWithStop(loopID, delay)
		}
	}
}

// reconnectBackoff 返回连续打洞失败 N 次后的重连退避：5s→10s→20s→40s→60s（上限）。
func reconnectBackoff(failures int) time.Duration {
	shift := min(failures-1, 4)
	return min(time.Duration(5<<uint(shift))*time.Second, 60*time.Second)
}

// sleepWithStop 睡 d，期间每 500ms 检查停止条件，可被 Disconnect / 新 Connect 快速中断。
func (d *Daemon) sleepWithStop(loopID uint64, dur time.Duration) {
	deadline := time.NewTimer(dur)
	defer deadline.Stop()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-deadline.C:
			return
		case <-tick.C:
			if d.isStopping(loopID) {
				return
			}
		}
	}
}

// isStopping 报告本循环是否应退出：用户 Disconnect（stopping=true）或被更新的 Connect 取代（loopID 不匹配）。
func (d *Daemon) isStopping(loopID uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stopping || d.loopID != loopID
}

// tryConnect 跑一轮 mode 链尝试。返回 true=连上过 session（已结束，应重连）；
// false=所有 mode 打洞失败或被取消（runConnection 用 isStopping 区分二者）。
func (d *Daemon) tryConnect(deps engine.Deps, modeList []string, loopID uint64) bool {
	d.mu.Lock()
	d.state = "connecting"
	d.mu.Unlock()
	d.emitStatus()

	ctx, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	d.cancelFn = cancel
	d.mu.Unlock()
	defer cancel()

	for _, modeName := range modeList {
		select {
		case <-ctx.Done():
			return false
		default:
		}
		if d.isStopping(loopID) {
			return false
		}
		d.mu.Lock()
		d.mode = modeName
		d.mu.Unlock()
		d.emitStatus()
		d.emit(evtModeLog, "trying "+modeName)

		modeFn := engine.Registry[modeName]
		outcome, _, err := modeFn(ctx, deps)
		if err != nil {
			d.emit(evtModeLog, modeName+" failed: "+err.Error())
			continue
		}

		sess, err := session.NewSession(ctx, outcome,
			session.WithOnMessage(func(text string) {
				d.emit(evtMessage, text)
			}),
			session.WithOnFileReceived(func(r session.FileTransferResult) {
				d.emit(evtFile, r)
			}),
			session.WithOnSpeedtestReceived(func(r session.SpeedtestResult) {
				d.emit(evtSpeed, r)
			}),
			session.WithFileReceiveDir(func() string {
				d.mu.Lock()
				defer d.mu.Unlock()
				return d.receiveDir // 快照读，连接后改目录无需重连（R11 持 mu）
			}),
		)
		if err != nil {
			d.emit(evtModeLog, "session create: "+err.Error())
			closeOutcome(outcome)
			continue
		}

		d.mu.Lock()
		d.sess = sess
		d.state = "connected"
		d.transport = sess.Transport()
		d.local = addrStr(outcome.Local)
		d.remote = addrStr(outcome.Remote)
		d.mu.Unlock()
		d.emitStatus()
		d.emit(evtModeLog, "connected via "+sess.Transport()+" ("+d.remote+")")

		// 先启动 session.Run（内部 reader/ticker），再重建隧道：CreateTunnel 的
		// OPEN→OK 握手依赖 reader 处理 OK 并建本地 listener。
		runDone := make(chan struct{})
		go func() {
			_ = sess.Run(ctx)
			close(runDone)
		}()

		// 重连自愈：遍历持久化配置重建所有隧道（并发 + 重试）。
		d.mu.Lock()
		tunnelCfgs := append([]TunnelConfig(nil), d.tunnelCfgs...)
		d.mu.Unlock()
		var wg sync.WaitGroup
		for _, c := range tunnelCfgs {
			wg.Add(1)
			go func(c TunnelConfig) {
				defer wg.Done()
				params := tunnel.Params{
					Protocol: c.Protocol, LocalPort: c.LocalPort,
					TargetHost: c.TargetHost, TargetPort: c.TargetPort,
				}
				var lastErr error
				for attempt := 0; attempt < 3; attempt++ {
					info, e := sess.CreateTunnel(params)
					if e != nil {
						lastErr = e
						d.emit(evtModeLog, fmt.Sprintf("tunnel restore :%d attempt %d failed: %v", c.LocalPort, attempt+1, e))
						select {
						case <-ctx.Done():
							return
						case <-time.After(time.Second):
						}
						continue
					}
					d.emit(evtModeLog, fmt.Sprintf("tunnel restored :%d (uid=%d) → %s:%d", c.LocalPort, info.ID, c.TargetHost, c.TargetPort))
					return
				}
				d.emit(evtModeLog, fmt.Sprintf("tunnel restore :%d FAILED after 3 retries: %v", c.LocalPort, lastErr))
			}(c)
		}
		wg.Wait()

		<-runDone // 阻塞到 session 结束

		// loopID 守卫：session 结束期间若用户已 Disconnect+重 Connect（loopID 已变），
		// 不覆盖新循环的状态——否则旧收尾会把新循环的 connecting 清成 disconnected，
		// 导致 UI 闪烁回退。仅在自己仍是当前循环时清理 + emit。
		d.mu.Lock()
		isCurrent := d.loopID == loopID
		if isCurrent {
			d.sess = nil
			d.state = "disconnected"
			d.transport = ""
			d.mode = ""
			d.local = ""
			d.remote = ""
		}
		d.mu.Unlock()
		if isCurrent {
			d.emitStatus()
		}
		return true
	}

	d.emit(evtModeLog, "all modes failed")
	return false
}

// closeOutcome 释放失败 Outcome 的底层 conn（Mux.Close 级联关闭 yamux + 打洞 socket）。
func closeOutcome(o *session.Outcome) {
	if o == nil || o.Mux == nil {
		return
	}
	o.Mux.Close()
}

func parseCommaList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// mergeServers 把用户偏好服务器前置追加到默认列表后，去重（保持用户项顺序在前）。
// 空 custom → 只返回 defaults（拷贝避免外部修改）；空 defaults → 只返回 custom。
// 两端都空时返 nil（避免传空 slice 让 easyp2p 走空集分支出错）。
func mergeServers(custom, defaults []string) []string {
	if len(custom) == 0 && len(defaults) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(custom)+len(defaults))
	out := make([]string, 0, len(custom)+len(defaults))
	for _, s := range custom {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, s := range defaults {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func addrStr(a net.Addr) string {
	if a == nil {
		return ""
	}
	return a.String()
}
