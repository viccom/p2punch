# p2punch Relay 兜底设计（v4-relay mode + relaysrv）

> **状态**：设计稿（待审查 → 转 writing-plans 出实施计划）
> **日期**：2026-07-22
> **参考**：nattraversal signal server（STUN 响应器 + TCP relay io.Copy，已验证千级并发）；p2punch 现有 easyp2p / secure / engine 架构

---

## 1. Context

p2punch 当前是纯 P2P（modes: `lan`/`tcp-v6`/`udp-v6`/`udp-v4`/`tcp-v4`），信令走公共 MQTT broker，全程 ECDHE+TLS/DTLS+yamux 加密。在对称 NAT（symmetric NAT）、双方都硬 NAT 等场景下，所有直连/打洞 mode 可能全部失败，用户无路可走。

**目标**：引入 relay 兜底 —— 当用户显式选择 `v4-relay` 时，两端经一台自建 VPS relay server 中转，保证 100% 可连通（受 VPS 带宽限制）。

**设计原则**（用户明确）：参考 nattraversal 的 STUN/relay 功能与代码，**可用则用、不可用全新设计**，一切以适配 p2punch 现有架构为准。

**关键约束**：
- p2punch 信令是 MQTT（无状态消息总线），**不是** nattraversal 的持久 TCP signal server —— relay 不能复用信令 conn，必须独立 TCP server + 自带配对协议。
- p2punch 全程 ECDHE+TLS 加密 —— relay 数据面应端到端加密（relay 透传不解密），优于 nattraversal 的明文 relay。

---

## 2. 目标 / 非目标

### 目标
- 完整闭环：`cmd/relaysrv` 二进制（TCP relay 配对 + 内嵌 STUN）+ 客户端 `v4-relay` mode。
- 手选触发：`-modes v4-relay` 显式启用，不改 `DefaultModes`（纯 P2P 用户零影响）。
- ECDHE token 配对：relay server 零状态鉴权，不暴露 room。
- 端到端加密：relay 透传，两端在透传通道上 TLS 握手（PSK = ECDHE sharedKey）。
- 高并发：复用 nattraversal 已验证的 relay 设计（sync.Pool、无锁数据面、fd 自适应、pending 限流）。

### 非目标
- 默认链自动兜底（用户明确选手选触发）。
- 多 relay server 负载均衡 / 自动选择（单 `-relay` 地址足矣）。
- relay server 的 room/peer 管理 API（token 配对无 room 概念）。
- 基于 gonc `RelayPacketConn` 的 UDP relay 路线（gonc 无 server 实现，要从零造，复杂度高，弃）。

---

## 3. 决策记录

| 决策点 | 选定 | 理由 |
|---|---|---|
| 范围 | 完整闭环（server + mode + STUN） | 对标 nattraversal signal server 一并含 STUN+relay，一次到位 |
| 触发模型 | 手选显式（`-modes v4-relay`） | relay 是 VPS 资源，显式选择更可控；纯 P2P 用户零影响 |
| 配对标识 | ECDHE token（`HKDF(sharedKey,"p2punch-relay-pairing-v1")[:16]`） | 前向保密、随会话变、room 不出客户端、relay server 零状态 |
| IsClient 角色 | ECDHE 公钥字典序（`bytes.Compare(myPub,peerPub)<0`） | 两端 room 相同不能比 room；公钥两端必然不同，确定性互补 |
| relay 地址 | `-relay <host:port>` → `Deps.RelayServer` | 类比 `-signal`/`-stun`，单地址够 |
| STUN | relaysrv 可选内嵌（`-stun :3478`） | nattraversal startSTUN 自包含，移植零成本；非强制 |

---

## 4. 架构与数据流

