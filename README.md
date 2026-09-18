# p2punch

零基础设施的 P2P 桌面工具。两端 peer 经**公共 MQTT broker** 交换地址、**公共 STUN**（国内优先）发现 NAT 类型，NAT 感知打洞后建立加密直连，承载消息 / 文件 / 测速 / 隧道。对称 NAT 等硬穿透失败时，可**可选自部署 relaysrv** 作中转兜底。

提供两种客户端：

- **桌面版（wails v2 + Svelte 5）** — 主力，单 exe 绿色版（`desktop.exe` / `desktop`）
- **CLI daemon（纯终端）** — 适合 Linux/ARM 盒子，HTTP REST + SSE 推送 + 嵌入 Web UI

## 特性

- **默认零自建服务器**（无 signal、无自建 STUN/TURN；公共 MQTT/STUN 即够）
- **gonc 级打洞成功率**（fork gonc `easyp2p`+`netx`+`secure`，保留全部经验性机制：低 TTL / 爬 TTL / 600 端口生日悖论 / +100 端口偏移 / NAT 三分类）
- **5 直连模式 + 1 中转兜底**：`lan`（同子网直连）/ `tcp-v6`、`udp-v6`（IPv6 直连）/ `udp-v4`（UDP 打洞）/ `tcp-v4`（TCP 打洞）/ `v4-relay`（可选 VPS 中转）
- **全链路加密**：ECDHE(P-256) 协商共享密钥 → secure 层（UDP=DTLS+KCP / TCP=TLS1.3）+ yamux 多路复用，前向保密
- **room 历史与备注**（桌面版）：localStorage 缓存最近 20 条 room + 备注，启动自动回填当前 room 的备注；支持 ✎ 编辑 / 💾 单独保存备注 / 🗑 删除
- **消息 / 文件传输 / 带宽测速 / 端口映射隧道**
  - 桌面版隧道支持 http / ssh / rdp 应用协议启动器（点击调用本地浏览器 / mstsc / ssh 客户端）
  - CLI daemon 隧道仅端口映射（无桌面，无应用协议启动器）
  - 文件接收目录可配置（空 = 工作目录）
- **OS 拖拽发文件**：任意位置拖入文件即可发送
- **模式日志**（桌面版）：实时显示打洞/secure 协商过程，📋 复制 / 🗑 清空
- **连接状态显示当前 mode**（`Connected · udp-v4 (secure)`）

## 构建

### 桌面（wails，需本机 CGO + Wails CLI）

```bash
cd cmd/desktop && wails build      # 产物 build/bin/desktop.exe（单 exe 绿色版）
cd cmd/desktop && wails dev        # 开发模式（热重载）
```

### CLI daemon（多架构交叉编译）

```bash
# 一键构建（cli + relay + desktop），产物在 build/
bash build.sh

# 单独构建：bash build.sh [cli|relay|desktop]（cli 含版本注入，供自升级）
bash build.sh cli                   # 产物在 build/p2punchd-*

# 发布 CLI 到升级服务器（全平台 + latest.json + scp）
bash build.sh publish               # → https://fs.px.metme.top/app/p2punch

# 本机
( cd cmd/cli/frontend && npm install && npm run build )
go build -o p2punchd ./cmd/cli
```

### relaysrv（v4-relay 中转服务器，部署在公网 VPS）

```bash
go build -o relaysrv ./cmd/relaysrv                                  # 本机
GOOS=linux GOARCH=amd64 go build -o relaysrv ./cmd/relaysrv          # 交叉编译 Linux
```

`relaysrv` 零状态、不解密——加密由两端 TLS PSK 端到端完成，relay 仅看密文。flag：

| flag | 默认 | 用途 |
|------|------|------|
| `-relay` | `:9999` | relay TCP 监听地址（两端连这里配对） |
| `-stun` | 空 | 内嵌 STUN UDP 响应器（空=关，如 `:3478`） |
| `-admin` | 空 | admin HTTP `/health`+`/stats`（空=关，建议 `127.0.0.1:9998`） |

systemd unit：`docs/relaysrv.service`。

### Go / 前端测试

```bash
go test ./...                     # Go 全测试（含公共 MQTT 集成测试：受网络限制可能不可达）
go test -race ./...               # 并发安全
cd cmd/desktop/frontend && npm test   # vitest 单元测试（当前 9/9：roomHistory 纯函数）
```

## 运行

### 桌面版

双击 `desktop.exe`（或 `desktop` / `p2punch`），两端输入**相同 Room**，Connect。

