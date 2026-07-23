# CLAUDE.md

p2punch 是零基础设施的 P2P 桌面工具（wails v2 + Svelte 5）。fork gonc 的 `easyp2p`+`netx`+`secure` 作打洞与加密核心，应用层（session/tunnel/crypto/room）自研，参考 nattraversal 设计。

## 项目概览

两端 peer 经**公共 MQTT broker**（hivemq/emqx/mosquitto）交换地址 + **公共 STUN**（国内优先：miwifi/hitv/bilibili）发现 NAT 类型，NAT 感知打洞后 **secure 升级**（UDP=DTLS+KCP / TCP=TLS1.3 + yamux 多路复用），承载消息/文件/测速/隧道。**默认零自建服务器**（无 signal、无自建 STUN；公共 MQTT/STUN 即够）。对称 NAT 等硬穿透失败时，可**可选自部署 relaysrv** 作 v4-relay 兜底（见下）。

## 构建

```bash
cd cmd/desktop && wails build    # 产物 build/bin/desktop.exe（单 exe 绿色版）
cd cmd/desktop && wails dev      # 开发模式（热重载）
go build ./...                   # 仅编译 Go
go test ./...                    # 全测试
go test -race ./...              # 并发安全
```

### relaysrv（v4-relay 兜底服务器）

```bash
go build -o relaysrv ./cmd/relaysrv                  # 本机
GOOS=linux GOARCH=amd64 go build -o relaysrv ./cmd/relaysrv   # 交叉编译 Linux
```

`relaysrv` 是独立二进制（`cmd/relaysrv/`，`package main`），部署在公网 VPS：
接受两端 TCP，按 token（= HKDF(ECDHE sharedKey)）配对，`io.Copy` 双向透传。relay **零状态、不解密**——加密由两端 TLS PSK 端到端完成，relay 仅看密文。flag：

| flag | 默认 | 用途 |
|------|------|------|
| `-relay` | `:9999` | relay TCP 监听地址（两端连这里配对） |
| `-stun` | 空 | 内嵌 STUN UDP 响应器地址（空=关，如 `:3478`） |
| `-admin` | 空 | admin HTTP（`/health`+`/stats`）地址（空=关，建议 `127.0.0.1:9998`） |

systemd unit：`docs/relaysrv.service`。

## 分层架构（`internal/` + `cmd/`）

```
cmd/desktop/              wails 桌面（Svelte 5 Tab：Connect/Chat/Speed/Files/Tunnels）
cmd/cli/                  CLI daemon 二进制（HTTP REST + 嵌入 Web UI，复用 internal/ + cmd/cli 自有 config/roomid，B 方案 desktop 零碰）
cmd/relaysrv/             v4-relay 兜底服务器（独立二进制：token 配对 + io.Copy 透传 + 可选内嵌 STUN + admin HTTP；部署在公网 VPS）
internal/session/         统一会话层（secure 后端 + StreamMux：消息/文件/测速/隧道）
internal/engine/          5 模式编排 + secureUpgrade + Registry/DefaultModes
internal/easyp2p/         fork gonc（MQTT信令/多STUN/NAT分类/打洞/LAN）→ connected conn + SharedKey
internal/secure/          fork gonc（DTLS+KCP+TLS 协商：DoNegotiationContext → NegotiatedConn）
internal/netx/            fork gonc（ControlUDP/TCP 设 SO_REUSEADDR/PORT、BoundUDPConn、ConnFromPacketConn）
internal/crypto/          ECDHE(P-256)+HKDF 密钥协商（sharedKey 来源；无自造加密层）
internal/tunnel/          端口映射（TCP/UDP，基于 StreamMux）
internal/transport/       TCP/UDP buffer 调优（TuneTCPConn/TuneUDPBuffers/ClearUDPDeadlines）
internal/{heartbeat,netutil,misc}/   辅助
docs/p2punchd.service     systemd unit（开机自连 daemon，REST API + 嵌入 UI）
docs/relaysrv.service     systemd unit（relaysrv 开机自启，relay+STUN+admin）
docs/build-cli.sh         三架构（arm64/amd64/arm）交叉编译 + vite 前端构建
```

数据流：`easyp2p` 打洞产出 **connected** `net.Conn`（`*net.UDPConn`/`*net.TCPConn`）+ ECDHE `SharedKey` → `engine.secureUpgrade`（`secure.DoNegotiationContext` + yamux → `StreamMux`）→ `session.NewSession` → `desktop` 调用。

## 连接策略栈（5 直连模式 + 1 中转兜底）

| 模式 | 说明 | 默认 |
|------|------|------|
| `lan` | 同子网 LAN 直连（多播发现 + TCP probe） | 是 |
| `tcp-v6` | IPv6 双向 TCP probe（无 NAT）+ secure(TLS) | 是 |
| `udp-v6` | IPv6 直连 UDP + secure(DTLS+KCP) | 是 |
| `udp-v4` | IPv4 UDP 打洞（低 TTL + 600 端口生日悖论）+ secure(DTLS+KCP) | 是 |
| `tcp-v4` | IPv4 TCP 打洞（+100 偏移 + 600×3 端口）+ secure(TLS) | **否** |
| `v4-relay` | MQTT 换 ECDHE 密钥 → VPS relaysrv TCP 中转 + secure(TLS PSK) | **否** |

