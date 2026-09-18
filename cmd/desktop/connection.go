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
func (a *App) runConnection(opts ConnectOpts, modeList []string, loopID uint64) {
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
		OnModeLog:   func(s string) { a.emit(evtModeLog, s) },
	}

	// 连续打洞失败计数 → 指数退避。打洞每轮向对端随机端口发 ~2400 个 UDP 包，每包在
	// 路由器建一条 conntrack；3s 无限重连会让条目只增不减（UDP 超时 ~30s），累积爆表
	// 致本地网络瘫痪（ping 网关不通）。失败越多退避越长，间隔 ≥20s 才稳态安全。
	var failures int
	for {
		if a.isStopping(loopID) {
			return
		}

		connected := a.tryConnect(deps, modeList, loopID)

		if a.isStopping(loopID) {
			return // 被 disconnect / 新 Connect 取消
		}

		if connected {
			// 连上过 session（已结束）：重置退避，快速重连
			failures = 0
			a.emit(evtModeLog, "session ended, reconnecting in 3s...")
			a.sleepWithStop(loopID, 3*time.Second)
		} else {
			// 所有 mode 打洞失败：指数退避，防 conntrack 爆表
			failures++
			delay := reconnectBackoff(failures)
			a.emit(evtModeLog, fmt.Sprintf("all modes failed (%d×), retrying in %v...", failures, delay))
			a.sleepWithStop(loopID, delay)
		}
	}
}

// reconnectBackoff 返回连续打洞失败 N 次后的重连退避：5s→10s→20s→40s→60s（上限）。
// 第 3 次起 ≥20s：UDP conntrack 超时 ~30s，间隔需 ≥20s 才不让条目只增不减。
func reconnectBackoff(failures int) time.Duration {
	shift := min(failures-1, 4)
	return min(time.Duration(5<<uint(shift))*time.Second, 60*time.Second)
}

// sleepWithStop 睡 d，期间每 500ms 检查停止条件，可被 Disconnect / 新 Connect 快速中断。
// 退避可达 60s，纯 time.Sleep 会让用户点 Disconnect 后等满才退出。
func (a *App) sleepWithStop(loopID uint64, d time.Duration) {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-deadline.C:
			return
		case <-tick.C:
			if a.isStopping(loopID) {
				return
			}
		}
	}
}

// isStopping reports whether this loop should exit: user Disconnect (stopping)
// or a newer Connect superseded it (loopID mismatch).
func (a *App) isStopping(loopID uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopping || a.loopID != loopID
}

// tryConnect 跑一轮 mode 链尝试。返回 true=连上过 session（已结束，应重连）；
// false=所有 mode 打洞失败或被取消（runConnection 用 isStopping 区分二者）。
func (a *App) tryConnect(deps engine.Deps, modeList []string, loopID uint64) bool {
	a.mu.Lock()
	a.status = "connecting"
	a.mu.Unlock()
	a.emitStatus()

	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.cancelFn = cancel
	a.mu.Unlock()
	defer cancel()

	for _, modeName := range modeList {
		select {
		case <-ctx.Done():
			return false
		default:
		}
		if a.isStopping(loopID) {
			return false
		}
		a.mu.Lock()
		a.mode = modeName
		a.mu.Unlock()
		a.emitStatus()
		a.emit(evtModeLog, "trying "+modeName)

		modeFn := engine.Registry[modeName]
		outcome, _, err := modeFn(ctx, deps)
		if err != nil {
			a.emit(evtModeLog, modeName+" failed: "+err.Error())
			continue
		}

		sess, err := session.NewSession(ctx, outcome,
			session.WithOnMessage(func(text string) {
				a.emit(evtMessageIn, text)
			}),
			session.WithOnFileReceived(func(r session.FileTransferResult) {
				a.emit(evtFileIn, r)
			}),
			session.WithOnSpeedtestReceived(func(r session.SpeedtestResult) {
				a.emit(evtSpeedIn, r)
			}),
			session.WithFileReceiveDir(func() string {
				a.mu.Lock()
				defer a.mu.Unlock()
				return a.receiveDir // 快照读，连接后改目录无需重连（R11 持 mu）
			}),
		)
		if err != nil {
			a.emit(evtModeLog, "session create: "+err.Error())
			closeOutcome(outcome)
			continue
		}

		a.mu.Lock()
		a.sess = sess
		a.status = "connected"
		a.transport = sess.Transport()
		a.local = addrStr(outcome.Local)
		a.remote = addrStr(outcome.Remote)
		a.mu.Unlock()
		a.emitStatus()
		a.emit(evtModeLog, "connected via "+sess.Transport()+" ("+a.remote+")")

		// 先启动 session.Run（内部 reader/ticker），再重建隧道：CreateTunnel 的
		// OPEN→OK 握手依赖 reader 处理 OK 并建本地 listener。
		runDone := make(chan struct{})
		go func() {
			_ = sess.Run(ctx)
			close(runDone)
		}()

		// 重连自愈：遍历持久化配置重建所有隧道（并发 + 重试）。
		a.mu.Lock()
		tunnelCfgs := append([]TunnelConfig(nil), a.tunnelConfigs...)
		a.mu.Unlock()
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
						a.emit(evtModeLog, fmt.Sprintf("tunnel restore :%d attempt %d failed: %v", c.LocalPort, attempt+1, e))
						select {
						case <-ctx.Done():
							return
						case <-time.After(time.Second):
						}
						continue
					}
					a.emit(evtModeLog, fmt.Sprintf("tunnel restored :%d (uid=%d) → %s:%d", c.LocalPort, info.ID, c.TargetHost, c.TargetPort))
					return
				}
				a.emit(evtModeLog, fmt.Sprintf("tunnel restore :%d FAILED after 3 retries: %v", c.LocalPort, lastErr))
			}(c)
		}
		wg.Wait()

		<-runDone // 阻塞到 session 结束

		// loopID 守卫：session 结束期间若用户已 Disconnect+重 Connect（loopID 已变），
		// 不覆盖新循环的状态——否则旧收尾会把新循环的 connecting 清成 disconnected，
		// 导致 UI 闪烁回退。仅在自己仍是当前循环时清理 + emit。
		a.mu.Lock()
		isCurrent := a.loopID == loopID
		if isCurrent {
			a.sess = nil
			a.status = "disconnected"
			a.transport = ""
			a.mode = ""
			a.local = ""
			a.remote = ""
		}
		a.mu.Unlock()
		if isCurrent {
			a.emitStatus()
		}
		return true
	}

	a.emit(evtModeLog, "all modes failed")
	return false
}

// closeOutcome releases a failed Outcome's underlying conn。
// Mux.Close 级联关闭 yamux session + NegotiatedConn + 打洞 socket（secure.NegotiatedConn
// 的 Close 关闭所有 ConnLayers）。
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
