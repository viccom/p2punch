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
	deps := engine.Deps{
		Room:        opts.Room,
		Modes:       modeList,
		STUNServers: parseCommaList(opts.STUN),
		MQTTBrokers: parseCommaList(opts.MQTTBrokers),
		ListenPort:  opts.ListenPort,
		Verbose:     true,
		OnModeLog:   func(s string) { a.emit(evtModeLog, s) },
	}

	for {
		if a.isStopping(loopID) {
			return
		}

		if !a.tryConnect(deps, modeList, loopID) {
			return // 被 disconnect 取消
		}

		if a.isStopping(loopID) {
			return
		}
		a.emit(evtModeLog, "session ended, reconnecting in 3s...")
		time.Sleep(3 * time.Second)
	}
}

// isStopping reports whether this loop should exit: user Disconnect (stopping)
// or a newer Connect superseded it (loopID mismatch).
func (a *App) isStopping(loopID uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopping || a.loopID != loopID
}

// tryConnect 跑一轮 mode 链尝试。返回 true 表示应重连，false 表示被取消。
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

	a.emit(evtModeLog, "all modes failed, will retry")
	return true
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

func addrStr(a net.Addr) string {
	if a == nil {
		return ""
	}
	return a.String()
}
