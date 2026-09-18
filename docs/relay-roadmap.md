# Relay 扩展路线图

> 基于 [`docs/relay-architecture.md`](./relay-architecture.md) 描述的当前实现状态，研究下一步值得做的扩展。
> 选取标准：**轻量**、**兼顾现有架构**、**收益清晰**。

---

## 0. 设计红线（不能破坏的）

当前 relay 的价值来自四个特性，任何扩展都不得破坏：

| 特性 | 含义 | 破坏它的后果 |
|------|------|--------------|
| **零状态** | relay 不持久化会话/room/用户，只维护瞬时 `pending`/`active` map | 引入共享状态 → 无法单进程扛并发、运维复杂化 |
| **透明透传** | relay 不解析配对后的字节流 | 破坏传输层无关性（未来换 yamux/quic 要同步改 relay） |
| **端到端加密** | relay 不持 sharedKey，看不到明文 | relay 变成可信方，违背"中转不可信"的安全模型 |
| **token 配对** | 单一原语（同 token 两两配对），协议一行 | 协议复杂化 → client/relay 耦合加深 |

**因此本路线图排除**：多 relay 集群（破坏零状态）、relay 解密/深度包检测（破坏透传+E2E）、relay 感知 yamux（破坏透传）。见 §4。

---

## 1. 扩展候选（按优先级）

### ★ P1 ｜ 限速（token bucket，per session 或全局）

**动机**：当前 `io.Copy` 全速转发（Q6），一个高速文件传输可占满 VPS 带宽，影响其他 session 与直连用户。VPS 按量计费时成本不受控。

**方案**：在 `relaySession.copy()` 的读写路径包一层令牌桶，不影响透传语义。

```go
// relay.go — copy() 内
func (s *relaySession) copy(dst, src net.Conn, counter *uint64, direction string) {
    buf := ...
    var r io.Reader = src
    if s.limiter != nil {            // per-session 限速
        r = &rateLimiterReader{r: src, lim: s.limiter}
    }
    n, err := io.CopyBuffer(dst, r, buf)   // dst 也可同样包限速写
    ...
}
```

- **实现量**：~30 行（手写令牌桶）或直接 `golang.org/x/time/rate`（更标准，已是 Go 团队子仓）
- **配置**：CLI flag `-rate-limit`（如 `10MB/s`，0=不限）、可选 `-per-session-rate`
- **架构影响**：**零** —— 透传语义不变，仅在读侧加节流
- **复杂度**：低
- **风险**：限速过低会拖慢正常传输；建议默认关闭，按需开启

### ★ P2 ｜ per-IP 并发连接限制

**动机**：relay 当前只限总 session 数（`maxSessions`）和总 pending 数（`maxPending`），**不限单 IP**。恶意/异常客户端可从单 IP 开大量连接耗 fd、占满 pending 队列（Q4/Q5）。

**方案**：handle 入口按 `RemoteAddr().IP` 计数，超阈值拒绝（发 `ERROR rate limit` 后关 conn）。

```go
// main.go — accept 循环拿到 conn 后
ip := remoteIP(conn)
if !m.admitIP(ip) {           // 超限
    fmt.Fprintln(conn, "ERROR too many connections from your IP")
    conn.Close()
    continue
}
defer m.releaseIP(ip)
```

- **实现量**：~25 行（`map[string]int` + mu，或 `sync.Map`）
- **架构影响**：relay 增加 per-IP 计数状态 —— **轻微破坏零状态**，但这是运维必需的反滥用状态，可接受（与现有 pending/active map 同性质，都是瞬时计数）
- **复杂度**：低
- **风险**：运营商级 NAT（CGNAT）下多用户共用公网 IP，阈值需放宽（如 50-100）

### ★ P3 ｜ token 时间窗轮换（防长期重放）

**动机**：token 明文走 TCP（Q5），被被动观察者抓包后可**长期**重放/抢配对。当前 token 永久有效（直到下次 ECDHE）。

**方案**：token 派生加入时间因子，**relay 完全不用改**，纯 client 侧。

```go
// relay_keyx.go — RelayPairingToken 改为含时间窗
func RelayPairingToken(sharedKey *[32]byte) (string, error) {
    hour := time.Now().Unix() / 3600          // 1 小时窗
    info := fmt.Sprintf("p2punch-relay-pairing-v1-%d", hour)
    t, err := crypto.DeriveKey(string(sharedKey[:]), info)
    ...
    return hex.EncodeToString((*t)[:16]), nil
}
```

- **实现量**：~5 行（改 `RelayPairingToken` 的 info 串）
- **架构影响**：**零** —— relay 仍零状态配对，两端同一窗口 token 相同，跨窗口自然失效
- **复杂度**：极低
- **风险**：窗口边界重连时两端时钟差可能导致 token 错位（一端在新窗、一端在旧窗）。缓解：两端都尝试**当前窗 + 上一窗**两个 token（client 发两次配对），或用更大窗口（天）+ 容忍重叠。这是唯一需要权衡的点。

