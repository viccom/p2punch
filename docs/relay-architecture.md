# p2punch Relay 架构与实现状态

> 最后更新：2026-07-23 ｜ 分支：`feature/relay` ｜ 状态：v4-relay 已可用（10s 断连 bug 已修复）

Relay 是 p2punch 在 P2P 直连（`udp-v4`/`udp-v6`/`tcp-*`/`lan`）全部失败后的**兜底中转**。
设计目标三个：轻量、高并发、看不见明文。

核心三句话：

1. **零状态 token 配对** —— relay 不知道 room，只按 token 把两两 TCP 配对
2. **`io.Copy` 透明透传** —— 配对后纯字节转发，不解密、不感知多路复用
3. **端到端加密** —— TLS-PSK（ECDHE 派生），relay 看不到任何明文

---

## 1. 端到端数据流

```
A (p2punch)                         relay (VPS)                         B (p2punch)
   │                                   │                                   │
   │ ─────── MQTT 信令（不经 relay）─────── MQTT 信令 ────────────────────── │
   │          交换 ECDHE(P-256) 公钥      │       交换 ECDHE(P-256) 公钥      │
   │ ◀═══════ 两端派生相同 sharedKey ═══▶│◀════ sharedKey ═══════════════════│
   │   HKDF → token (32 hex)            │           HKDF → token (32 hex)   │
   │                                   │                                   │
   │ ─── TCP dial relay ──────────────▶│◀──────────── TCP dial relay ───── │
   │ ─── "RELAY <token>\n" ───────────▶│◀────────── "RELAY <token>\n" ──── │
   │ ◀── "RELAY_READY\n" ──────────────│──────────── "RELAY_READY\n" ────▶ │
   │                                   │                                   │
   │ ══════ TLS-PSK 握手（端到端）════▶│◀═════ TLS-PSK 握手 ═══════════════ │
   │          relay io.Copy 透传字节    │           relay 看到的只是密文字节  │
   │ ◀══════ yamux / 心跳 / 数据 ══════│═══════════ yamux / 心跳 / 数据 ══▶ │
```

relay 只在配对阶段读首行（`RELAY <token>`），之后这条 TCP 就是裸字节流，relay 不再解析。

---

## 2. 六问详解

### Q1. relay 如何识别同一 room 的 p2punch

**relay 根本不知道 room 的存在**，它只认 token。同 room 是被 ECDHE+HKDF 折叠进 token 的，room 概念只活在 MQTT 信令层：

- 两端用相同 `room` 连 MQTT broker，在 topic salt 含 room 的 `p2punch-relay-keyx` 上互换 ECDHE 公钥（`relay_keyx.go:37`）
- 各自 `DeriveSharedKey` 派生相同的 `sharedKey`（`relay_keyx.go:52`）
- `HKDF-SHA256(sharedKey, "p2punch-relay-pairing-v1")[:16]`（`relay_keyx.go:63`）→ hex 编码 = 32 字符 token（`relay_keyx.go:67`）
- 两端 dial relay 发 `RELAY <同一个 token>`，relay 用 token 作 key 在 `pending` map 配对

即：**同 room → 相同 sharedKey → 相同 token → relay 配对成功**。relay 看到的只是"两个相同字符串"。

### Q2. p2punch 连接 relay 携带了什么

**没有结构体，纯文本一行协议**（`mode_v4_relay.go:49`）：

```
RELAY 7014b3c197d8627ea887f73873394975\n
       └──────── 32 hex 字符 token ────────┘
```

relay 侧 `readLineStrict` 逐字节读到 `\n`（`main.go:205`），按空格切两段，第二段即 token。**没有房间名、用户名、节点 ID、版本号、认证字段** —— token 是唯一载荷。

配对成功后 relay 回 `RELAY_READY\n`，之后这条 TCP 就是裸字节流（紧随的是 TLS ClientHello），relay 不再解析。

### Q3. relay 如何扛上千 p2punch 并发

| 手段 | 代码位置 | 作用 |
|------|----------|------|
| 提升 fd 上限到 65535 | `raiseFDLimit(FDTarget)` `main.go:42`，实测 VPS 到 1048575 | 每 session=2 conn，万级 session 需 2 万 fd，Linux 默认 1024 会 EMFILE |
| 动态降级上限 | `maxSessions = fdLimit/3` `main.go:48-56` | 防 fd 耗尽，日志显示 `max sessions=10000` |
| 每 session 仅 2 goroutine | `relay.go:60-62`（a→b / b→a 各一） | goroutine 4KB 栈起，2 万并发无压力 |
| `sync.Pool` 复用 32KB buffer | `relayBufPool` `relay.go:40` | 避免每 session 分配，降 GC |
| `io.Copy` 走 Linux splice 零拷贝 | `TCPConn.ReadFrom` 内核态 | 万级带宽转发几乎不吃 CPU |
| 锁粒度极小 | `mu` 只护 `pending`/`active` map 增删 `relay.go:140` | io.Copy 路径**完全无锁**（纯 conn.Read/Write） |
| 零状态 | 配对后立即 `delete(pending)` `relay.go:163` | relay 不留会话内容，map 项数 = 活跃数 |
| 30s TCP KeepAlive | `SetKeepAlivePeriod` `main.go:109` | 回收半死连接 |

### Q4. 一个 room 出现超过 2 个 p2punch

relay 不知 room，**只按 token 两两配对**（`RequestRelay` `relay.go:139`）：

