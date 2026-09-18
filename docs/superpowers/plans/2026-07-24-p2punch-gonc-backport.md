# p2punch gonc 同步实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 从 gonc main 移植 7 个 bug fix commit 到 p2punch fork；按 cancellation → LAN TCP → LAN discovery 三组顺序合并；每组配套 1 个回归测试 + 1 个 commit。

**Architecture:** 不整文件覆盖；每个 gonc 提交对应 1 个 p2punch commit；在 p2punch 现有分叉上做 surgical patch；保留所有 8 条硬约束。

**Tech Stack:** Go 1.x；gonc 上游（read-only 参照）；p2punch 现有 internal/easyp2p / lan / mqtt_signal / stun 包。

## Global Constraints

- 不修改 `internal/session/` / `internal/engine/` / `internal/crypto/` / `internal/tunnel/` / `cmd/**` / 前端
- 不引入新外部依赖
- 不整文件覆盖 `p2p.go` / `stun.go` / `lan.go` / `mqtt_signal.go`
- 不移植 `9d6f131` / `c267e8b` / `dfaa349` / `4ee80ba`（硬约束 5 / API churn / graceful close）
- lazy port 选择后仍必须返回 connected `net.Conn`（硬约束 1）
- 每个 commit 独立可 revert
- 中文注释、英文标识符
- conventional commit；不带 Co-Authored-By
- 既有 `internal/easyp2p/*_test.go` 必须仍 ok
- `p2punch/cmd/relaysrv` 公共 MQTT 集成测试按既有约定允许失败

## File Structure