默认链 `lan,tcp-v6,udp-v6,udp-v4`，按序尝试首个成功者胜。`tcp-v4` **不在默认链**：国内成功率 <10%，且其 TCP SYN 随机端口爆破（600×3）易触发运营商/路由器端口扫描检测致本地网络瘫痪——但仍可手选（`AllModes` 含 `tcp-v4`）。

### v4-relay 兜底（对称 NAT / 硬穿透失败）

`v4-relay` 手选（`-modes v4-relay`），**不在默认链**：纯 P2P 优先，relay 仅在直连/打洞全失败时由用户显式启用。需配 `-relay <host:port>` 指向自部署的 relaysrv；空则 `ModeV4Relay` 返 err。流程：两端经 MQTT 交换 ECDHE 公钥 → 派生一致 token → 各 TCP 连 relaysrv 发 `RELAY <token>` 配对 → `secureUpgrade`（TLS1.3 PSK pinning + yamux）→ 统一 session。覆盖 `symmetric×symmetric` 等纯 P2P 打不通的硬 NAT，代价是流量经 VPS 中转（受 VPS 带宽限制）。详见 `internal/engine/mode_v4_relay.go` + `internal/easyp2p/relay_keyx.go`。

## 关键不变量（修改传输/NAT/secure 逻辑前必读）

1. **UDP 打洞 socket 是 connected 的**（已建立 NAT 映射、固定对端）。`secureUpgrade` 内部经 `secure.DoNegotiationContext` 用 `netx.PacketConnWrapper`+`BoundUDPConn` 处理 connected socket，**不重绑 unconnected**（重绑 = 新源端口 = NAT 映射失效）。这是取代 quic-go（要求 unconnected，重绑破坏映射）的根本差异。
2. **secure 配置按传输类型**：UDP=`dtls`+`KcpWithUDP`+`KcpEncryption=false`（DTLS 已加密，KCP 不重复加密）；TCP=`tls13`+`KeepAlive=30`（SO_KEEPALIVE 探测半开连接）。`KeyType=PSK`，`Key=hex(sharedKey)`，`InsecureSkipVerify=true`（认证由 PSK 派生 ECDSA 证书 pinning `VerifyPeerCertificateByPSK` 完成，非 PKI）。
3. **yamux Client/Server 必须配对**：v4/lan 沿用打洞 `info.IsClient`；v6 双向 probe 用地址字典序定角色。两端天然配对。
4. **`StreamMux` 接口统一**（`OpenStream`/`AcceptStream`/`Close`）——消灭了 quic/tcp 双后端。session/tunnel/filetransfer/speedtest 全只依赖 `StreamMux`+`net.Conn`。**不要**再为不同传输写多套实现。
5. **STUN 国内公共优先**：`STUNServers` 列表国内节点（miwifi/hitv/bilibili）在前，`GetPublicIP` 并发查询取**首个响应**——国内低延迟自然优先。勿改回纯国外（国内被墙，0 响应）。
6. **`secure.NegotiatedConn.Close` 级联关闭**所有 ConnLayers（含底层打洞 socket）。session 层无需手动关 UDP socket。
7. **重连退避**（`connection.go reconnectBackoff` 5/10/20/40/60s）：防 UDP 打洞包累积爆 conntrack 致本地网络瘫痪。勿改回 3s 固定无限重连。
8. **room 校验** 8-32 字符 `[a-zA-Z0-9_-]`（`validateRoom`），默认硬件 ID 派生（`defaultRoom`）。

## 加密

- **密钥协商**：ECDHE(P-256) → HKDF → 32B `SharedKey`（`crypto/ecdhe.go`）
- **传输加密由 secure 层负责**：UDP 走 DTLS+KCP，TCP 走 TLS1.3，PSK = `hex(SharedKey)` 派生 ECDSA 证书做相互 pinning
- **不再有 AES-GCM 自造加密层**（迁移前 `crypto.NewEncryptedConn` 已删，避免与 secure 双重加密）

## room 机制

- **默认**：硬件 ID 派生（Win `MachineGuid`/Linux `/etc/machine-id`/Mac `IOPlatformUUID` → SHA256 → base36[:12]），`LoadConfig` 在 Room 为空时填充
- 可手动输入 / 🎲 随机生成 / 持久化（下次启动回填）
- **两端默认 room 不同**（各自硬件 ID 派生），连接需手动协调一致：一方告知 room，另一方输入覆盖
- room 即 MQTT 信令 PSK + ECDHE 上下文，两端必须一致

## 信令协议（gonc MQTT，文本）

- 两端并发连 3 个公共 MQTT broker，订阅 `nat-exchange/<sha256(salt‖md5(room))[:16]>/...`
- STUN 并发查多服务器（国内优先）→ NAT 三分类（easy/hard/symm）
- MQTT ExchangeAddress（含 ECDHE 公钥）+ SelectRole + 打洞 + 三次握手

## 客户端运行时

进入连接后：ChatTab 文本消息 / FilesTab 文件传输（拖拽）/ SpeedTab 测速 / TunnelsTab 端口映射（http/ssh/rdp 启动器）。隧道配置持久化 + 重连自愈。

## 代码风格

- 输出走 `log.Printf`（带时间戳），无结构化日志
- 注释 / 日志中文，标识符英文
- conventional commits（`feat:` / `fix:` / `docs:`）
- `internal/` 下每包单一职责
- 前后端命名一致，不做名称映射

## 设计文档

- `docs/superpowers/specs/2026-07-21-p2punch-design.md` — 设计 spec
- `docs/superpowers/plans/2026-07-21-p2punch-implementation.md` — 实施计划
