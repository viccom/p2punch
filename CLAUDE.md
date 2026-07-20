# CLAUDE.md

p2punch 是零基础设施的 P2P 桌面工具（wails v2 + Svelte）。fork gonc 的 `easyp2p`+`netx` 作打洞核心，参考 nattraversal 的应用层设计。

## 项目概览

两端 peer 经公共 MQTT broker（hivemq / emqx / mosquitto）交换地址 + 公共 STUN（cloudflare / google 等）发现 NAT 类型，NAT 感知打洞建立直连，承载消息 / 文件 / 测速 / 隧道。**零自建服务器**。

## 构建

```bash
cd cmd/desktop && wails build    # 产物 build/bin/desktop.exe
cd cmd/desktop && wails dev      # 开发模式（热重载）
go build ./...                   # 仅编译 Go
go test ./...                    # 全测试
go test -race ./...              # 并发安全
```

## 分层架构（`internal/`）

```
cmd/desktop/              wails 桌面（Svelte 5 Tab：Connect/Chat/Speed/Files/Tunnels）
internal/session/         统一会话层（QUIC/TCP：消息/文件/测速/隧道）
internal/engine/          模式编排（lan/v6/v4-udp/v4-tcp 调 easyp2p）
internal/easyp2p/         fork gonc（MQTT信令/多STUN/NAT分类/打洞/LAN）→ 裸 conn + SharedKey
internal/netx/            fork gonc（IP_TTL 控制 / BoundUDPConn / RaceDial）
internal/crypto/          ECDHE(P-256)+HKDF+AES-256-GCM
internal/tunnel/          端口映射（QUIC/TCP）
internal/transport/       QUIC/TCP 调优
internal/{heartbeat,netutil,misc}/   辅助
```

数据流：`easyp2p` 打洞产出裸 `net.Conn` + ECDHE `SharedKey` → `engine` 解包（UDP→quicUpgrade 建 *quic.Conn；TCP→*net.TCPConn）→ `session.NewSession` 包装 → `desktop` 调用。

## 模式链

| 模式 | 说明 | 默认 |
|------|------|------|
| `lan` | 同子网 UDP 多播发现，TCP 直连（<200ms） | 是 |
| `v6` | IPv6 直连（无 NAT）→ QUIC | 是 |
| `v4-udp` | IPv4 UDP 打洞（NAT 感知+低TTL+600生日悖论）→ QUIC | 是 |
| `v4-tcp` | IPv4 TCP 打洞（+100端口+600+800worker） | 是 |

默认链 `lan,v6,v4-udp,v4-tcp`，按序尝试首个成功者胜。**纯 P2P，无 relay**（symmetric×symmetric 等硬 NAT 接受不通）。

## 关键不变量（fork gonc 后**必须保留**，不可简化）

1. UDP 低 TTL=5 + 爬 TTL（每轮 `ttl+=1`）+ 成功后改回 64
2. 生日悖论 600 端口（UDP RDP/RSP；TCP 600×3 轮）
3. TCP 端口 +100 偏移 + 800 worker 上限
4. 三次握手 + pickOnce（只留第一个成功洞）
5. NAT 三分类（easy/hard/symm）+ SelectRole
6. `quic.Transport{Conn: udpConn}`（非旧 `quic.Listen` API）
7. QUIC 流控窗口调优（`transport/config.go`，勿改回默认 512KB）
8. UDP socket 生命周期 ≠ 函数作用域（QUIC 复用打洞 socket，session.Close 才关）

## 加密

- **信令**（MQTT 地址交换）：PSK(room) + AES-256-GCM
- **密钥协商**：ECDHE(P-256) → HKDF → 32B SharedKey
- **传输**：QUIC TLS1.3；裸 TCP 用 `crypto.NewEncryptedConn(SharedKey)` AES-256-GCM

## 信令协议（gonc MQTT，文本 JSON 加密载荷）

- 两端并发连 3 个公共 MQTT broker，订阅 `nat-exchange/<sha256(salt‖md5(room))[:16]>/addr`
- STUN 并发查多服务器（2828ms 收全）→ NAT 分类
- MQTT ExchangeAddress（PSK+AES-GCM 加密，含 ECDHE 公钥）
- SelectRole + 打洞（UDP 低 TTL / TCP +100+600+800）+ 三次握手

## 客户端运行时

进入连接后：ChatTab 文本消息 / FilesTab 文件传输（拖拽）/ SpeedTab 测速 / TunnelsTab 端口映射（http/ssh/rdp 启动器）。隧道配置持久化 + 重连自愈。

## 代码风格

- 输出走 `log.Printf`（带时间戳），无结构化日志
- 注释 / 日志中文，标识符英文
- conventional commits（`feat:` / `fix:` / `docs:`）
- `internal/` 下每包单一职责

## 设计文档

- `docs/superpowers/specs/2026-07-21-p2punch-design.md` — 设计 spec
- `docs/superpowers/plans/2026-07-21-p2punch-implementation.md` — 5 阶段实施计划