```
A 端                               B 端
 │                                  │
 │═══ MQTT exchange (room=PSK) ════→│  ECDHE 公钥交换（AES 加密，room 派生密钥）
 │←═════════════════════════════════│
 │                                  │
 │ sharedKey = ECDH(myPriv,peerPub) │ sharedKey = ECDH(myPriv,peerPub)  两端一致
 │ token    = HKDF(sharedKey,"pair")│ token    = HKDF(sharedKey,"pair") 两端一致
 │ isClient = myPub < peerPub       │ isClient = myPub < peerPub        互补
 │                                  │
 │── TCP → relaysrv "RELAY <token>" │
 │                                  │── TCP → relaysrv "RELAY <token>"
 │      relaysrv 按 token 配对 → io.Copy 双向透传（不解密）           │
 │←────────── 透传通道 ─────────────→│
 │                                  │
 │ secureUpgrade(TLS PSK=sharedKey) │ secureUpgrade(TLS PSK=sharedKey)  端到端加密
 │ + yamux                          │ + yamux
 │←════════ secure session ════════→│
```

**关键不变量**：
- 两端 sharedKey 一致（ECDH）→ token 一致 → relay 能配对；TLS PSK 一致 → 握手成功。
- isClient 两端互补 → TLS/yamux 的 Client↔Server 配对天然成立。
- relay server 全程不接触 sharedKey/room/明文，只按 token 字符串配对 + io.Copy 字节流。

---

## 5. 组件规格

### 5.1 `cmd/relaysrv`（新增二进制）

**职责**：接受两端 TCP 连接，按 token 配对，io.Copy 双向透传；可选内嵌 STUN 响应器。

**main 流程**：
1. flag: `-relay :9999`（relay 监听）、`-stun :3478`（STUN，空=不启用）、`-admin 127.0.0.1:9998`（管理 API，空=不启用）。
2. `raiseFDLimit(65535)`（移植 nattraversal，Unix；Windows no-op）→ `maxSessions = min(fdLimit/3, DefaultMaxRelaySessions=10000)`，`maxPending` 同（nattraversal 同款：fd 不够时动态下调防 EMFILE）。
3. `NewRelayManager(maxSessions, maxPending)`。
4. （可选）`startSTUN(stunAddr)`。
5. （可选）admin HTTP：`/health`、`/stats`（active/pending/totalSessions/totalBytes）。
6. `net.Listen("tcp", relayAddr)` → accept 循环：每 conn `SetKeepAlive(true)` + `SetKeepAlivePeriod(30s)` → `go handle(conn)`。
7. SIGTERM/SIGINT → 关 listener + `handleWG.Wait()`（graceful，最多 10s）。

**handle(conn)**：
1. `readLineStrict` 读首行（10s 超时，防慢攻击）→ 期望 `RELAY <token>`。
2. `s.relay.RequestRelay(token, rawConn)` → 返回 `(paired, notify, err)`。
3. `err`（满/非法）→ `ERROR <msg>` + close。
4. `paired=false`（第一端，pending）→ `select { <-notify(配对成功): RELAY_READY + return; <-超时2min: ERROR timeout + close }`。
5. `paired=true`（第二端）→ `RELAY_READY` + return（conn 已转交 relaySession io.Copy）。
6. `transferred` 标志防止 defer 误关已转交的 conn（移植 nattraversal 同款）。

**RelayManager / relaySession**（**原样移植** nattraversal `relay.go`，改 room→token）：
- `pending map[string]*relayPending`（key = token）、`active map[string]*relaySession`。
- `relaySession.run`：2 goroutine 双向 `io.CopyBuffer`，`sync.Pool` 复用 32KB buffer，任一方向结束 → Close 两端 → 双向退出。
- 限流：`maxSessions`（默认 10000）、`maxPending`（默认 1000）。
- 监控：`totalSessions`/`totalBytes`（atomic）。
- `RelayPendingTimeout = 2 * time.Minute`（pending 超时防泄漏）。
- `RelayKeepAlivePeriod = 30 * time.Second`。

