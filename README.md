# p2punch

零基础设施的 P2P 桌面工具。两端 peer 经**公共 MQTT broker** 交换地址、**公共 STUN**（国内优先）发现 NAT 类型，NAT 感知打洞后建立加密直连，承载消息 / 文件 / 测速 / 隧道。对称 NAT 等硬穿透失败时，可**可选自部署 relaysrv** 作中转兜底。

## 特性

- **默认零自建服务器**（无 signal、无自建 STUN/TURN；公共 MQTT/STUN 即够）
- **gonc 级打洞成功率**（fork gonc `easyp2p`+`netx`+`secure`，保留全部经验性机制：低 TTL / 爬 TTL / 600 端口生日悖论 / +100 端口偏移 / NAT 三分类）
- **5 直连模式 + 1 中转兜底**：`lan`（同子网直连）/ `tcp-v6`、`udp-v6`（IPv6 直连）/ `udp-v4`（UDP 打洞）/ `tcp-v4`（TCP 打洞）/ `v4-relay`（可选 VPS 中转）
- **全链路加密**：ECDHE(P-256) 协商共享密钥 → secure 层（UDP=DTLS+KCP / TCP=TLS1.3）+ yamux 多路复用，前向保密
- 消息 / 文件传输 / 带宽测速 / 端口映射隧道（http/ssh/rdp 启动器）
- **连接状态显示当前 mode**（`Connected · udp-v4 (secure)`）

## 构建

```bash
cd cmd/desktop && wails build      # 产物 build/bin/desktop.exe（单 exe 绿色版）
cd cmd/desktop && wails dev        # 开发模式（热重载）
go build ./... && go test ./...    # 仅 Go 编译 + 测试
```

## 运行

双击 `desktop.exe`，两端输入**相同 Room**，Connect。

## CLI daemon（Linux/ARM 盒子）

桌面版（wails）不便部署到无桌面环境。`cmd/cli/` 提供纯终端 daemon：
- HTTP REST + SSE 推送
- 嵌入式 Web UI（复用桌面 Svelte，适配 REST/SSE）

### 构建

```bash
# 交叉编译（需 Linux/macOS + Go + Node.js）
bash docs/build-cli.sh
# 产物：build/p2punchd_linux_{arm64,amd64,arm}

# 本机构建（先构建前端嵌入）
( cd cmd/cli/frontend && npm install && npm run build )
go build -o p2punchd ./cmd/cli
```

### 部署

```bash
# ARM 盒子（如树莓派）
scp build/p2punchd_linux_arm64 pi@raspi.local:/usr/local/bin/p2punchd
scp docs/p2punchd.service root@raspi.local:/etc/systemd/system/p2punchd.service
ssh pi@raspi.local 'sudo systemctl daemon-reload && sudo systemctl enable --now p2punchd'
```

配置文件：`/etc/p2punch/cli.json`（首次启动若无，用 REST POST /api/config 写入）。

### REST API 概览

`GET /api/health` · `GET /api/status` · `GET/POST /api/config`
`POST /api/connect` · `POST /api/disconnect` · `GET /api/events` (SSE)
`GET/POST/PUT/DELETE /api/tunnels` · `POST /api/message` · `POST /api/speedtest` · `POST /api/sendfile`

完整 OpenAPI/字段：见 `docs/superpowers/specs/2026-07-22-p2punch-cli-design.md`。

⚠️ **安全**：daemon 监听 `0.0.0.0:port` **无认证**。仅限可信内网（盒子在 NAT 后）。公网暴露需前置认证网关（nginx + token）。

- Room 首次启动**自动填硬件 ID 派生值**（本机稳定标识），也可手输或点 🎲 生成
- ⚠️ 两端默认 Room **不同**（各自硬件 ID 派生），需协调一致：一方把 Room 告知对方，对方输入覆盖
- Room 长度 8~32 字符（仅字母数字、`-`、`_`），避免多用户撞 Room 串扰

## 连接模式

| 模式 | 说明 | 默认链 |
|------|------|--------|
| `lan` | 同子网 LAN 直连（<200ms） | ✓ |
| `tcp-v6` | IPv6 双向 TCP 直连 | ✓ |
| `udp-v6` | IPv6 UDP 直连 | ✓ |
| `udp-v4` | IPv4 UDP 打洞 | ✓ |
| `tcp-v4` | IPv4 TCP 打洞 | ✗（可手选） |
| `v4-relay` | VPS 中转兜底（需自部署 relaysrv） | ✗（可手选） |

默认按 `lan → tcp-v6 → udp-v6 → udp-v4` 顺序尝试，首个成功者胜。`tcp-v4` 不在默认链（国内成功率 <10%，且 TCP 端口爆破可能干扰网络），需要时手动勾选。

## relaysrv（v4-relay 中转兜底）

纯 P2P 在对称 NAT × 对称 NAT 等硬场景打不通。`v4-relay` 提供可选兜底：两端经 MQTT 换 ECDHE 密钥 → 派生一致 token → 各 TCP 连 relaysrv 配对 → TLS1.3 PSK 端到端加密（relay 只看密文，`io.Copy` 透传）。代价是流量经 VPS（受其带宽限制）。

### 部署 relaysrv（公网 VPS）

```bash
# 编译（Linux）
GOOS=linux GOARCH=amd64 go build -o relaysrv ./cmd/relaysrv
scp relaysrv root@vps:/usr/local/bin/relaysrv
scp docs/relaysrv.service root@vps:/etc/systemd/system/relaysrv.service
ssh root@vps 'systemctl daemon-reload && systemctl enable --now relaysrv'
```

relaysrv flag：`-relay :9999`（TCP 配对监听）/ `-stun :3478`（可选内嵌 STUN）/ `-admin 127.0.0.1:9998`（可选 `/health`+`/stats`）。systemd unit 见 `docs/relaysrv.service`。

### 客户端启用 v4-relay

```bash
# cli：手选 v4-relay + 指向 relaysrv
./cli connect -room myroom -modes v4-relay -relay vps.example.com:9999
```

桌面版：ConnectTab 勾选 `v4-relay` 模式 + 填 relay 地址。注意两端必须用同一 relaysrv。

## 技术方案

打洞核心 fork [gonc](https://github.com/threatexpert/p2p-gonc)（MIT）的 `easyp2p`+`netx`+`secure`（MQTT 信令 / 多 STUN 并发 / NAT 分类 / 低 TTL 打洞 / 生日悖论 / DTLS+KCP 加密协商）。应用层（session / tunnel / room）参考 nattraversal 设计。

默认公共设施：
- **MQTT**：hivemq / emqx / mosquitto
- **STUN**：国内公共优先（stun.miwifi.com / stun.hitv.com / stun.chat.bilibili.com）+ 国外兜底（twilio / cloudflare）

均可配置替换。

## 与相关项目

| 项目 | 定位 |
|---|---|
| nattraversal | 自建 signal+relay 的基础 P2P 库（已冻结；p2punch 仅参考其 desktop 功能） |
| p2p-mesh-platform | 带控制平面 / 用户认证 / mesh 的平台 |
| **p2punch** | **零基础设施纯客户端 P2P 桌面工具（本项目）** |

## 致谢

- [gonc](https://github.com/threatexpert/p2p-gonc) (MIT) — 打洞与加密协商核心
- nattraversal — 应用层（session / tunnel）设计参考
