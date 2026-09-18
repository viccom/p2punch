# p2punch gonc 同步设计 spec

> **日期**：2026-07-24  
> **状态**：尽调完成，待用户评审后进入实施计划  
> **范围**：`internal/easyp2p/` / `internal/netx/` / `internal/secure/` 三包从 gonc main 同步选定的 bug 修复  
> **不修改**：`internal/session/` / `internal/engine/` / `internal/crypto/` / `internal/tunnel/` / `cmd/**` / 前端；不重排 p2punch 自研模式编排

---

## 1. 背景

`p2punch` 在 commit `5f5851b`（2026-07-21）从 [gonc](https://github.com/threatexpert/p2p-gonc) fork 了 `easyp2p`/`netx`/`secure` 三包。**fork point = gonc `c366478`（fix: make P2P cancellation and handoff reliable）**——经行数（p2p.go 2497/2498、lan.go 782/782、mqtt 599/599）+ 代码特征（fork 不含 `DetectNATAddressInfoContext`/lazy port/`JoinGroup(nil`）双重验证。gonc 的 author date 因历史 rebase 不可靠（如 396c266 标注 07-17 但实际在 c366478 之后），以代码内容为准。`p2punch` 在 fork 基础上做了大量应用层改造（新增 `v6_direct.go` / `relay_keyx.go`，5 模式编排，yamux 统一后端），与上游分叉明显：

```
                    gonc main    p2punch fork   diff
easyp2p/p2p.go        2730        2504         5234
easyp2p/stun.go       ~280        ~530         1473
easyp2p/lan.go        ~600        ~700         1659
netx/UDPSession.go   ~600        ~700         1294
```

本次只对**有明确 bug 修复价值**的 gonc 提交做选择性移植，**不**做整文件覆盖、**不**同步纯重构 / 上游 apps 编排 / 上游独有测试。

## 2. 目标 / 非目标

### 2.1 目标

按以下顺序移植 7 个 commit（4 个 must + 3 个 should）：

| 顺序 | 提交 | 类别 | 修复点 |
|-----|------|------|--------|
| 1 | `396c266` propagate cancellation through P2P setup | **must** | 取消时不再卡到 broker/STUN timeout |
| 2 | `1dda067` retry unsynchronized same-LAN TCP dialing | **must** | 同 LAN 未经过 MQTT sync 时 listener 不会永远错过 dial |
| 3 | `b019749` keep same-LAN TCP candidates retryable | **must** | accept 瞬时错误不再终止 candidate |
| 4 | `957386d` stabilize P2P role sync and LAN probe | **must** | 多出口下两端选择镜像 candidate + capability 协商 |
| 5 | `095cda2` defer LAN punch port selection | **should** | 端口推迟选择，避免被动等待无谓失败 |
| 6 | `81b38ac` make LAN punch port failures terminal | **should** | 共享端口错误立即结束（依赖 #5） |
| 7 | `6614609` fall back to system multicast interface | **should** | restricted/netlink 环境下 LAN discovery 仍可用 |

附加可选（不强求合并）：`b022623` / `f71eac2`。

### 2.2 非目标

- **拒绝** `9d6f131` consolidate public IP STUN queries — 触碰硬约束 5（STUN 国内公共优先 / 首响应）
- **拒绝** `c267e8b` / `dfaa349` Easy P2P options API 重构 — 大范围 churn 调用方，无 bug 修复收益
- **拒绝** `4ee80ba` timed speed test — 涉及 graceful close，触碰硬约束 6
- **拒绝** 上游 `apps/nc.go` 编排改动（`29a7ccc` 等）— p2punch 用自研 `engine.secureUpgrade` 顺序策略
- 不动 `internal/netx` / `internal/secure`：本次尽调发现这两包功能基本对齐，`p2punch/netx/udp_bridge.go` 已显式标注"easyp2p 不用 udp_bridge"
- 不新增 dep、不动 wails 桥接、不动前端
- 不改 Go 版本、构建脚本、CI

## 3. 设计

### 3.1 模块边界

| 文件 | 改动 | 风险等级 |
|------|------|---------|
| `internal/easyp2p/p2p.go` | 4 处：#1 (DetectNATAddressInfo 加 ctx) / #2-#4 (同 LAN TCP 路径) | 中 |
| `internal/easyp2p/stun.go` | 1 处：#1 (`context.Background()` → ctx) | 低 |
| `internal/easyp2p/mqtt_signal.go` | 1 处：#1 (token.Wait() 加 ctx-aware) | 低 |
| `internal/easyp2p/lan.go` | 3 处：#5 lazy port + #6 共享端口 terminal + #7 multicast fallback | 中 |
| 测试文件 | 新增 `p2punch/internal/easyp2p/*_backport_test.go` 覆盖关键分支 | 低 |

### 3.2 数据流（不变量）

硬约束（`CLAUDE.md` §3.2）保持不变：

1. UDP 打洞 socket **connected**，不重绑 unconnected — lazy port 选择后仍必须返回 connected conn
2. secure 配置按传输类型不变
3. yamux Client/Server 必须配对 — `957386d` 必须含 capability 协商
4. StreamMux 接口统一不变
5. **STUN 国内公共优先 / 首响应不变** — 不移植 `9d6f131`
6. secure.NegotiatedConn.Close 级联关闭不变
7. 重连退避 5/10/20/40/60s 不变
8. room 校验规则不变

### 3.3 每个 commit 的移植策略

#### 1. `396c266` — cancellation 贯穿整个 P2P setup

- **新增 ctx 版本**：`DetectNATAddressInfoContext` / `GetPublicIPsContext` / `GetNetworksPublicIPsContext`，保留旧 API（内部转发到 ctx 版本）以不破坏现有调用方
- **替换调用点**：
  - `internal/easyp2p/p2p.go:304` — `DetectNATAddressInfo` → `DetectNATAddressInfoContext(ctx, ...)`
  - `internal/easyp2p/p2p.go:397` — 同上
  - `internal/easyp2p/stun.go:66` / `:357` — `context.Background()` → ctx
  - `internal/easyp2p/mqtt_signal.go:197` / `:338` / `:414` — `token.Wait()` 改 ctx-aware（`select { case <-ctx.Done(): return err; case <-done: }`）
- **不变量保护**：保留 STUNServers 顺序 + 首响应语义
- **测试**：新增 `ctx_cancel_test.go` 覆盖取消时立即返回（不等到 broker timeout）

#### 2. `1dda067` — 同 LAN TCP unsynchronized 重试

- **移植点**：`internal/easyp2p/p2p.go:2028-2042`（同 LAN direct dial 单次）+ 新增 3 helper（`tcpActiveDialDelay`/`tcpUnsynchronizedSameLANRetryInterval=250ms`/`tcpTraversalTimeout`）
- **关键适配（纠偏）**：`round == 0` **可直接照抄**。`round==0` 的真正入口是 `Easy_P2P_LAN`（直接传 0，p2punch `mode_lan.go:18` 也走此路径）；`p2p.go:886-888` 的 `round += 1` 是 fork point c366478 本身就有（非 p2punch 偏差），只作用于 `Easy_P2P_MP` 主入口（round≥1，MQTT 已同步）。`!mqttRoundSynced` 与 `round==0` 语义等价（p2p.go:1803-1808 `if round > 0 { Mqtt_P2P_Round_Sync }`），但照抄 `round==0` 更贴合上游、未来 merge 更顺（CLAUDE.md 规则8）。原 spec "不能机械照抄" 判断不准确。
- **测试**：gonc 配套 `p2p_tcp_delay_test.go`（unsynchronized 重试场景），p2punch 已有 `runTCPTraversal` helper 可复用

#### 3. `b019749` — 同 LAN TCP candidate 保持可重试

- **移植点**：`internal/easyp2p/p2p.go:1925-1946`
- **关键改动**：accept 失败时不再 `reportErr` 终结 candidate；若 `inSameLAN` 标记，candidate 保留至 round end
- **测试**：mock accept 首次失败、第二次成功的场景

#### 4. `957386d` — P2P role 稳定 + LAN probe

> **⚠️ 重要纠偏（尽调核实 `git show 957386d`）**：本 commit **不改 `SelectRole`**（L721 逐字节不变），新增 cap 也不是 `stable-role`/`lan-probe-retry`。原 spec 此处 4 处描述错误，按原描述"改 SelectRole 为 metric 字典序"执行会**引入** yamux 配对 bug（违反硬约束 3）。实际是增强（additive），非重构。

- **移植点**：
  - `internal/easyp2p/p2p.go:460-536`（candidate 选择：原 75 行嵌套循环抽出为 `buildBaseP2PCandidates` + `selectLANProbeCandidate`，保留**全部**合格 LAN-only 候选）
  - `internal/easyp2p/p2p.go:1781-1788`（`reportErr` 闭包改为 `reportTraversalError` + LANProbeOnly 1s grace）
  - `internal/easyp2p/lan_probe.go`（+2 行：新增 `CapCanonicalLANProbe = "lan-probe-canonical-v2"` 常量）
  - **不改** `SelectRole`(L721)、不改 `shouldTryLANProbe`、不改 `LANProbeOnly` 字段
- **关键改动**：
  - candidate canonical 选择：方向无关 key `canonicalLANProbeCandidateKey`（`NATType NUL LAN NUL NAT` 字典序），两端选出**镜像候选**；旧 peer（无 cap）按 `remoteOrder/localOrder` 复现旧遍历序，兼容降级
  - capability 协商：**单一 cap** `lan-probe-canonical-v2`；`peerSupportsCanonicalLANProbe := hasCap(remotePayload.Caps, CapCanonicalLANProbe)` 传入 `selectLANProbeCandidate`
  - LANProbeOnly 错误宽限：`lanProbeErrorGracePeriod = 1s`，出站 dial 失败后给入站 listener 最多 1s 窗口赢回；普通候选 grace=0 行为不变
- **role 修复机理（间接，关键）**：canonical 选择让两端拿镜像候选 → `SelectRole` 的 `strings.Compare(LocalLAN+LocalNAT, RemoteLAN+RemoteNAT)` 在镜像输入下自然返回互补角色 → **修复多出口 yamux 角色撞车**。SelectRole 本身不动，硬约束 3 不破反修。
- **独立可移植**：不依赖 396c266/1dda067/b019749（不同函数/代码块）；符号依赖（`P2PAddressInfo`/`CompareP2PAddresses`/`SelectRole`/`bothPrivateLAN` 等）p2punch 全部已有
- **与自研正交**：v6 用 engine 层地址字典序定角色（不经 `Do_autoP2PEx2`），v4-relay 用 `relay_keyx.go` 独立路径；LANProbeOnly 仅影响 tcp-v4
- **测试**：`p2p_candidate_test.go`（canonical 镜像 + 旧 peer 兼容）+ `p2p_context_test.go`（LANProbeOnly grace 端到端）+ `p2p_tcp_delay_test.go`（`reportTraversalError` grace/ctx 单测）；测试 helper（`reserveTCPAddrPair`/`runTCPTraversal` 等）若 p2punch 缺失则该用例可跳过并标注，核心修复不依赖测试存在

#### 5. `095cda2` — LAN punch 端口 lazy 选择

- **移植点**：`internal/easyp2p/lan.go:411-414` / `:422-423`
- **关键改动**：移除 peer 发现前的 `GetFreePort` 调用；改 lazy 模式：peer 命中后再分配端口
- **不变量保护**：最终 socket 仍必须是 connected UDP conn（硬约束 1）

#### 6. `81b38ac` — LAN punch 端口失败 terminal

- **移植点**：`internal/easyp2p/lan.go:453-474` (worker 错误处理)
- **关键改动**：共享端口错误立即结束（不再等另一个 worker / timeout）
- **依赖**：必须先移植 #5

#### 7. `6614609` — 系统多播接口 fallback

- **移植点**：`internal/easyp2p/lan.go:218-249` (newLanMcast)
- **关键改动**：枚举失败或无 usable iface 时，`JoinGroup(nil, ...)` fallback 到系统默认

### 3.4 测试策略

每移植 1 个 commit 配套 1 个测试文件（`p2punch/internal/easyp2p/<topic>_backport_test.go`）：

- 用 `package easyp2p` 内单测
- 关键 mock：`net.PacketConn` 桩（lazy port + accept 重试用）、`mqtt.Subscribe/Publisher` 桩（cancellation 用）
- 必须跑：`go test -race ./internal/easyp2p ./internal/netx ./internal/secure`
- 端到端（仅本地 LAN 模式）：两台机器同子网跑一遍 Connect 验证 `957386d` + `1dda067` + `b019749` 不退化

### 3.5 风险与回退

- **风险 1：移植 `957386d` 时 capability 协商不完整**  
  缓解：测试覆盖 capability 列表不对称场景；新 peer 默认 capability 为空（兼容旧 peer）
- **风险 2：lazy port 选择后 connected socket 语义漂移**  
  缓解：移植后端到端测试必须包含 connected socket 行为（硬约束 1）
- **风险 3：cancellation 改 ctx-aware 后第三方调用方回归**  
  缓解：保留旧 API（内部转发到 ctx 版本），分两步：先加新 API，再迁调用方
- **回退**：每个 commit 独立可 revert；按提交顺序合并时若某 commit 引起 `go test` 失败，立即停止后续 commit

## 4. 验收标准

1. 7 个 commit 按序合并后 `go test -race ./internal/...` 全 ok
2. 7 个 commit 按序合并后 `go test ./cmd/relaysrv -run '^TestRelay_|^TestSTUN_'` 全 ok（公共 MQTT 集成测试仍允许失败，按既有约定）
3. 端到端：两台同 LAN 机器跑 Connect，验证 LAN 模式仍能在 5s 内建立
4. 端到端：手动取消连接时，客户端 1s 内退出（不等 broker timeout）
5. 既有 `p2punch/internal/easyp2p/*_test.go` 全部仍 ok
6. 硬约束 8 条不破

## 5. 后续可能（不在本次范围）

- `b022623` prefer ready LAN worker errors
- `f71eac2` signaling 日志改进
- `internal/netx` 进一步合并（UDPConn / bufconn）
- `internal/secure` yamux 窗口与上游对比