**文件**：
- `cmd/relaysrv/main.go`（~150 行：flag + 启动 + admin + handle + graceful）
- `cmd/relaysrv/relay.go`（移植 nattraversal，~230 行）
- `cmd/relaysrv/relay_fdlimit_unix.go` / `relay_fdlimit_windows.go`（移植，原样）
- `cmd/relaysrv/stun.go`（移植 startSTUN，~50 行）

### 5.2 `internal/easyp2p/relay_keyx.go`（新增薄封装）

**职责**：relay 专属 ECDHE 密钥交换，绕过 `Do_autoP2PEx2` 的地址配对（地址配对失败即 err，正是 relay 场景，故不复用）。

```go
// relayKeyExchange 是 MQTT 交换的公钥 payload（AES 加密由 MQTT_SecureExchangeWithSession 负责）。
type relayKeyExchange struct {
    PubKey string // base64(uncompressed P-256 public key, 65 字节)
}

// ExchangeRelayKey 通过 MQTT 交换 ECDHE 公钥，派生 sharedKey + 判定 isClient。
// 复用 MQTT_SecureExchangeWithSession（p2p.go:196）+ crypto.ECDHEKey。
// 模式参考 v6_direct.go:27-37（同款 signal session + EXMODE_mutual 交换，已验证可用）。
// 注意：用 crypto.ECDHEKey（crypto/ecdh + HKDF），与 Do_autoP2PEx2 的 ecdsa+ScalarMult 路径
// 不同，但产出 *[32]byte 兼容（secureUpgrade 只作 PSK 字节，不关心派生路径）。
// sessionUid = room（与现有 mode 一致，room 即 PSK）。
func ExchangeRelayKey(ctx context.Context, signal *MQTTSignalSession, sessionUid string, timeout time.Duration) (
    sharedKey *[crypto.KeyLen]byte, isClient bool, err error,
) {
    myKey, err := crypto.GenerateECDHEKey()
    if err != nil { return nil, false, err }
    myPub := myKey.PublicKeyBytes()
    payload := relayKeyExchange{PubKey: base64.StdEncoding.EncodeToString(myPub)}
    if err := signal.prepareTopic("p2punch-relay-keyx", sessionUid); err != nil { // 专属 topic salt
        return nil, false, err
    }
    remote, _, err := MQTT_SecureExchangeWithSession[relayKeyExchange](
        ctx, signal, EXMODE_mutual, payload,
        MQTT_GenerateClientID(TopicDesc_Signal, sessionUid, 0),
        "p2punch-relay-keyx", sessionUid, timeout, nil)
    if err != nil { return nil, false, err }
    peerPubBytes, err := base64.StdEncoding.DecodeString(remote.PubKey)
    if err != nil { return nil, false, fmt.Errorf("decode peer pubkey: %w", err) }
    peerPub, err := crypto.FromPublicKeyBytes(peerPubBytes)
    if err != nil { return nil, false, fmt.Errorf("parse peer pubkey: %w", err) }
    sharedKey, err = myKey.DeriveSharedKey(peerPub) // HKDF-SHA256 → *[32]byte
    if err != nil { return nil, false, err }
    isClient = bytes.Compare(myPub, peerPubBytes) < 0 // 公钥字典序，确定性互补
    return sharedKey, isClient, nil
}

// RelayPairingToken 从 sharedKey 派生 relay 配对 token（两端一致，relay server 零状态配对）。
// DeriveKey 返回 (*[32]byte, error)（HKDF-SHA256，key.go:17），取前 16 字节 hex = 32 字符。
func RelayPairingToken(sharedKey *[crypto.KeyLen]byte) (string, error) {
    t, err := crypto.DeriveKey(string(sharedKey[:]), "p2punch-relay-pairing-v1")
    if err != nil { return "", err }
    return hex.EncodeToString((*t)[:16]), nil
}
```

**文件**：`internal/easyp2p/relay_keyx.go`（~55 行）

