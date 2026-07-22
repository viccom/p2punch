# p2punch

零基础设施的 P2P 桌面工具。两端 peer 经**公共 MQTT broker** 交换地址、**公共 STUN**（国内优先）发现 NAT 类型，NAT 感知打洞后建立加密直连，承载消息 / 文件 / 测速 / 隧道。

## 特性

- **零自建服务器**（无 signal、无 relay、无自建 STUN/TURN）
- **gonc 级打洞成功率**（fork gonc `easyp2p`+`netx`+`secure`，保留全部经验性机制：低 TTL / 爬 TTL / 600 端口生日悖论 / +100 端口偏移 / NAT 三分类）
- **5 模式**：`lan`（同子网直连）/ `tcp-v6`、`udp-v6`（IPv6 直连）/ `udp-v4`（UDP 打洞）/ `tcp-v4`（TCP 打洞）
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

默认按 `lan → tcp-v6 → udp-v6 → udp-v4` 顺序尝试，首个成功者胜。`tcp-v4` 不在默认链（国内成功率 <10%，且 TCP 端口爆破可能干扰网络），需要时手动勾选。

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