- 第 1 个同 token：`pending[token]=conn1`，等待
- 第 2 个：命中 pending → 配对(conn1,conn2) → **`delete(pending[token])`** → 启动 io.Copy
- 第 3 个：pending 已删 → **成为新 pending**，等第 4 个
- 第 4 个：与第 3 个配对

即同 token 多连接**两两配对**（1-2、3-4…），奇数时最后一个 pending 到 **2min 超时**被清（`relayPendingTimeout` `relay.go:38`）。

正常不会触发：MQTT 房间机制保证同 room 同时只有 2 端，token 又绑定 ECDHE。**风险来自第 3 者拿到 token 抢配对**（见 Q5）。

### Q5. relay 是否有 token、拒非法连接

**没有认证。relay 不验证 token 合法性** —— 任何字符串都是合法 token，relay 只做"同 token 两两配对"。token 是**配对混淆 key，不是访问凭证**：

- token = HKDF(ECDHE) 16 字节，**2¹²⁸ 随机性，无法穷举猜测**
- 但 token **明文走 TCP**（`RELAY <token>` 无加密），不是秘密
- relay 没有：白名单、IP 限制、客户端证书、HMAC 签名、时效校验、速率限制

**安全性完全靠端到端加密兜底**：relay 只 io.Copy 字节流，两端 TLS-PSK（PSK=ECDHE sharedKey，relay 不知道）。即使攻击者抢到配对：

- **无法窃听/篡改**：没有 sharedKey，TLS 握手必失败
- **能造成 DoS**：抓包拿到 token，赶在真对端前连入抢配对 → 真正另一端连不上或被错配

威胁模型：**信任网络上的被动观察者，防不住主动抢配对 DoS**。

### Q6. 带宽限制 / 单连接 vs 多连接

- **带宽限制：当前没有**。`io.Copy` 全速转发，只受 VPS 网卡和 TCP 拥塞控制约束。代码**预留了扩展点**（`RelayStats` 已统计 `total_bytes` `relay.go:199`，可在 conn 外包 token-bucket 限速），未实现。
- **单连接**：一个 p2punch 到 relay **只有一条 TCP**。`mode_v4_relay.go:45` 只 `net.DialTimeout` 一次。
  - **多路复用在客户端 yamux 层**完成：这一条 TCP 上跑多条 yamux stream（心跳/消息/文件/测速/隧道），relay 完全不感知，只看到一条无结构字节流。
  - relay 一个 session = **恰好 2 条 TCP**（两端各 1），双向 io.Copy。
  - 同一 p2punch 不会对 relay 开多 TCP，除非断线重连（每次 = 新 token 配对 = 新 session 新 TCP）。

---

## 3. 文件清单

| 文件 | 职责 |
|------|------|
| `cmd/relaysrv/main.go` | 入口：fd 提升 → RelayManager → 可选 STUN/admin → accept 循环 → `handle`（读首行+配对） |
| `cmd/relaysrv/relay.go` | `RelayManager`：`RequestRelay` 配对、`relaySession.run` 双向 io.Copy、`Snapshot` 监控 |
| `cmd/relaysrv/relay_fdlimit_unix.go` | `raiseFDLimit`（Linux/macOS RLIMIT_NOFILE） |
| `cmd/relaysrv/relay_fdlimit_windows.go` | Windows 占位（无 fd 限制概念） |
| `cmd/relaysrv/stun.go` | 可选内嵌 STUN UDP 响应器（`-stun`） |
| `cmd/relaysrv/e2e_test.go` | 端到端配对/透传测试（`-short` 跳过） |
| `internal/easyp2p/relay_keyx.go` | `ExchangeRelayKey`（MQTT ECDHE）+ `RelayPairingToken`（HKDF token 派生） |
| `internal/engine/mode_v4_relay.go` | `ModeV4Relay`：MQTT keyx → token → dial relay → `RELAY` → `secureUpgrade`(TLS) |

---

## 4. 关键实现细节与不变量

- **`readLineStrict` 必须清除 deadline**（`main.go:208`）：读首行设 10s `ReadDeadline` 防 slowloris，**`defer` 清除**，否则配对后 io.Copy 在 10s 后 `i/o timeout` 强制断两端（此 bug 曾导致 v4-relay 每 10s 必断，已修复，提交 `d44b701`）。
- **`readRelayReply` 逐字节读**（`mode_v4_relay.go:79`）：避免 `bufio.Reader` 预读吞掉紧随 `RELAY_READY` 到达的 TLS ClientHello 字节。
- **handle 的 `transferred` 标志**（`main.go:152`）：配对成功后 conn 所有权离开 handle，`defer` 不再关闭，避免与 io.Copy 双关。
- **`WaitGroup.Add` 必须在 `go handle` 之前**（`main.go:113`）：否则 graceful shutdown 的 `Wait` 可能在未调度的 goroutine 前返回。
- **io.Copy 用 splice 零拷贝**：`TCPConn.ReadFrom` 走内核 splice，万级转发 CPU 近乎为零。

---

## 5. 已知局限（待扩展，见 `relay-roadmap.md`）

1. **无认证**：token 明文，可抓包重放/抢配对（DoS，但端到端加密防窃听）
2. **无限速**：relay 全速转发，VPS 带宽成本不受控
3. **无 token 时效**：同一 token 永久有效（直到下次 ECDHE 换 key）
4. **无 per-IP 限流**：单 IP 可开大量连接耗 fd
5. **无抢配对防护**：第 3 者拿到 token 能与真端竞争配对
6. **监控单薄**：仅 `/stats` JSON 快照，无时序/Prometheus

扩展方向见 [`docs/relay-roadmap.md`](./relay-roadmap.md)。