### 5.3 `internal/engine/mode_v4_relay.go`（新增 mode）

```go
// ModeV4Relay: MQTT 换 ECDHE 密钥 → 派生 token → TCP 连 relaysrv 配对 → secureUpgrade(TLS) + yamux。
// 手选触发（-modes v4-relay），不进 DefaultModes。RelayServer 未配 → err。
func ModeV4Relay(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
    if deps.RelayServer == "" {
        return nil, nil, errors.New("v4-relay: no relay server configured (-relay)")
    }
    logw := logWriter(deps)

    // 1. MQTT 信令会话（room 即 sessionUid/PSK）
    signal, err := easyp2p.NewMQTTSignalSession(ctx,
        easyp2p.MQTT_GenerateClientID(easyp2p.TopicDesc_Signal, deps.Room, 0), "", logw)
    if err != nil { return nil, nil, fmt.Errorf("v4-relay mqtt: %w", err) }
    defer signal.Close()

    // 2. ECDHE 密钥交换 + isClient
    sharedKey, isClient, err := easyp2p.ExchangeRelayKey(ctx, signal, deps.Room, 25*time.Second)
    if err != nil { return nil, nil, fmt.Errorf("v4-relay keyx: %w", err) }

    // 3. 配对 token + TCP 连 relay
    token, err := easyp2p.RelayPairingToken(sharedKey)
    if err != nil { return nil, nil, fmt.Errorf("v4-relay token: %w", err) }
    tcpConn, err := net.DialTimeout("tcp", deps.RelayServer, 15*time.Second)
    if err != nil { return nil, nil, fmt.Errorf("v4-relay dial: %w", err) }
    fmt.Fprintf(tcpConn, "RELAY %s\n", token)
    line, err := readRelayReply(tcpConn, 130*time.Second) // 等 RELAY_READY（含 pending 2min 余量）
    if err != nil || !strings.HasPrefix(line, "RELAY_READY") {
        tcpConn.Close()
        return nil, nil, fmt.Errorf("v4-relay pair: %s (%v)", line, err)
    }
    transport.TuneTCPConn(tcpConn.(*net.TCPConn))

    // 4. secureUpgrade（TLS PSK=sharedKey + yamux，复用 mode_v4_tcp 路径）
    mux, err := secureUpgrade(ctx, tcpConn, sharedKey, isClient, false /*isUDP*/, logw)
    if err != nil {
        tcpConn.Close()
        return nil, nil, fmt.Errorf("v4-relay secure: %w", err)
    }
    return &session.Outcome{
        Mux: mux, IsClient: isClient,
        Local: tcpConn.LocalAddr(), Remote: tcpConn.RemoteAddr(),
    }, sharedKey, nil
}
```

**文件**：`internal/engine/mode_v4_relay.go`（~65 行）+ `readRelayReply` 辅助（~15 行，`bufio.NewReader`+`SetReadDeadline` 读首行）

### 5.4 engine 集成（改）

- `internal/engine/dep.go`：
  - `AllModes["v4-relay"] = true`
  - `DefaultModes` **不变**（`["lan","tcp-v6","udp-v6","udp-v4"]`）
  - `ParseModes` 接受 `v4-relay`（当前 `AllModes` 检查会自动放行；移除"p2punch has no relay"注释）
  - `Deps` 加 `RelayServer string`
- `internal/engine/registry.go`：`Registry["v4-relay"] = ModeV4Relay`

### 5.5 客户端入口（改 cmd/cli + cmd/desktop）

- flag：`-relay <host:port>`（空=不启用 v4-relay）
- config：`RelayServer string` 字段（cli.json / desktop.json）
- 传入 `Deps.RelayServer`（connection.go 构造 Deps 时）
- 前端 ConnectTab：MODE_LIST 加 `v4-relay`（label "Relay 中转"）

---

## 6. 协议规格（relaysrv 客户端协议）