| 文件 | 角色 | 是否本次新增/修改 |
| --- | --- | --- |
| `internal/easyp2p/p2p.go` | 4 处：cancellation ctx (#1) / same-LAN retry (#2) / candidate retry (#3) / role stability (#4) | 修改 |
| `internal/easyp2p/stun.go` | 1 处：cancellation ctx (#1) | 修改 |
| `internal/easyp2p/mqtt_signal.go` | 1 处：cancellation ctx (#1) | 修改 |
| `internal/easyp2p/lan.go` | 3 处：lazy port (#5) / terminal port fail (#6) / mcast fallback (#7) | 修改 |
| `internal/easyp2p/cancel_backport_test.go` | 新增 — #1 回归 | 新增 |
| `internal/easyp2p/same_lan_retry_test.go` | 新增 — #2 + #3 合并回归 | 新增 |
| `internal/easyp2p/role_stable_test.go` | 新增 — #4 回归 | 新增 |
| `internal/easyp2p/lan_discovery_backport_test.go` | 新增 — #5 + #6 + #7 合并回归 | 新增 |
| `docs/superpowers/specs/2026-07-24-p2punch-gonc-backport-design.md` | 设计 spec（已存在） | 不动 |
| `docs/superpowers/plans/2026-07-24-p2punch-gonc-backport.md` | 本计划（已存在） | 不动 |

---

### Task 1: gonc `396c266` — cancellation 贯穿 P2P setup

**Files:**
- Modify: `internal/easyp2p/p2p.go`（`DetectNATAddressInfo` 加 ctx 版本；`p2p.go:304` `:397` 改用 ctx 版本）
- Modify: `internal/easyp2p/stun.go`（`stun.go:66` `:357` 的 `context.Background()` 改 ctx）
- Modify: `internal/easyp2p/mqtt_signal.go`（`mqtt_signal.go:197` `:338` `:414` 的 `token.Wait()` 改 ctx-aware）
- Add: `internal/easyp2p/cancel_backport_test.go`

**Interfaces:**
- 新增：`DetectNATAddressInfoContext(ctx, networks, bind, relayConn, logWriter) (...)`
- 新增：`GetPublicIPsContext(ctx, network, bind, timeout, natIPUniq, shPktCon) (...)`
- 新增：`GetNetworksPublicIPsContext(ctx, networks, bind, timeout, natIPUniq, shPktCon) (...)`
- 旧 API 保留为 wrapper（内部 ctx = `context.Background()`）

- [ ] **Step 1: 写失败测试 — cancellation 立即返回**

```go
// internal/easyp2p/cancel_backport_test.go
package easyp2p

import (
    "context"
    "testing"
    "time"
)

func TestCancel_DetectNATAddressInfoContext(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    cancel() // 立即取消
    start := time.Now()
    _, _, err := DetectNATAddressInfoContext(ctx, []string{"any"}, "", nil, io.Discard)
    elapsed := time.Since(start)
    if err == nil { t.Fatal("expected cancel error") }
    if elapsed > 500*time.Millisecond { t.Fatalf("cancel not honored, took %v", elapsed) }
}
```

- [ ] **Step 2: 跑测试，验证 RED**

```bash
cd /e/github.com/p2punch && go test ./internal/easyp2p -run TestCancel_DetectNATAddressInfoContext -v
```
Expected: FAIL — `DetectNATAddressInfoContext` undefined.

- [ ] **Step 3: 最小实现 — DetectNATAddressInfoContext**

把 `internal/easyp2p/p2p.go:304` `DetectNATAddressInfo` 函数体复制一份为 `DetectNATAddressInfoContext`，第一行加 `if err := ctx.Err(); err != nil { return nil, nil, err }`。保留旧函数为 `DetectNATAddressInfo(...) { return DetectNATAddressInfoContext(context.Background(), ...) }`。

- [ ] **Step 4: 跑测试，验证 GREEN**

```bash
cd /e/github.com/p2punch && go test ./internal/easyp2p -run TestCancel_DetectNATAddressInfoContext -v
```
Expected: PASS.

- [ ] **Step 5: 同样套路移植 stun.go 与 mqtt_signal.go**

- `stun.go:66` 与 `:357` 的 `context.WithTimeout(context.Background(), ...)` 改 `context.WithTimeout(ctx, ...)`；旧 `GetPublicIPs` / `GetNetworksPublicIPs` 保留 wrapper
- `mqtt_signal.go:197/338/414` 的 `token.Wait()` 改 `select { case <-ctx.Done(): return ctx.Err(); case <-doneCh: }`；doneCh 在 token 成功 / 失败时 close
- 给 `mqtt_signal.go` 新增 `ConnectContext` / `SubscribeContext` / `PublishContext`；旧 API 保留 wrapper

- [ ] **Step 6: 跑全量 easyp2p + netx + secure 测试**

```bash
cd /e/github.com/p2punch && go test -race ./internal/easyp2p ./internal/netx ./internal/secure
```
Expected: 全部 ok；既有测试不退化。

- [ ] **Step 7: 提交**

```bash
cd /e/github.com/p2punch && git add internal/easyp2p/p2p.go internal/easyp2p/stun.go internal/easyp2p/mqtt_signal.go internal/easyp2p/cancel_backport_test.go
git commit -m "fix(easyp2p): backport gonc 396c266 — propagate cancellation through P2P setup"
```

---

### Task 2: gonc `1dda067` + `b019749` — 同 LAN TCP retry + candidate 保持可重试

**Files:**
- Modify: `internal/easyp2p/p2p.go`（`p2p.go:2028-2042` 同 LAN direct dial；`p2p.go:1925-1946` accept 失败处理）
- Add: `internal/easyp2p/same_lan_retry_test.go`

**Interfaces:**
- 新增：`tcpUnsynchronizedSameLANRetryInterval = 250 * time.Millisecond`
- 新增：`tcpUnsynchronizedSameLANMaxWindow = 8 * time.Second`
- 不引入新导出函数

- [ ] **Step 1: 写失败测试 — 250ms retry + 8s window**

```go
// internal/easyp2p/same_lan_retry_test.go
package easyp2p

import (
    "sync/atomic"
    "testing"
    "time"
)

// fakeDialer records call count; first call returns transient error,
// subsequent calls succeed (simulates listener not yet ready).
type fakeDialer struct{ calls atomic.Int32 }

func (f *fakeDialer) Dial() error {
    n := f.calls.Add(1)
    if n < 2 { return errors.New("transient") }
    return nil
}

func TestSameLAN_DialRetry(t *testing.T) {
    f := &fakeDialer{}
    // 用同 LAN 场景：listener 未做 MQTT sync
    // 期望：Dial 至少调用 2 次（首次失败 + 250ms 后重试）
    // 实际通过 p2punch 暴露的内部 hook 触发；若无 hook 则临时导出
    // ...
}
```

> 详细测试在实现时根据 `p2p.go:2028-2042` 实际结构细化；目标是覆盖"首次 dial 失败 → 等 250ms → 重试 → 成功"路径。

- [ ] **Step 2: 跑测试，验证 RED**

```bash
cd /e/github.com/p2punch && go test ./internal/easyp2p -run TestSameLAN -v
```
Expected: FAIL — 首次 dial 失败后立即放弃，没有 250ms 重试。

- [ ] **Step 3: 最小实现 — 照抄上游 round==0 重试（纠偏）**

新增 3 helper（**照搬上游命名**，降低未来从 gonc pull 其它 fix 的冲突；CLAUDE.md 规则8）：
- `tcpActiveDialDelay(isClient, inSameLAN, lanProbeOnly) time.Duration`：`isClient || inSameLAN || lanProbeOnly` → 0；否则 2s（被动端延迟）
- `tcpUnsynchronizedSameLANRetryInterval = 250 * time.Millisecond`
- `tcpTraversalTimeout(round, inSameLAN, lanProbeOnly) time.Duration`：LANProbeOnly=5s / `round==0 && inSameLAN`=8s / 其它 25s

在 `Auto_P2P_TCP_NAT_Traversal`（`p2p.go:1769` 起函数体）：
- 新增标志 `unsynchronizedSameLAN := round == 0 && inSameLAN`（**直接照抄 `round==0`**，与 `!mqttRoundSynced` 等价，理由见 design §3.3 #2 纠偏；`round==0` 入口是 `Easy_P2P_LAN`，p2punch mode_lan 也走此路径）
- `timeoutMax` 从硬编码 int `25` 改为 `tcpTraversalTimeout(...)` 返回 `time.Duration`；删除 `p2p.go:1811-1813` 旧的 `if lanProbeEnabled && p2pInfo.LANProbeOnly { timeoutMax = 5 }`（吸收进 helper）
- 同 LAN direct dial 路径（`p2p.go:2028-2042`）单次改为 `for { ... }`：`tryConnect` 失败且 `unsynchronizedSameLAN` 时等 250ms 重试，受 8s timeoutMax 约束；workerChan 占用改 select 非阻塞（`attemptCtx.Done` / `workerChan`）

- [ ] **Step 4: 跑测试，验证 GREEN**

Expected: PASS.

- [ ] **Step 5: 移植 b019749 — accept 失败不终结 candidate**

`p2p.go:1925-1946` 的 `reportErr` 改：若 `inSameLAN`，把 candidate 标 `retryable` 而非 `terminal`，等到 round end 才终结。配套在 candidate struct 加 `retryable bool` 字段。

- [ ] **Step 6: 跑全量测试**

```bash
cd /e/github.com/p2punch && go test -race ./internal/easyp2p
```
Expected: ok.

- [ ] **Step 7: 提交**

```bash
cd /e/github.com/p2punch && git add internal/easyp2p/p2p.go internal/easyp2p/same_lan_retry_test.go
git commit -m "fix(easyp2p): backport gonc 1dda067 + b019749 — same-LAN TCP retry + retryable candidate"
```

---

### Task 3: gonc `957386d` — P2P role 稳定 + LAN probe 优雅

> **⚠️ 纠偏（尽调核实 `git show 957386d`）**：本 commit **不改 SelectRole**、cap 不是 `stable-role`/`lan-probe-retry`、行号非 2015-2024。原 plan 此处多处错误，按原描述"改 SelectRole"执行会**引入** yamux 配对 bug（违反硬约束 3）。实际是 additive 增强：通过 canonical 候选选择让两端拿镜像候选，SelectRole 在镜像输入下自然返回互补角色，**修复**多出口 yamux 撞车。

**Files:**
- Modify: `internal/easyp2p/p2p.go`（L460-536 candidate 选择；L1781-1788 `reportErr` 闭包；L400-403 cap 列表 append）
- Modify: `internal/easyp2p/lan_probe.go`（+2 行：新增 `CapCanonicalLANProbe` 常量）
- Add: `internal/easyp2p/role_stable_test.go`

**Interfaces（照搬上游命名，CLAUDE.md 规则8）：**
- 新增常量 `CapCanonicalLANProbe = "lan-probe-canonical-v2"`（lan_probe.go，紧邻已有 `CapLANProbe`）
- 新增 struct `lanProbeCandidate struct { info *P2PAddressInfo; localOrder, remoteOrder int }`
- 新增 func `buildBaseP2PCandidates(...)` —— 原 `Do_autoP2PEx2` 内 75 行嵌套循环抽出，保留**全部**合格 LAN-only 候选（旧版 `lanProbeAdded` 只留首个）
- 新增 func `canonicalLANProbeCandidateKey(info) string` —— 方向无关 key（`NATType NUL LAN NUL NAT` 字典序），两端算出同一 key
- 新增 func `selectLANProbeCandidate(candidates, peerSupportsCanonical) *P2PAddressInfo`
- 新增 const `lanProbeErrorGracePeriod = time.Second` + func `reportTraversalError(ctx, errCh, err, grace)`（ctx 感知宽限上报）
- **不改** SelectRole(L721)、不改 `PunchingAddressInfo.Caps` 字段(L286 已有)、不改 `LANProbeOnly` 字段

- [ ] **Step 1: 写失败测试 — canonical 镜像 + 旧 peer 兼容**

```go
// internal/easyp2p/role_stable_test.go
// TestCanonicalLANProbeSelectionKeepsPeerRolesComplementary:
//   多出口两端地址列表，验证 A 视角与 B 视角 selectLANProbeCandidate 互为镜像，
//   SelectRole 返回互补角色（一 true 一 false）
// TestCanonicalLANProbeSelectionFallsBackForOldPeer:
//   peerSupportsCanonical=false 时按 remoteOrder/localOrder 选（复现旧遍历序）
```

- [ ] **Step 2: 跑测试，验证 RED**

```bash
cd /e/github.com/p2punch && go test ./internal/easyp2p -run TestCanonical -v
```
Expected: FAIL — 新函数 undefined.

- [ ] **Step 3: 最小实现 — candidate canonical 选择（核心，修复 yamux 撞车）**

- `lan_probe.go` 新增 `CapCanonicalLANProbe` 常量
- `p2p.go` L400-403 cap 列表 append `CapCanonicalLANProbe`
- `p2p.go` L460-536：原嵌套循环替换为 `buildBaseP2PCandidates` + `selectLANProbeCandidate` + append；L464 加 `peerSupportsCanonicalLANProbe := hasCap(remotePayload.Caps, CapCanonicalLANProbe)`

- [ ] **Step 4: 跑测试，验证 GREEN**

Expected: PASS.

- [ ] **Step 5: 移植 LANProbeOnly 错误宽限（独立于 Step 3，可推迟）**

- 新增 `lanProbeErrorGracePeriod = 1s` + `reportTraversalError(ctx, errCh, err, grace)`
- `Auto_P2P_TCP_NAT_Traversal` 内 L1781-1788：`reportErr` 闭包改为调 `reportTraversalError(attemptCtx, errChan, err, errorGrace)`；LANProbeOnly 模式 `errorGrace = lanProbeErrorGracePeriod`，普通 `errorGrace = 0`
- 注意：宽限只延迟 errChan 上报，**不延长**既有 5s 总超时

- [ ] **Step 6: 跑全量测试**

```bash
cd /e/github.com/p2punch && go test -race ./internal/easyp2p ./internal/engine
```
Expected: ok. 硬约束 3（yamux 配对）不破——SelectRole 未动，canonical 反修复多出口撞车。

- [ ] **Step 7: 提交**

```bash
cd /e/github.com/p2punch && git add internal/easyp2p/p2p.go internal/easyp2p/lan_probe.go internal/easyp2p/role_stable_test.go
git commit -m "fix(easyp2p): backport gonc 957386d — canonical LAN probe candidate (fix multi-exit yamux role clash) + LAN probe error grace"
```

---

### Task 4: gonc `095cda2` + `81b38ac` + `6614609` — LAN punch 端口 lazy + 共享 terminal + mcast fallback

**Files:**
- Modify: `internal/easyp2p/lan.go`（`lan.go:411-414` `:422-423` lazy port；`lan.go:453-474` terminal port fail；`lan.go:218-249` mcast fallback）
- Add: `internal/easyp2p/lan_discovery_backport_test.go`

**Interfaces:**
- 新增：`lazyPunchPortSelector` 抽象
- 不引入新导出函数；保持 `lan.go` 现有导出

- [ ] **Step 1: 写失败测试 — peer 未发现时不调 GetFreePort**

```go
// internal/easyp2p/lan_discovery_backport_test.go
package easyp2p

import "testing"

func TestLanPunch_LazyPort_NoFreePortUntilPeer(t *testing.T) {
    // 期望：构造 LAN discovery 但未触发任何 peer 时，GetFreePort 调用计数 = 0
}
```

- [ ] **Step 2: 跑测试，验证 RED**

```bash
cd /e/github.com/p2punch && go test ./internal/easyp2p -run TestLanPunch -v
```
Expected: FAIL — 当前实现立即调 GetFreePort.

- [ ] **Step 3: 移植 095cda2 — lazy port**

`lan.go:411-414` 改为：
```go
// 删除立即 GetFreePort；改 lazy：在 lanPunchPortFor(peer) 时才分配
```

- [ ] **Step 4: 跑测试，验证 GREEN（部分）**

Expected: lazy port 测试 PASS；terminal / mcast 仍 RED.

- [ ] **Step 5: 移植 81b38ac — 共享端口 terminal**

`lan.go:453-474` 改：共享 `lazyPunchPortSelector` 返回 `ErrPortShared` 时立即 `reportErr` 终结，不等另一个 worker / timeout。

- [ ] **Step 6: 移植 6614609 — multicast fallback**

`lan.go:218-249` newLanMcast 改：枚举失败或无可用 iface 时，`JoinGroup(nil, &net.UDPAddr{IP: net.IPv4(224,0,0,251), Port: 5353})` 用系统默认。

- [ ] **Step 7: 跑全量测试**

```bash
cd /e/github.com/p2punch && go test -race ./internal/easyp2p
```
Expected: ok.

- [ ] **Step 8: 提交**

```bash
cd /e/github.com/p2punch && git add internal/easyp2p/lan.go internal/easyp2p/lan_discovery_backport_test.go
git commit -m "fix(easyp2p): backport gonc 095cda2 + 81b38ac + 6614609 — lazy LAN punch port, terminal port fail, multicast fallback"
```

---

### Task 5: 端到端验证 + 推送

**Files:** 仅运行既有测试与构建，不修改代码。

- [ ] **Step 1: 全量验证**

```bash
cd /e/github.com/p2punch && go test -race ./internal/...
cd /e/github.com/p2punch && go test ./cmd/relaysrv -run '^TestRelay_|^TestSTUN_'
cd /e/github.com/p2punch/cmd/desktop/frontend && npm test
cd /e/github.com/p2punch/cmd/cli/frontend && npm run build
cd /e/github.com/p2punch/cmd/desktop/frontend && npm run build
```
Expected: 全部按既有约定通过；relaysrv 公共 MQTT 集成测试允许失败（与本计划无关）。

- [ ] **Step 2: 端到端（同 LAN 手工测试，需 2 台机器）**

不在本计划自动跑；列入交付"未覆盖点"。

- [ ] **Step 3: 推送**

```bash
cd /e/github.com/p2punch && git push origin master
cd /e/github.com/p2punch && git fetch origin master --quiet && git status --short --branch
```
Expected: `master...origin/master` 一致；`reasonix.toml` 仍 untracked.

- [ ] **Step 4: 交付总结**

按 CLAUDE.md §7 格式：改动总结 + 验证命令结果 + 风险 + 未覆盖点（同 LAN 端到端需 2 台机器，本轮未跑）。