- **Room 首次启动自动填硬件 ID 派生值**（本机稳定标识），也可手输或点 🎲 生成
- ⚠️ 两端默认 Room **不同**（各自硬件 ID 派生），需协调一致：一方把 Room 告知对方，对方输入覆盖
- Room 长度 8~32 字符（仅字母数字、`-`、`_`），避免多用户撞 Room 串扰
- **最近用过的 room 列表**：右下角「选择历史 room…」下拉；自动回填当前 room 的备注；可 ✎ 编辑 / 💾 保存备注 / 🗑 删除

### CLI daemon

```bash
# 本机默认配置（API 监听 :45580，配置文件默认路径）
p2punchd

# 常用 flag
p2punchd -api :45580                  # API 监听地址（默认 :45580）
p2punchd -config /etc/p2punch/cli.json # 配置文件路径
p2punchd -room myroom                  # 覆盖配置 room（-room 优先于配置文件）
p2punchd -modes lan,udp-v4             # 覆盖配置 modes（逗号分隔）
p2punchd -relay vps.example.com:9999   # v4-relay 用：relaysrv 地址
```

Room 来自 `-room` > 配置文件 > 硬件 ID 派生（`effectiveRoom()`）。

配置文件：`/etc/p2punch/cli.json`（首次启动若无，用 REST POST `/api/config` 写入）。

### 部署（ARM 盒子示例）

```bash
scp build/p2punchd_linux_arm64 pi@raspi.local:/usr/local/bin/p2punchd
scp docs/p2punchd.service root@raspi.local:/etc/systemd/system/p2punchd.service
ssh pi@raspi.local 'sudo systemctl daemon-reload && sudo systemctl enable --now p2punchd'
```

### REST API 概览

```
GET  /api/health          健康检查
GET  /api/status          当前连接状态 + mode + transport
GET  /api/events          SSE 事件流（status:changed / message:in / file:in / speedtest:in / mode:log）
GET  /api/config          读连接配置（room / modes / stun / mqttBrokers / relayServer / receiveDir）
POST /api/config          写连接配置
POST /api/connect         发起连接（body 同 ConnectOpts）
POST /api/disconnect      断开
POST /api/receivedir      设置文件接收目录（body: {"path": ""}，空串 = 恢复 CWD）
GET  /api/tunnels         列端口映射
POST /api/tunnels         新增
PUT  /api/tunnels/{i}     更新
DELETE /api/tunnels/{i}   删除
POST /api/message         发送文本
POST /api/speedtest       发起测速
POST /api/sendfile        发送文件（multipart）
GET  /api/version         版本 + runtime 信息
GET  /api/update/check    检查新版本（dev build 禁用）
POST /api/update          ⚠️ 触发自升级（异步下载+sha256+替换+重启，会断开活跃 P2P 连接）
GET  /api/update/progress 升级进度快照
```

完整字段定义见 `docs/superpowers/specs/2026-07-22-p2punch-cli-design.md`。

⚠️ **安全**：daemon 监听 `0.0.0.0:port` **无认证**。仅限可信内网（盒子在 NAT 后）。公网暴露需前置认证网关（nginx + token）。特别地，`POST /api/update` 可**远程触发二进制替换 + 进程重启**（断开活跃 P2P 连接）——切勿将该端点暴露到不可信网络；远程运维升级优先 SSH 本地执行 `p2punchd -self-update`。自升级本身有 sha256 校验 + HTTPS（默认源）+ 受控升级服务器三重兜底，但 `P2PUNCH_UPDATE_URL` 可被 env 覆盖为 http，生产勿误配。

## 客户端功能详解（桌面版）

| Tab | 功能 |
|-----|------|
| **Connect** | room 输入 + 历史下拉 + 备注（自动回填 / 编辑 / 保存 / 删除）；mode 多选 chip；STUN / MQTT Brokers 自定义；Relay 地址；连接日志（复制 / 清空） |
| **Chat** | 微信式气泡分列（收左发右），含时间戳 |
| **Files** | 选择文件发送（OS 拖拽也可）；接收方落盘到接收目录（默认工作目录，可在 Connect tab 旁配置或调 `SetReceiveDir`） |
| **Speed Test** | 1~1000 MB 带宽测速，结果双向展示 |
| **Tunnels** | 端口映射（tcp / udp，localhost:本地端口 → 目标 host:目标端口）；桌面版可选应用协议（http / https / ssh / rdp）启动器 |

## 连接模式