```
Client → Server:  RELAY <token>\n        # token = 32 字符 hex
Server → Client:  RELAY_READY\n          # 配对成功，开始 io.Copy 透传
                  ERROR <msg>\n           # 失败（满 / pending 超时 / 非法）
```

- 配对成功后，server 不再解析协议，双向 io.Copy 透传至任一端断开。
- token 不匹配的两端永不配对（各自 pending 超时 2min → ERROR）。

---

## 7. 错误处理与边界

| 场景 | 处理 |
|---|---|
| `RelayServer` 未配 | mode 返回 err，上层（手选场景）连接失败并提示 |
| 两端 token 不一致（ECDHE 失败/对端未上线） | 各自 pending，2min 超时 → `ERROR relay timeout` |
| relay server session 满（`maxSessions`） | `ERROR relay full` |
| pending 满（`maxPending`，防攻击） | `ERROR relay pending full` |
| 一端断开 | io.Copy 结束 → Close 对端 → 双向 goroutine 退出（无泄漏） |
| 僵尸 conn（对端崩溃无 FIN） | TCP KeepAlive 30s 探测回收 |
| MQTT broker 不可达 | `ExchangeRelayKey` err → mode 失败（与现有 mode 一致） |
| relay server 重启 | session 断 → 客户端 runConnection 重连循环自愈（现有机制） |
| graceful shutdown | SIGTERM → 关 listener + handleWG.Wait（≤10s） |

---

## 8. 安全考量

- **配对 token**：`HKDF-SHA256(ECDHE sharedKey)[:16]`，前向保密，每次会话不同；relay server 零状态（不存 room/PSK），只按 token 配对，token 猜测难度 = ECDHE P-256 强度。
- **数据面加密**：relay server 纯 io.Copy 透传字节流，两端在透传通道上 TLS 握手（PSK = ECDHE sharedKey）→ **端到端加密，relay server 看不到明文**（优于 nattraversal 明文 relay）。
- **双层保护**：即使配对 token 被猜中（破 ECDHE，概率忽略），第三者与一端配对后，TLS 握手用各自 sharedKey —— 第三者无真正 sharedKey → PSK 不匹配 → 握手失败，无法解密/中继。token 配对 + TLS PSK 双保险。
- **公钥交换保护**：MQTT 层 `MQTT_SecureExchangeWithSession` 用 room 派生 AES 加密公钥 payload（与现有 mode 同模型，room 即 PSK）。
- **限流防 DoS**：`maxPending`（默认 1000）防"发 RELAY 不配对"耗 fd；`maxSessions`（默认 10000）+ fd 自适应防 EMFILE。
- **慢攻击防护**：`handle` 读首行 10s 超时。

---

## 9. 测试策略

| 层级 | 测试 | 覆盖 |
|---|---|---|
| `relay_keyx` | 两端连同一真实 MQTT broker（本地 mosquitto 或公共 broker）做 EXMODE_mutual 交换 → 断言 sharedKey 一致、isClient 互补、token 一致。**MQTTSignalSession 是 struct 非 interface，无法 mock，须真实 MQTT** | 密钥交换正确性 |
| `RelayManager` | 移植 nattraversal `relay_test.go` + `relay_timeout_test.go` | 配对、pending 超时、满、并发、一端断开传导 |
| STUN | 移植 nattraversal `stun_test.go` | BindingRequest → XOR-Mapped-Address 响应 |
| `mode_v4_relay` | 集成：起本地 relaysrv + 两端 mode → 断言 secure session 双向收发 | 端到端闭环 + relay 数据面时序 |
| engine | `ParseModes("v4-relay")` 放行；`DefaultModes` 不含 v4-relay | mode 注册正确 |

---

## 10. 文件清单