### P4 ｜ Prometheus 监控指标

**动机**：当前仅 `/stats` JSON 快照（active/pending/total），无时序、无延迟分布。运维需接告警。

**方案**：admin HTTP 加 `/metrics`（Prometheus exposition format），暴露：

- `relay_active_sessions`（gauge）
- `relay_session_duration_seconds`（histogram）
- `relay_bytes_total{direction}`（counter，已有 `totalBytes`）
- `relay_pairing_failures_total`（counter）

- **实现量**：~40 行（`prometheus/client_golang`，需加依赖；或手写文本格式省依赖）
- **架构影响**：**零** —— 只读统计，不碰数据路径
- **复杂度**：低-中
- **风险**：加 `client_golang` 依赖（~100KB，可接受）；或手写文本格式更轻

### P5 ｜ pending 配对来源绑定（弱，可选）

**动机**：防第 3 者抢配对（Q4/Q5）。

**方案**：第一端 pending 时记录来源 IP；第二端配对时校验"非同 IP"或"符合预期"。

- **架构影响**：relay pending 结构加字段
- **复杂度**：低
- **不推荐近期做**：relay 无 sharedKey，只能靠 IP，而 **NAT 后两端可能同公网 IP**（同企业 NAT/同 CGNAT），误伤概率高。真正解决抢配对需 relay 持有认证密钥，违背 E2E 模型。建议靠 P3（时间窗缩短重放窗口）+ P2（限 IP 并发）间接缓解。

---

## 2. 推荐路线

| 顺序 | 扩展 | 价值 | 复杂度 | 架构影响 | 何时做 |
|------|------|------|--------|----------|--------|
| 1 | **P1 限速** | 高（成本/公平） | 低 | 零 | relay 对外提供服务时立即 |
| 2 | **P2 per-IP 限流** | 中高（防 DoS） | 低 | 轻微（瞬时状态） | 同上 |
| 3 | **P3 token 时间窗** | 中（防长期重放） | 极低 | 零 | 任意时点，纯 client 改 |
| 4 | **P4 Prometheus** | 中（运维） | 低-中 | 零 | 接入告警系统时 |
| 5 | P5 来源绑定 | 低 | 低 | 轻 | 暂缓（IP 误伤） |

**核心判断**：P1 + P2 覆盖了"对外公开部署"最迫切的两个运维风险（带宽滥用、连接滥用），且都低复杂度、不破坏架构。P3 几乎零成本提升安全（缩短重放窗口）。这三项是性价比最高的下一步。

---

## 3. 实施注意事项

- **限速位置**：包在 `copy()` 的 **src 读侧**（`io.CopyBuffer(dst, r, buf)` 的 `r`），而非 dst 写侧 —— 读侧节流让发送方自然减速，比写侧丢弃更友好。
- **per-IP map 清理**：用 `defer releaseIP(ip)` 确保连接结束释放；额外起一个定时器清理僵尸条目（防 map 无界增长）。
- **token 时间窗的边界问题**：建议 client 在配对失败（pending 超时）后自动用上一窗口 token 重试一次，消化时钟差。
- **所有扩展都应 CLI flag 控制、默认值保守**（限速默认关、IP 限制默认高阈值），避免影响现有已验证可用的默认行为。
- **保持 `cmd/relaysrv` 单二进制**：不引入需要额外进程/外部存储（Redis/etcd）的依赖。

---

## 4. 明确不做（破坏红线的方向）

| 方向 | 为什么不做 |
|------|-----------|
| **多 relay 集群 / 共享 pending** | 破坏零状态；需 Redis/一致性哈希/分布式锁，违背"单进程轻量"定位。需要横向扩展时，应在前端做（DNS/LB 轮询多 relay 节点，client 逐个尝试），而非 relay 间共享状态。 |
| **relay 解密 / 深度包检测** | 破坏透传 + E2E 加密。relay 持 sharedKey 即成可信方，一旦 relay 被攻破全部会话暴露。当前"relay 不可信"是核心安全属性。 |
| **relay 感知 yamux / 多路复用** | 破坏透传。yamux 帧在 TLS 内，relay 根本看不见；强行感知需解密，回到上一条。 |
| **relay 主动探测/转发房间状态** | relay 不知 room（Q1），这是特性不是缺陷。房间匹配在 MQTT 信令层完成。 |
| **复杂认证（OAuth/账号体系）** | 违背"零基础设施 P2P"定位。token 配对 + E2E 加密已满足安全模型；如需强认证，方向是 token 加 HMAC 时效（P3 思路），而非引入账号系统。 |

---

## 5. 一句话总结

relay 当前形态适合**可信中转兜底**。面向不可信/公开部署，下一步只需 **P1 限速 + P2 per-IP 限流 + P3 token 时间窗** 三项轻量扩展（合计 ~60 行、零或轻微架构影响），即可覆盖带宽滥用、连接滥用、长期重放三类主要风险，且完全不触碰"零状态/透传/E2E"四条红线。
