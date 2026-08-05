# tcp-v6 模式深度剖析及改进建议

- 日期：2026-08-05
- 范围：`tcp-v6` 直连模式的完整数据链路、当前性能相关配置、瓶颈识别与改进建议
- 结论：tcp-v6 协议栈本身干净，无低级瓶颈；主要空间在窗口放大（低风险）、建连/竞速语义修正（中风险）与多 TCP 聚合（结构性，收益最大）。典型家庭宽带下 4MB 窗口并非瓶颈，收益集中于千兆对等网络与高延迟（跨运营商）链路。

## 1. 链路全景

```
discoverGlobalIPv6Addrs()          # 收集全部 GUA（排除 ULA/链路本地）
→ net.Listen("tcp6", "[::]:0")     # 通配监听一个随机端口，覆盖所有 GUA
→ ECDHE P-256 生成私钥
→ MQTT topic "p2punch-v6" 交换 {全部 GUA socket 地址, ECDHE 公钥}（60s 超时）
→ tcpProbeV6Bidirectional         # 双向竞速：并发 accept + 并发 dial 对端所有 GUA，首个成功者胜
→ TuneTCPConn(4MB ×2 + NoDelay)   # SO_SNDBUF/SO_RCVBUF=4MB
→ isClient 由「本端排序后 GUA 列表 < 对端列表」的字典序决定（两端必须一致）
→ secureUpgrade: TLS1.3 + PSK pinning（ECDSA 证书由 ECDHE 共享密钥派生）→ yamux(窗口 4MB)
→ session: 单 TCP 连接上多路复用 消息/文件/测速/隧道
```

关键代码位置：

- `internal/engine/mode_v6_tcp.go` — 模式主体：GUA 收集、MQTT 交换、双向竞速、secureUpgrade
- `internal/engine/mode_v6.go:114` — `discoverGlobalIPv6Addrs`
- `internal/easyp2p/v6_direct.go` — `ExchangeIPv6Address`（MQTT 交换，60s 超时）
- `internal/engine/secure_upgrade.go` — TLS1.3 + yamux 统一升级
- `internal/transport/config.go` — TCP/UDP socket 调优

## 2. 当前性能相关配置

| 层 | 当前值 | 位置 |
|---|---|---|
| SO_SNDBUF / SO_RCVBUF | 4MB | `internal/transport/config.go:34,37` |
| TCP_NODELAY | 开 | `internal/transport/config.go:40` |
| SO_KEEPALIVE | 30s | `internal/engine/secure_upgrade.go:90` |
| yamux 单流窗口 | 4MB | `internal/engine/secure_upgrade.go:115` |
| yamux keepalive | 关（由 session HB 10s 接管） | `internal/engine/secure_upgrade.go:112` |
| dial/accept 竞速超时 | 15s | `internal/engine/mode_v6_tcp.go:108` |
| MQTT 地址交换超时 | 60s | `internal/easyp2p/v6_direct.go` |
| 默认模式链 | lan, tcp-v6, udp-v6, udp-v4 | `internal/engine/dep.go:32` |

TCP 调优为所有 TCP 模式共用（lan / tcp-v4 / tcp-v6 / v4-relay），改动一处全部受益。

## 3. 瓶颈与问题

### 3.1 单流吞吐上限 = min(TCP 缓冲, yamux 窗口) / RTT

两层当前都是 4MB，一致但偏低。按 BDP 推算：1Gbps × 50ms = 6.25MB；4MB 窗口只够
约 640Mbps@50ms、约 320Mbps@100ms。

- 典型家庭宽带上传（30–100Mbps，P2P 发文件走上行）下 4MB 绰绰有余，不是大多数用户的瓶颈；
- 千兆对等网络或高延迟跨运营商链路下，这是实打实的天花板。
- 注意：Windows 上 SO_SNDBUF 精确生效；Linux 内核会把设置值翻倍（4MB 设置 ≈ 8MB 有效），
  因此该项对 Windows 用户收益更明显。
- 必须同步调整 yamux 窗口，否则较小的那个仍是瓶颈。

### 3.2 竞速函数等待双方都结束才返回

`tcpProbeV6Bidirectional`（`internal/engine/mode_v6_tcp.go:108`）等 accept 和 dial 两个
goroutine 都报告后才返回。若 dial 已成功但 accept 一直等不到对端入站连接（对端恰好只走
dial 方向），返回会被拖满 15s——建连延迟问题，非吞吐问题。

改进：任一方向成功立即返回并关闭另一方向。TCP 数据会缓冲在对端内核，无数据丢失风险。
典型建连时间从 max(dial, accept) 降到 min(dial, accept)。

### 3.3 isClient 角色判定依赖 GUA 列表字典序——脆弱