### 新增
- `cmd/relaysrv/main.go`（~150 行）
- `cmd/relaysrv/relay.go`（移植 nattraversal，~230 行）
- `cmd/relaysrv/relay_fdlimit_unix.go` / `relay_fdlimit_windows.go`（移植，原样）
- `cmd/relaysrv/stun.go`（移植 startSTUN，~50 行）
- `internal/easyp2p/relay_keyx.go`（~55 行）
- `internal/engine/mode_v4_relay.go`（~80 行）
- 各 `*_test.go`（~250 行）

### 修改
- `internal/engine/dep.go`（AllModes + Deps.RelayServer + ParseModes 注释）
- `internal/engine/registry.go`（注册 v4-relay）
- `internal/engine/dep_test.go`（**改写 `TestParseModes_RejectsRelay`**：当前断言 `ParseModes("v4-relay")` 返 error，AllModes 加入后反向 → 改为放行断言；补 DefaultModes 不含 v4-relay 的回归断言）
- `cmd/cli/main.go` + `config.go` + `connection.go`（-relay flag + Deps）
- `cmd/desktop/`（flag/config/Deps，最小改动；若 feature/cli-daemon 尚未合并 master，本 feature 基于 master 独立改 desktop 即可，两者改动不冲突）
- 前端 `ConnectTab.svelte`（MODE_LIST 加 v4-relay）

### 文档
- `CLAUDE.md`（加 relaysrv + v4-relay 说明）
- `README.md`（部署 + 用法）
- `docs/relaysrv.service`（systemd unit）

---

## 11. 风险与实现期验证项

1. **`EXMODE_mutual` 时序**（低）：两端同时 MQTT 交换公钥。现有 mode（Do_autoP2PEx2、v6_direct.go）已用 `EXMODE_mutual` 验证可用，relay_keyx 同模式。
2. **relay 数据面时序**（低）：① TLS 握手穿透 io.Copy —— 两端 `RELAY_READY` 后各自 `secureUpgrade`，TCP 可靠缓冲兜底（client 的 ClientHello 缓冲在 relay 待 server accept 读取），isClient 互补保证 C↔S 配对；② `RELAY_READY`/io.Copy 双写者 —— handle 配对后写 `RELAY_READY`（写 client conn）与 `sess.run` 反向 io.Copy 写同 conn 为两写者，时序上 `RELAY_READY` 先于数据写（对端须先收 `RELAY_READY` 才 secureUpgrade 发数据），非同步保证但 nattraversal 生产验证成立，移植照搬。集成测试覆盖两点。
3. **`MQTT_SecureExchangeWithSession` 独立调用**（低）：已确认它只需 signal + payload + topic，不依赖地址（p2p.go:196-242）。`prepareTopic("p2punch-relay-keyx")` 提供独立 topic。v6_direct.go 是同款用法的已验证先例。
4. **relay server 地址发现**（低）：用户手动配 `-relay`，两端须配同一地址（文档说明）。
5. **`crypto.DeriveKey` 用于 token**（已确认）：`DeriveKey(secret, ctx) (*[32]byte, error)`（key.go:17，HKDF-SHA256），`RelayPairingToken` 取 `(*t)[:16]` hex。

---

## 12. 与现有架构的一致性

- **密钥模型一致**：MQTT 层 room 派生 AES 保护公钥交换，传输层 ECDHE sharedKey 做 TLS PSK —— 与 udp-v4/tcp-v4 等 mode 完全同构（仅 ECDHE 派生用 ecdh+HKDF 而非 ecdsa+ScalarMult，产出兼容）。
- **Outcome 一致**：`mode_v4_relay` 返回标准 `*session.Outcome{Mux, IsClient, Local, Remote}`，session 层无感知（心跳/文件/测速/隧道全复用）。
- **重连自愈一致**：session 断开 → runConnection 重连循环照常工作（relay server 重启也能恢复）。
- **手选语义一致**：与 tcp-v4 一样在 AllModes 但不在 DefaultModes，`-modes` 显式启用。
