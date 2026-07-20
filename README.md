# p2punch

零基础设施的 P2P 桌面工具。两端 peer 经**公共 MQTT broker** 交换地址、**公共 STUN** 发现 NAT 类型，NAT 感知打洞建立直连，承载消息 / 文件 / 测速 / 隧道。

## 特性

- **零自建服务器**（无 signal、无 relay、无 STUN 响应器）
- **gonc 级打洞成功率**（fork gonc `easyp2p`+`netx`，保留全部经验性机制：低 TTL / 爬 TTL / 600 端口生日悖论 / +100 端口偏移 / NAT 三分类）
- **4 模式**：`lan`（同子网多播）/ `v6`（IPv6 直连）/ `v4-udp`（UDP 打洞+QUIC）/ `v4-tcp`（TCP 生日悖论）
- **ECDHE(P-256) + AES-256-GCM** 端到端加密（前向保密）
- 消息 / 文件传输 / 带宽测速 / 端口映射隧道（http/ssh/rdp 启动器）

## 构建

```bash
cd cmd/desktop && wails build      # 产物 build/bin/desktop.exe（单 exe 绿色版）
cd cmd/desktop && wails dev        # 开发模式（热重载）
go build ./... && go test ./...    # 仅 Go 编译 + 测试
```

## 运行

双击 `desktop.exe`，两端输入**相同 Room**（或点 🎲 生成），Connect。Room 即 MQTT 信令 PSK + ECDHE 上下文，两端必须一致。

## 技术方案

打洞核心 fork [gonc](https://github.com/threatexpert/p2p-gonc)（MIT）的 `easyp2p`+`netx`（MQTT 信令 / 多 STUN 并发 / NAT 分类 / 低 TTL 打洞 / 生日悖论 / LAN 多播发现）。应用层（session / tunnel / crypto）参考 nattraversal 设计。

默认公共设施：MQTT（hivemq / emqx / mosquitto）+ STUN（cloudflare / google / ekiga），均可配置替换。

## 与相关项目

| 项目 | 定位 |
|---|---|
| nattraversal | 自建 signal+relay 的基础 P2P 库（已冻结；p2punch 仅参考其 desktop 功能） |
| p2p-mesh-platform | 带控制平面 / 用户认证 / mesh 的平台 |
| **p2punch** | **零基础设施纯客户端 P2P 桌面工具（本项目）** |

## 致谢

- [gonc](https://github.com/threatexpert/p2p-gonc) (MIT) — 打洞核心
- nattraversal — 应用层（session / tunnel / crypto）设计参考