| 模式 | 说明 | 默认链 |
|------|------|--------|
| `lan` | 同子网 LAN 直连（多播发现 + TCP probe） | ✓ |
| `tcp-v6` | IPv6 双向 TCP 直连 + secure(TLS1.3) | ✓ |
| `udp-v6` | IPv6 UDP 直连 + secure(DTLS+KCP) | ✓ |
| `udp-v4` | IPv4 UDP 打洞（低 TTL + 600 端口生日悖论）+ secure(DTLS+KCP) | ✓ |
| `tcp-v4` | IPv4 TCP 打洞（+100 偏移 + 600×3 端口）+ secure(TLS1.3) | ✗（可手选） |
| `v4-relay` | VPS 中转兜底（需自部署 relaysrv）+ secure(TLS PSK) | ✗（可手选） |

默认按 `lan → tcp-v6 → udp-v6 → udp-v4` 顺序尝试，首个成功者胜。

- `tcp-v4` 不在默认链：国内成功率 <10%，且 TCP 端口爆破（600×3）易触发运营商/路由器端口扫描检测，致本地网络瘫痪。需要时手动勾选。
- `v4-relay` 不在默认链：纯 P2P 优先，relay 仅在直连/打洞全失败时由用户显式启用。需在 Connect tab 填 Relay Server 地址并勾选模式。

## relaysrv 部署（v4-relay 中转兜底）

纯 P2P 在对称 NAT × 对称 NAT 等硬场景打不通。`v4-relay` 提供可选兜底：两端经 MQTT 换 ECDHE 密钥 → 派生一致 token → 各 TCP 连 relaysrv 配对 → TLS1.3 PSK 端到端加密（relay 只看密文，`io.Copy` 透传）。代价是流量经 VPS（受其带宽限制）。

```bash
# 编译（Linux）并部署
GOOS=linux GOARCH=amd64 go build -o relaysrv ./cmd/relaysrv
scp relaysrv root@vps:/usr/local/bin/relaysrv
scp docs/relaysrv.service root@vps:/etc/systemd/system/relaysrv.service
ssh root@vps 'systemctl daemon-reload && systemctl enable --now relaysrv'
```

**注意**：

- 客户端启用 `v4-relay`：桌面版勾选 Connect tab 的 `v4-relay` 模式 + 填 relay 地址；CLI 版加 `-modes v4-relay -relay vps.example.com:9999`。两端必须用同一 relaysrv。
- systemd unit 见 `docs/relaysrv.service`。
- 不暴露 admin HTTP 到公网（默认关闭，建议 `127.0.0.1:9998`）。

## 技术方案

打洞核心 fork [gonc](https://github.com/threatexpert/p2p-gonc)（MIT）的 `easyp2p`+`netx`+`secure`（MQTT 信令 / 多 STUN 并发 / NAT 分类 / 低 TTL 打洞 / 生日悖论 / DTLS+KCP 加密协商）。应用层（session / tunnel / room）参考 nattraversal 设计。

默认公共设施（均可配置替换）：

- **MQTT broker**：`tcp://broker.hivemq.com:1883` / `tcp://broker.emqx.io:1883` / `tcp://test.mosquitto.org:1883`
- **STUN**（国内优先，并发取首个响应）：
  - `stun.miwifi.com:3478`（小米 ~6ms）
  - `stun.hitv.com:3478`（海信 ~33ms）
  - `stun.chat.bilibili.com:3478`（B站 ~33ms）
  - `global.turn.twilio.com:3478`（国外兜底）
  - `stun.cloudflare.com:3478`（国外兜底）
  - `tcp://turn.cloudflare.com:80`（TCP STUN，tcp4 模式用）

加密：ECDHE(P-256) 共享密钥 → secure 层（UDP=DTLS+KCP，TCP=TLS1.3，PSK pinning）→ yamux 多路复用。**无自造 AES-GCM 加密层**。

设计/计划文档：
- `docs/superpowers/specs/2026-07-21-p2punch-design.md` — 主设计 spec
- `docs/superpowers/specs/2026-07-22-p2punch-cli-design.md` — CLI REST/SSE 设计
- `docs/superpowers/specs/2026-07-22-p2punch-relay-design.md` — relaysrv 设计
- `docs/superpowers/specs/2026-07-24-p2punch-ux-improvements-risk-assessment.md` — 近期 UX 改进方案

## 与相关项目

| 项目 | 定位 |
|---|---|
| [nattraversal](https://github.com/threatexpert/nattraversal) | 自建 signal+relay 的基础 P2P 库（已冻结；p2punch 仅参考其 desktop 功能） |
| p2p-mesh-platform | 带控制平面 / 用户认证 / mesh 的平台 |
| **p2punch** | **零基础设施纯客户端 P2P 桌面工具（本项目）** |

## 致谢

- [gonc](https://github.com/threatexpert/p2p-gonc) (MIT) — 打洞与加密协商核心
- nattraversal — 应用层（session / tunnel）设计参考