`mode_v6_tcp.go:92`：`strings.Join(localAddrs) < strings.Join(remote.Addrs)`。两端 GUA
集合一旦不一致（一端挂 VPN 虚拟网卡、临时地址轮换、多接口新增），字典序结果可能相反
→ TLS client/server 角色错位 → 握手失败。会让 tcp-v6 在最需要时偶发失败。

改进：用 ECDHE 公钥字节或 sharedKey 派生确定性角色，与地址列表解耦。

### 3.4 accept 无来源过滤——公网可达监听下的可用性风险

`tcpAcceptV6` 不校验入站连接 RemoteAddr 是否属于对端。任何能扫到这个端口的连接都会抢占
竞速的"胜者名额"，真实对端 dial 会被当作 loser 关闭。IPv6 扫描成本高，但同网段攻击者或
地址泄露场景下是真实 DoS 向量。

改进：Accept 后校验 `RemoteAddr ∈ peerAddrs`，不属于则立即关闭。

### 3.5 IPv6 PMTUD 依赖 ICMPv6，被屏蔽时大文件传输会卡死

IPv6 无中间分片，路径 MTU 发现依赖 ICMPv6 Packet Too Big。运营商防火墙屏蔽 ICMPv6 时，
TCP 停在 MSS 协商值附近，大文件传输可能骤降甚至挂起。tcp-v6 是纯公网直连，比 LAN/relay
更暴露于此风险。

改进：建连后做路径 MTU 探测，或文档明确"大文件传不动先查 ICMPv6"。

### 3.6 无 RTT/丢包测量

yamux keepalive 已禁用、session 心跳不带 RTT 数据，无法自适应窗口，也无法判断 tcp-v6 与
udp-v6 谁更适合当前链路。Linux 可用 `TCP_INFO`（`golang.org/x/sys` 已是依赖，零成本获取
RTT/丢包），Windows 有对应 Per-TCP 统计 API。

有了 RTT 后可做：窗口按 BDP 动态设置；丢包高时提示/自动切 udp-v6（KCP 快速重传 + FEC 在
丢包链路上优于单流 TCP）。

### 3.7 单 TCP 连接的结构性天花板

tcp-v6 无 NAT，可以合法开多条 TCP 连接（udp-v4 打洞只有一个映射，做不到）。当前 1 TCP +
1 yamux，单流吞吐受窗口/丢包恢复双重限制。要突破大水管（500Mbps 级），结构性方案是 N 条
TCP + N 个 yamux session 聚合，session 层按流分发。工作量最大（协议层改动 + 双端兼容），
收益上限最高，且只对 tcp-v6/lan 生效。

### 3.8 重连路径低效

每次重连从 lan 开始全链重跑，MQTT 地址交换固定 60s 超时。记忆"上次成功的 mode + 对端地址"
做快速重连，能把典型重连从几十秒降到秒级。编排层优化，工作量小。

## 4. 改进建议

### 第一梯队（低风险，一处改动全局受益）

1. TCP 缓冲 4MB → 8MB + yamux 窗口 4MB → 8MB（同步改；Windows 收益最大）
2. 竞速函数 winner 先返回（建连提速）
3. accept 来源过滤（防抢占）
4. isClient 改用密钥派生（消除偶发失败）

### 第二梯队（中工作量）

5. RTT 测量（TCP_INFO）+ 窗口自适应
6. 建连后链路质量采样，高丢包自动切 udp-v6
7. 路径 MTU 探测 / ICMPv6 缺失检测

### 第三梯队（结构性，最大收益）

8. 多 TCP 连接 + yamux 聚合
9. 快速重连缓存（成功模式 + 对端地址）

## 5. 验证方法

当前测试对 tcp-v6 是空白——`internal/engine/secure_upgrade_test.go` 仅用 net.Pipe 覆盖
TLS+yamux 逻辑，没有真 socket 的 tcp-v6 端到端测试。

1. 两台真机（或本机 `::1` 不同端口）跑 `-modes tcp-v6` + 内置 Speedtest，改窗口前后对比；
2. Linux `tc netem` / Windows Clumsy 模拟 30–100ms 延迟与 0–5% 丢包，对比 tcp-v6 与
   udp-v6 吞吐曲线，验证"高丢包切 udp"的假设；
3. 大文件（>200MB）传输回归，顺带暴露 PMTUD 问题。

## 6. 风险与未覆盖点

- 4MB 窗口对典型家庭宽带不是瓶颈，收益集中在千兆/高延迟链路；
- 本文件所有数值为理论推算，未经真机 IPv6 实测验证；
- Linux SO_SNDBUF 内核翻倍、Windows 精确生效，平台差异需实测确认；
- 多 TCP 聚合需要双端协议改动并保持与旧版本 wire 兼容；
- tcp-v6 尚无端到端自动化测试，建议在实施任一改动前先补基准。
