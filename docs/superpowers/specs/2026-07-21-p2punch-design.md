# p2punch 设计文档

> **日期**: 2026-07-21
> **状态**: 设计已批准，待 writing-plans 出实施计划
> **module**: `p2punch`　**仓库**: `E:\github.com\p2punch`
> **技术方案来源**: [gonc](https://github.com/threatexpert/p2p-gonc) (MIT, fork)
> **功能来源**: nattraversal `cmd/desktop/`（复刻）

---

## 1. 概述

### 1.1 定位
零基础设施的 P2P **桌面**工具。两端 peer 通过公共 MQTT broker 交换地址、公共 STUN 发现 NAT 类型，NAT 感知打洞建立直连，承载消息 / 文件 / 测速 / 隧道。

### 1.2 目标
- **零自建服务器**（无 signal、无 relay、无 STUN 响应器）
- **gonc 级打洞成功率**（fork gonc `easyp2p` + `netx`，保留全部经验性机制）
- **复刻 nattraversal desktop 全部功能**（连接管理 / 消息 / 文件 / 测速 / 隧道 / 托盘 / 前端 5 Tab）
- **端到端加密**（ECDHE PFS + AES-256-GCM）

### 1.3 非目标
- 控制平面 / 用户认证 / 多用户管理（这是 p2p-mesh-platform 的领域）
- 自建中转兜底（relay）—— 纯 P2P
- gonc 的 KCP / SS / DTLS 多协议传输（仅 QUIC / TCP）
- 移动端（主力 Windows 桌面；Linux/macOS 保留编译）

### 1.4 差异化定位

| 项目 | 定位 |
|---|---|
| nattraversal | 已冻结的基础 P2P 库（自建 signal + relay） |
| p2p-mesh-platform | 带控制平面 / 认证 / 加密 / mesh 的平台 |
| **p2punch** | **零基础设施纯客户端 P2P 桌面工具** |
| gonc | 技术方案来源（MIT，fork easyp2p + netx） |

---

## 2. 背景

### 2.1 技术方案来源：gonc
fork `github.com/threatexpert/gonc/v2`（go 1.25，MIT）的：
- `easyp2p/`（5 文件，~4842 行）：MQTT 信令、多 STUN 并发查询、NAT 三分类（easy/hard/symm）、UDP/TCP 打洞、LAN 多播发现
- `netx/`（~2215 行）：IP_TTL 跨平台控制（`control_windows.go` 用 `windows.SetsockoptInt`）、`BoundUDPConn`（源地址过滤 + Rebuild）、`RaceDial`（并发拨号择优）

gonc 打洞成功率依赖 **7+ 处经验性机制**（见 §10 不变量），**fork 而非重写**以保证成功率（重写需 ~6000 行 + 6–12 月 NAT 实测调优，且 magic number 难凭文档推导）。

### 2.2 功能来源：nattraversal desktop
复刻 `E:\tmp\nattraversal\cmd\desktop\` 的：
- 连接管理（状态机 disconnected/connecting/connected、无缝重连、loopID 防旧循环竞争）
- 应用层 Session（SendText / SendFile / Speedtest / Tunnel）
- 隧道配置持久化与重连自愈（`%APPDATA%`，原子写 tmp+rename）
- 隧道应用启动器（http/https→浏览器、ssh→wt/cmd、rdp→mstsc）
- 系统托盘（Windows）
- Svelte 5 Tab 前端（Connect / Chat / Speed / Files / Tunnels）

---

## 3. 架构

### 3.1 分层（两层来源）

```
cmd/desktop/              ← 复刻 nattraversal desktop（wails v2 + Svelte）
internal/session/         ← 新写，参考 engine.Session（QUIC/TCP Session）
internal/tunnel/          ← 参考nattraversal tunnel（TCP/UDP 端口映射）
internal/crypto/          ← 新写 ECDHE+HKDF+AES-GCM（参考nattraversal crypto）
internal/easyp2p/         ← fork gonc（MQTT信令/多STUN/NAT分类/打洞/LAN）
internal/netx/            ← fork gonc（IP_TTL控制/BoundUDPConn/RaceDial）
```

数据自下而上：`easyp2p` 打洞产出裸 `net.Conn` + ECDHE `SharedKey` → `session` 包装成 QUIC/TCP Session → `desktop` 调用。

### 3.2 关键边界（每个单元单一职责，可独立测试）

| 单元 | 对外契约 | 依赖 |
|---|---|---|
| `internal/easyp2p` | `Easy_P2P_MP(ctx, network, bind, sessionUid, ...) → *P2PConnInfo{Conn, SharedKey, ...}` | `internal/netx` |
| `internal/netx` | `SetUDPTTL(conn, ttl)`、`BoundUDPConn`、`DialRace` | 仅标准库 + x/sys |
| `internal/crypto` | `DeriveECDH(priv,pub) [32]byte`、`NewEncryptedConn(conn,key)`、HKDF | 仅标准库 + x/crypto |
| `internal/session` | `NewSession(ctx, conn, sharedKey, transport, opts...) Session`（接口见 §8） | `crypto`、`tunnel`、`netx` |
| `internal/tunnel` | `CreateTunnel(p Params)/CloseTunnel/ListTunnels` | 仅标准库 |
| `cmd/desktop` | wails 绑定（Connect/SendText/SendFile/...） | `session`、`tunnel` |

desktop **只依赖** `session.Session` + `tunnel`，不直接碰 `easyp2p`/`netx`。

---

## 4. fork 范围与改造

### 4.1 fork 进 internal/

| gonc 源 | p2punch 目标 | 行数 |
|---|---|---|
| `easyp2p/*.go`（5 文件 + `*_test.go`） | `internal/easyp2p/` | ~4842 |
| `netx/*.go`（control_unix/windows、UDPConn、UDPSession、race_conn 等 + test） | `internal/netx/` | ~2215 |

### 4.2 不 fork

| gonc 包 | 行数 | 不 fork 原因 |
|---|---|---|
| `secure/` | 1501 | 传输加密自写（QUIC TLS1.3 + AES-GCM），用不到 TLS/KCP/SS/DTLS 多协议 |
| `apps/` | — | gonc CLI 应用层，自写 desktop 替代 |
| `httpfileshare`、`mobilegonc`、`goncembed` | — | 不需要 |

### 4.3 import path 全局替换
fork 后所有 gonc 内部 import 重命名：
- `github.com/threatexpert/gonc/v2/easyp2p` → `p2punch/internal/easyp2p`
- `github.com/threatexpert/gonc/v2/netx` → `p2punch/internal/netx`
- 删除对 `github.com/threatexpert/gonc/v2/secure` 的依赖（easyp2p 若引用 secure 的随机串/派生，改为 `internal/crypto` 或内联）

### 4.4 删 gonc.cc 默认设施
gonc 默认列表含作者自建 `*.gonc.cc`（`stun.gonc.cc:3478` + `mqtt.gonc.cc:1883`，后者带账密）。p2punch：
- 默认列表**移除所有 gonc.cc**（不可持续依赖私人域名）
- 改纯公共列表（见 §7）
- **保留** gonc 的运行时替换机制（`-stunsrv @file` / `-stunsrv http://...` / `-mqttsrv`），desktop 配置提供自定义输入框

---

## 5. 模式链

### 5.1 四模式

| 模式 | gonc 来源 | 传输 | 说明 |
|---|---|---|---|
| `lan` | `Easy_P2P_LAN` | TCP/UDP | 同子网 UDP 多播发现（239.255.255.250:19730），<200ms |
| `v6` | tcp6/udp6 直连 | QUIC | IPv6 无 NAT |
| `v4-udp` | `Auto_P2P_UDP_NAT_Traversal` | QUIC | NAT 感知 + 低 TTL/爬 TTL + 600 端口生日悖论 |
| `v4-tcp` | `Auto_P2P_TCP_NAT_Traversal` | TCP | +100 端口偏移 + 600 端口 + 800 worker 同时打开 |

默认链 `lan,v6,v4-udp,v4-tcp`，按序尝试，**首个成功者胜**。沿用 desktop `-modes` UX（可选 / 可禁用 / 可排序，参考 `engine.ParseModes`）。

### 5.2 连接数据流

```
desktop Connect(room, modes)
  → ParseModes → [lan, v6, v4-udp, v4-tcp]
  → 逐 mode 尝试:
      easyp2p.Easy_P2P_MP(network, room[=PSK], ...)
        ├─ MQTT 并发连 3 broker + 订阅 topic
        ├─ STUN 并发查询多服务器(2828ms 收全) → NAT 分类(easy/hard/symm)
        ├─ MQTT ExchangeAddress(PSK+AES-GCM 加密, 内含 ECDHE pubkey)
        ├─ SelectRole + SelectStrategy(按 NAT 类型)
        ├─ 打洞(UDP 低TTL/爬TTL/600生日悖论 | TCP +100/600/800worker)
        └─ 三次握手 pickOnce → 裸 net.Conn + ECDHE SharedKey
      session.NewSession(conn, SharedKey, transport)
        ├─ QUIC 升级(v4-udp/v6/lan) 或 TCP 包装(v4-tcp)
        └─ heartbeat + 消息/文件/测速/隧道就绪
      成功 → emitStatus(connected) → 退出链；失败 → 下一 mode
  → 全失败 → disconnected + 错误
```

### 5.3 relay 策略
**纯 P2P，不启用 relay**。保留 gonc `Easy_P2P_MP` 的 `relayConn` 参数（传 nil），代码预留接口位，desktop 不暴露 relay mode。硬 NAT（symmetric×symmetric <5%）双端无法连通，**接受此权衡**（零基础设施定位的代价）。

---

## 6. 加密

### 6.1 三层

| 层 | 机制 |
|---|---|
| **信令**（MQTT 地址交换） | PSK = `room`/sessionUid → AES-256-GCM（gonc 原样） |
| **密钥协商** | ECDHE(P-256) 公钥随交换传输 → 双方 ECDH `ScalarMult` → HKDF-SHA256 派生 32B `SharedKey`（**增强** gonc 的裸 `sha256`） |
| **传输** | QUIC: TLS1.3 + 自签证书 pinning（SharedKey 派生）；裸 TCP: `NewEncryptedConn(SharedKey)` AES-256-GCM 包装（复用 nattraversal `crypto` 思路） |

### 6.2 PFS（前向保密）
ECDHE 每连接临时密钥对 → 前向保密。`room`/PSK 泄露不影响已传输的历史流量。

### 6.3 不 fork gonc/secure
省 1501 行 + 重依赖（`pion/dtls`、`kcp-go`、`smux`）。desktop 仅需 QUIC/TCP，用不到 KCP/SS/DTLS。gonc 的 PSK 派生 ECDSA 证书 anti-MITM 思路（`secure/cert.go`）值得在 `internal/crypto` 里实现一个轻量版用于 QUIC pinning。

### 6.4 术语订正
gonc `exchangeAddressPayload.PubKey` 注释为 "ECDSA P-256"，实际用途是 **ECDH P-256 密钥协商**（`ScalarMult`），公钥虽按 ECDSA 格式 marshal。p2punch 文档/代码统一用 ECDH 术语。

---

## 7. 默认设施列表

### 7.1 MQTT broker（3 个公共，明文 1883）
- `broker.hivemq.com:1883`
- `broker.emqx.io:1883`
- `test.mosquitto.org:1883`

并发连接全部，任一成功继续，`publishAtLeastN` 广播给所有已连 broker（单 broker 抖动免疫）。AutoReconnect + ConnectRetry 全开。

### 7.2 STUN（nattraversal 实测列表）
- `stun.cloudflare.com:3478`
- `stun.l.google.com:19302`
- `stun1.l.google.com:19302`
- `stun2.l.google.com:19302`
- `stun.ekiga.net:3478`

并发查询全部（2828ms 超时收全，不做"首个成功就停"），结果用于 NAT 类型判定。

### 7.3 可配置替换
沿用 gonc `-stunsrv @file` / `-stunsrv http://...` / `-mqttsrv` 运行时替换；desktop 配置加 STUN/MQTT 自定义输入框（持久化到配置文件）。

---

## 8. Session 接口

沿用 nattraversal `engine.Session` 设计（已验证完善，desktop 前端依赖此契约）：

```go
type Session interface {
    Transport() string                                              // "quic" | "tcp"
    SendText(text string) error
    OnMessage(cb func(string))
    SendFile(path string) (FileTransferResult, error)
    OnFileReceived(cb func(FileTransferResult))
    RunSpeedtest(sizeMB int) (SpeedtestResult, error)
    OnSpeedtestReceived(cb func(SpeedtestResult))
    CreateTunnel(p tunnel.Params) (TunnelInfo, error)
    CloseTunnel(id uint32) error
    ListTunnels() []TunnelInfo
    Run(ctx context.Context) error                                  // 阻塞至 ctx 取消/连接断开
    Close() error                                                   // 幂等
    Done() <-chan struct{}                                          // Run 返回后关闭
}
```

- QUIC：全功能（消息/文件/测速/TCP+UDP 隧道）
- TCP：全功能除 UDP 隧道
- Option 模式：`WithOnMessage` / `WithOnFileReceived` / `WithOnSpeedtestReceived` / `WithEncryptionKey`

构造：`NewSession(ctx, conn net.Conn, sharedKey *[32]byte, transport string, opts ...Option) (Session, error)`。`conn` 由 easyp2p 打洞产出，`sharedKey` 由 ECDHE 协商。

---

## 9. desktop 层

### 9.1 Go 后端移植清单（从 nattraversal `cmd/desktop/`）

| 文件 | 处理 |
|---|---|
| `main.go`、`icon.go`、`tray_windows.go`、`tray_other.go`、`launcher.go`、`statemachine.go`、`events.go` | 基本原样移植 |
| `config.go` | 加 MQTT broker 配置字段；移除 relay 相关；`Status` 加 NAT 类型 / 打洞策略 / 连接路径字段 |
| `app.go` | `Session` 类型 `engine.Session` → `session.Session`；其余（Connect/Disconnect/SendText/SendFile/Speedtest/Tunnel*/OpenTunnel/托盘/隧道配置持久化）原样 |
| `connection.go` | **重写** —— 调 `easyp2p.Easy_P2P_MP` + `session.NewSession` 替代 `engine.Registry` 模式链 |
| `statemachine_test.go`、`config_test.go`、`launcher_test.go`、`app_test.go` | 移植并适配新 Session 类型 |

### 9.2 前端 Svelte

| 文件 | 处理 |
|---|---|
| `App.svelte` + 5 Tab（Connect/Chat/Speed/Files/Tunnels）+ `lib/`（api/events/stores/toast） | API 契约不变则**零改动复用** |
| `ConnectTab.svelte` | 移除 relay mode 选项；加 MQTT broker 配置输入；加 NAT 类型 / 打洞策略 / 连接路径状态显示 |

配置文件位置：`%APPDATA%/p2punch/desktop.json`（沿用 nattraversal 模式，原子写 tmp+rename）。

---

## 10. 关键不变量（fork gonc 后**必须保留**，不可简化）

打洞成功率依赖以下经验性机制，任何一处缺失都会显著掉成功率：

1. **UDP 低 TTL=5**（client）+ **爬 TTL**（每轮 `ttl += 1`）+ 成功收到回包后改回 64
2. **生日悖论 600 端口**：UDP `sendRDPPing`（一 socket 发 600 包）/ `sendRSPPing`（绑 600 本地端口，每端口一 goroutine）；TCP 600 端口 × 3 轮
3. **TCP 端口 +100 偏移**（避开 STUN TCP 连接的 FIN/RST 影响后续 P2P）
4. **TCP 并发 worker 上限 800**（`chan struct{}` 信号量，防 FD 耗尽）
5. **三次握手 + `pickOnce`**（只留第一个成功洞，防 NAT 映射表被打爆）
6. **macOS `ErrPermission` 自动 `BoundUDPConn.Rebuild()`**（重建 socket）
7. **多 STUN / 多 MQTT broker 并发** + **5 轮 backoff** + `Mqtt_P2P_Round_Sync`（C 发 `C<n>`、S 发 `S<n>` 同步）
8. **NAT 三分类**（easy/hard/symm，两层端口一致性判定）+ `SelectRole`（更接近公网端做 Server 被动监听）
9. **LAN probe 兜底**（同物理网但多出口 IP/跨子网误判场景）

**Windows 特别**：无 `SO_REUSEPORT`（仅 `SO_REUSEADDR`），TCP simultaneous-open 两端绑同端口成功率低于 Linux → `v4-tcp` 模式 Windows 上偏弱，**UDP（`v4-udp`）为主力**。不影响 UDP 低 TTL（`IP_TTL` 经 `windows.SetsockoptInt` 确认可行，Unix/Windows 同代码路径无降级）。

---

## 11. 测试策略

| 层 | 策略 |
|---|---|
| `internal/easyp2p/`、`internal/netx/` | **沿用 gonc 原 `*_test.go`**（fork 一起带），保证 fork + import 替换的正确性 |
| `internal/crypto/` | ECDHE 一致性（双方独立计算结果相同）+ HKDF 派生 + AES-GCM 加解密往返 |
| `internal/session/` | loopback 模拟 `SendText`/`SendFile`/`Speedtest` 往返 + 加密会话完整性 |
| `internal/tunnel/` | TCP/UDP 端口映射 loopback |
| `cmd/desktop/` | 移植 nattraversal 的 statemachine/config/launcher/app test |
| **端到端** | 同机双实例（127.0.0.1）P2P 连接 + 文件/消息/测速/隧道往返 |

`go test ./...` 全绿 + `go test -race ./...` 并发安全。

---

## 12. 分阶段实施（高层，细节交 writing-plans）

1. **仓库初始化 + fork**：`go mod init p2punch`、拷贝 gonc easyp2p/netx、import path 全局替换、删 gonc.cc 默认列表、`go build ./...` 验证 fork 编译通过 + gonc 原 test 通过
2. **应用基础层**：`internal/crypto`（ECDHE+HKDF+AES-GCM）、`internal/session`（QUIC/TCP Session）、`internal/tunnel`
3. **模式链编排**：`lan`/`v6`/`v4-udp`/`v4-tcp` 调 `easyp2p` + 模式解析（参考 `engine.ParseModes`）+ ECDHE 集成
4. **desktop 移植**：`cmd/desktop` Go 后端（重写 `connection.go`）+ frontend 适配 + 托盘
5. **端到端**：双实例测试 + `wails build` + 单 exe 验证

每阶段的验证准则、依赖关系、并行策略交 writing-plans 细化。

---

## 13. 风险与权衡

| 风险 | 影响 | 缓解 |
|---|---|---|
| 公共 MQTT/STUN 国内不稳 | 连接失败/慢 | 多 broker/stun 并发 + 可配置替换 + 沿用 nattraversal 实测 STUN 列表 |
| 删 relay 后硬 NAT 不通 | symmetric×symmetric <5% 无法连通 | 接受权衡（零基础设施定位）；文档明示；保留 `relayConn` 接口位备未来 |
| fork ~7000 行外来代码 | 维护负担 | import path 统一、保留 gonc test、不变量文档化（§10） |
| gonc go 1.25 vs p2punch go 1.26 | 编译兼容 | go 1.26 向后兼容 1.25 代码；阶段 1 验证 |
| Windows TCP 打洞弱 | `v4-tcp` 成功率低 | UDP（`v4-udp`）为主力，TCP 为辅 |
| ECDHE 协商失败 | 无法建立加密会话 | 倾向硬失败明确报错（开放问题 §14） |

---

## 14. 开放问题（留 writing-plans 或实施时定）

1. **ECDHE 协商失败的降级**：硬失败报错 vs 回退 PSK-only（倾向硬失败，保 PFS 语义清晰）
2. **MQTT topic 派生**：完全照搬 gonc（`sha256(salt+md5(uid))[:16]` + `SYN@tid`/`ACK@tid` 协商 topicSalt，防多端共线）还是简化为 `sha256(sessionID)`（牺牲多端隔离）
3. **隧道应用启动器**（ssh/rdp/http）：首阶段实现还是后置
4. **QUIC 证书 pinning 实现**：自签 ECDSA（PSK 派生）vs 直接用 ECDHE SharedKey 作 QUIC PSK

---

## 附录 A: 模式链成功率矩阵（参考 gonc 经验，估算）

| 本地 NAT | 远端 NAT | 预期成功率 | 主策略 |
|---|---|---|---|
| easy | easy | ~95% | UDP 直连 |
| easy | hard | ~80% | UDP 低 TTL client |
| easy | symm | ~60% | UDP 低 TTL + 多源端口 |
| hard | easy | ~80% | UDP server 模式 |
| hard | hard | ~50% | UDP 随机源+目标端口 / TCP 生日悖论 |
| hard | symm | ~20% | UDP 生日悖论 / TCP 大概率失败 |
| symm | easy | ~60% | UDP 多源端口 |
| symm | hard | ~20% | UDP 生日悖论 / TCP 大概率失败 |
| symm | symm | <5% | 几乎必败（无 relay 兜底则不通） |

（数字为估算，实际依赖 §10 全部机制叠加 + 真实 NAT 环境实测校准。）

---

## 附录 B: gonc 打洞成功率支柱（源码定位）

| 机制 | gonc 源码位置 |
|---|---|
| 低 TTL=5 | `easyp2p/p2p.go:36 DefaultPunchingShortTTL` |
| 爬 TTL | `easyp2p/p2p.go:1494-1496 ttl += 1` |
| 600 端口生日悖论 | `easyp2p/p2p.go:48 PunchingRandomPortCount` |
| TCP +100 偏移 | `easyp2p/p2p.go:1750-1760` |
| 800 worker | `easyp2p/p2p.go:1671-1672 MaxWorkers` |
| 三次握手 pickOnce | `easyp2p/p2p.go:1117-1151`（UDP）/ `1850-1907`（TCP） |
| macOS Rebuild | `easyp2p/p2p.go:1176-1197` + `netx/UDPConn.go:79-99` |
| 5 轮 backoff | `easyp2p/p2p.go:870 maxRounds` |
| NAT 三分类 | `easyp2p/stun.go:770-844` |
| SelectRole | `easyp2p/p2p.go:722-759` |
| Windows IP_TTL | `netx/control_windows.go:25-46 SetUDPTTL` |
