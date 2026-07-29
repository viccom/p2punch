# CLAUDE.md

p2punch 是零基础设施的 P2P 桌面工具（wails v2 + Svelte 5）。fork gonc 的 `easyp2p`+`netx`+`secure` 作打洞与加密核心，应用层（session/tunnel/crypto/room）自研，参考 nattraversal 设计。

外部资料：
- `README.md` — 用户向导（特性 / 构建 / 运行 / 截图）
- `docs/superpowers/specs/2026-07-21-p2punch-design.md` — 设计 spec
- `docs/superpowers/plans/2026-07-21-p2punch-implementation.md` — 实施计划
- `docs/superpowers/specs/2026-07-22-p2punch-cli-design.md` / `2026-07-22-p2punch-relay-design.md` — CLI / relay 子系统设计
- `docs/superpowers/specs/2026-07-24-p2punch-ux-improvements-risk-assessment.md` — 近期 UX 改进方案

---

## 1. 项目地图

### 1.1 目录职责

```
cmd/desktop/             wails 桌面（Svelte 5 Tab：Connect/Chat/Speed/Files/Tunnels；wails 桥接在 frontend/wailsjs/）
cmd/cli/                 CLI daemon 二进制（HTTP REST + 嵌入 Web UI，复用 internal/ + cmd/cli 自有 config/roomid）
cmd/relaysrv/            v4-relay 兜底服务器（独立二进制：token 配对 + io.Copy 透传 + 可选内嵌 STUN + admin HTTP）
internal/session/        统一会话层（secure 后端 + StreamMux：消息/文件/测速/隧道）
internal/engine/         5 模式编排 + secureUpgrade + Registry/DefaultModes
internal/easyp2p/        fork gonc（MQTT 信令/多 STUN/NAT 分类/打洞/LAN）→ connected conn + SharedKey
internal/secure/         fork gonc（DTLS+KCP+TLS 协商：DoNegotiationContext → NegotiatedConn）
internal/netx/           fork gnc（ControlUDP/TCP 设 SO_REUSEADDR/PORT、BoundUDPConn、ConnFromPacketConn）
internal/crypto/         ECDHE(P-256)+HKDF 密钥协商（sharedKey 来源；无自造加密层）
internal/tunnel/         端口映射（TCP/UDP，基于 StreamMux）
internal/transport/      TCP/UDP buffer 调优（TuneTCPConn/TuneUDPBuffers/ClearUDPDeadlines）
internal/{heartbeat,netutil,misc}/   辅助
docs/                    systemd unit + 交叉编译脚本 + 设计/计划文档
```

### 1.2 关键入口

- `cmd/desktop/app.go` — wails App 绑定（Connect / SaveConnectConfig / LoadConfig / TunnelConfigs CRUD）
- `cmd/desktop/frontend/src/main.js` — Svelte 5 mount 入口
- `cmd/desktop/frontend/src/App.svelte` — Tab 容器
- `cmd/desktop/frontend/src/lib/api.js` — wails `go/main/App` 代理
- `cmd/cli/daemon.go` — CLI 启动 + `-room` 标志
- `cmd/relaysrv/main.go` — relaysrv 监听 + token 配对
- `internal/engine/registry.go` — 5 模式注册表 + `DefaultModes` / `AllModes`
- `internal/session/session.go` — `NewSession` / `OpenStream` / `AcceptStream`
- `internal/crypto/ecdhe.go` — ECDHE→HKDF→SharedKey

### 1.3 数据流

`easyp2p` 打洞产出 **connected** `net.Conn`（`*net.UDPConn`/`*net.TCPConn`）+ ECDHE `SharedKey` → `engine.secureUpgrade`（`secure.DoNegotiationContext` + yamux → `StreamMux`）→ `session.NewSession` → `desktop` 调用。

### 1.4 连接策略栈

| 模式 | 说明 | 默认链 |
|------|------|--------|
| `lan` | 同子网 LAN 直连（多播发现 + TCP probe） | 是 |
| `tcp-v6` | IPv6 双向 TCP probe（无 NAT）+ secure(TLS) | 是 |
| `udp-v6` | IPv6 直连 UDP + secure(DTLS+KCP) | 是 |
| `udp-v4` | IPv4 UDP 打洞（低 TTL + 600 端口生日悖论）+ secure(DTLS+KCP) | 是 |
| `tcp-v4` | IPv4 TCP 打洞（+100 偏移 + 600×3 端口）+ secure(TLS) | **否**（国内成功率 <10%，TCP SYN 随机端口爆破易触发运营商/路由器端口扫描检测致本地网络瘫痪，但仍可手选） |
| `v4-relay` | MQTT 换 ECDHE 密钥 → VPS relaysrv TCP 中转 + secure(TLS PSK) | **否**（对称 NAT 等硬穿透失败时手选） |

默认链 `lan,tcp-v6,udp-v6,udp-v4`，按序尝试首个成功者胜。`v4-relay` 需配 `-relay <host:port>` 指向自部署 relaysrv；空则 `ModeV4Relay` 返 err。详见 `internal/engine/mode_v4_relay.go` + `internal/easyp2p/relay_keyx.go`。

### 1.5 信令协议

- 两端并发连 3 个公共 MQTT broker，订阅 `nat-exchange/<sha256(salt‖md5(room))[:16]>/...`
- STUN 并发查多服务器（国内优先）→ NAT 三分类（easy/hard/symm）
- MQTT ExchangeAddress（含 ECDHE 公钥）+ SelectRole + 打洞 + 三次握手

---

## 2. 常用命令

### 2.1 桌面（wails）

```bash
cd cmd/desktop && wails build     # 产物 build/bin/desktop.exe（单 exe 绿色版）
cd cmd/desktop && wails dev       # 开发模式（热重载）
```

### 2.2 CLI daemon

```bash
# 本机
( cd cmd/cli/frontend && npm install && npm run build )
go build -o p2punchd ./cmd/cli
# 一键构建（统一入口 bash build.sh [all|cli|relay|desktop|publish]，产物 build/）：
#   cli      CLI daemon（windows×{amd64,arm64} + linux×{amd64,arm64,armv7}，版本注入）
#   publish  CLI 全平台（linux/windows/darwin × amd64/arm64/armv7）+ latest.json + scp 上传升级服务器
bash build.sh cli                 # 构建 CLI（产物 build/p2punchd-*）
bash build.sh publish             # publish 全平台到升级服务器（px:/lhcos-data/appupdater/p2punch → https://fs.px.metme.top/app/p2punch）
```

### 2.3 relaysrv（v4-relay 兜底服务器，部署在公网 VPS）

```bash
go build -o relaysrv ./cmd/relaysrv                                  # 本机
GOOS=linux GOARCH=amd64 go build -o relaysrv ./cmd/relaysrv          # 交叉编译 Linux
```

`relaysrv` 零状态、不解密——加密由两端 TLS PSK 端到端完成，relay 仅看密文。flag：

| flag | 默认 | 用途 |
|------|------|------|
| `-relay` | `:9999` | relay TCP 监听地址（两端连这里配对） |
| `-stun` | 空 | 内嵌 STUN UDP 响应器地址（空=关，如 `:3478`） |
| `-admin` | 空 | admin HTTP（`/health`+`/stats`）地址（空=关，建议 `127.0.0.1:9998`） |

systemd unit：`docs/relaysrv.service`。

### 2.4 Go

```bash
go build ./...                    # 仅编译
go test ./...                     # 全测试
go test -race ./...               # 并发安全
go vet ./cmd/... ./internal/...   # 静态检查（无 linter 工具链，go vet 是唯一层级）
```

### 2.5 桌面前端（vitest 单元测试仅覆盖 `src/lib/**`）

```bash
cd cmd/desktop/frontend
npm install
npm test            # vitest run；当前 9/9（roomHistory 纯函数）
npm run build       # vite build；产物 dist/ 由 wails:embed 打包进 exe
```

---

## 3. 编码约定

### 3.1 风格

- 输出走 `log.Printf`（带时间戳），无结构化日志
- 注释 / 日志中文，标识符英文
- conventional commits（`feat:` / `fix:` / `docs:` / `chore:` / `refactor:` / `test:`）
- `internal/` 下每包单一职责
- 前后端命名一致，不做名称映射（如 `modes` / `room` / `relayServer` 同名跨端）
- Go：显式错误处理 + `errors.New(fmt.Sprintf(...))`；不吞错
- Svelte 5：默认 legacy 模式（`import { get } from 'svelte/store'`），顶层 `let` 自动响应式；不强制 runes
- 前端测试仅纯函数（`src/lib/**`），不挂 Svelte 组件（`vite-plugin-svelte × vitest 2` 启动钩子不兼容）

### 3.2 硬约束（修改传输 / NAT / secure 逻辑前必读）

> 违反任何一条都可能让 NAT 映射失效、加密降级或本地网络瘫痪。

1. **UDP 打洞 socket 是 connected 的**（已建立 NAT 映射、固定对端）。`secureUpgrade` 内部经 `secure.DoNegotiationContext` 用 `netx.PacketConnWrapper`+`BoundUDPConn` 处理 connected socket，**不重绑 unconnected**（重绑 = 新源端口 = NAT 映射失效）。这是取代 quic-go（要求 unconnected，重绑破坏映射）的根本差异。
2. **secure 配置按传输类型**：UDP=`dtls`+`KcpWithUDP`+`KcpEncryption=false`（DTLS 已加密，KCP 不重复加密）；TCP=`tls13`+`KeepAlive=30`（SO_KEEPALIVE 探测半开连接）。`KeyType=PSK`，`Key=hex(sharedKey)`，`InsecureSkipVerify=true`（认证由 PSK 派生 ECDSA 证书 pinning `VerifyPeerCertificateByPSK` 完成，非 PKI）。
3. **yamux Client/Server 必须配对**：v4/lan 沿用打洞 `info.IsClient`；v6 双向 probe 用地址字典序定角色。两端天然配对。
4. **`StreamMux` 接口统一**（`OpenStream`/`AcceptStream`/`Close`）——消灭了 quic/tcp 双后端。session/tunnel/filetransfer/speedtest 全只依赖 `StreamMux`+`net.Conn`。**不要**再为不同传输写多套实现。
5. **STUN 国内公共优先**：`STUNServers` 列表国内节点（miwifi/hitv/bilibili）在前，`GetPublicIP` 并发查询取**首个响应**——国内低延迟自然优先。勿改回纯国外（国内被墙，0 响应）。
6. **`secure.NegotiatedConn.Close` 级联关闭**所有 ConnLayers（含底层打洞 socket）。session 层无需手动关 UDP socket。
7. **重连退避**（`connection.go reconnectBackoff` 5/10/20/40/60s）：防 UDP 打洞包累积爆 conntrack 致本地网络瘫痪。勿改回 3s 固定无限重连。
8. **room 校验** 8-32 字符 `[a-zA-Z0-9_-]`（`validateRoom`），默认硬件 ID 派生（`defaultRoom`：Win `MachineGuid`/Linux `/etc/machine-id`/Mac `IOPlatformUUID` → SHA256 → base36[:12]）。`LoadConfig` 在 Room 为空时填充。

### 3.3 加密

- 密钥协商：ECDHE(P-256) → HKDF → 32B `SharedKey`（`internal/crypto/ecdhe.go`）
- 传输加密由 secure 层负责：UDP 走 DTLS+KCP，TCP 走 TLS1.3，PSK = `hex(SharedKey)` 派生 ECDSA 证书做相互 pinning
- 不再有 AES-GCM 自造加密层（迁移前 `crypto.NewEncryptedConn` 已删，避免与 secure 双重加密）

### 3.4 room 机制

- 默认：硬件 ID 派生（见 3.2.8），`LoadConfig` 在 Room 为空时填充
- 可手动输入 / 🎲 随机生成 / 持久化（下次启动回填）
- **两端默认 room 不同**（各自硬件 ID 派生），连接需手动协调一致：一方告知 room，另一方输入覆盖
- room 即 MQTT 信令 PSK + ECDHE 上下文，两端必须一致
- 桌面端最近用过的 room + 备注：localStorage `p2punch.roomHistory.v1`（仅前端偏好，不入 Go 配置）

---

## 4. 验证规则

### 4.1 改了哪类代码 → 跑哪些测试

| 改动类型 | 必须跑 | 期望输出 |
|---------|--------|---------|
| `internal/session/` / `internal/tunnel/` / `internal/transport/` / `internal/secure/` / `internal/netx/` | `go test ./internal/session ./internal/tunnel ./internal/transport ./internal/secure ./internal/netx ./cmd/relaysrv -run '^TestRelay_|^TestSTUN_' -race` | 全部 ok；无数据竞争 |
| `internal/engine/`（模式编排）| `go test ./internal/engine ./internal/session` | 全部 ok |
| `internal/easyp2p/`（打洞/信令）| `go test ./internal/easyp2p` — **含公共 MQTT 集成测试通常不可达**（网络受限），允许 `TestE2E_V4Relay` / `TestExchangeRelayKey` 失败，但要在交付里明确记录 | 其它用例 ok |
| `cmd/desktop/*.go`（wails 桥接）| `go test ./cmd/desktop` | ok |
| `cmd/cli/*.go` | `go test ./cmd/cli` | ok |
| `cmd/relaysrv/*.go` | `go test ./cmd/relaysrv` — 同上 MQTT 测试可失败 | 非 MQTT 用例 ok |
| 前端 Svelte 组件 | `cd cmd/desktop/frontend && npm run build`（编译 + 既有 a11y warnings 不再恶化） | ✓ built |
| 前端 `src/lib/**` 纯函数 | `cd cmd/desktop/frontend && npm test` | 9/9（或现有通过数+新增数） |
| 跨端（前端 + 后端） | 两端分别跑对应测试 | 各自 ok |
| 文档 / spec / 计划 | 不需要测试；要求 review 自检（占位/矛盾/范围/歧义） | n/a |

### 4.2 什么输出算"完成"

- 所有目标文件落盘 + 已 `git add`（不一定是已 commit）
- 上述测试命令全部按改动类型跑过，输出符合 4.1 期望
- 跨端时前端 + 后端同步构建（`cmd/desktop/frontend` 与 `cmd/cli/frontend` 都 `npm run build`）
- 提交信息 conventional commit，无 `Co-Authored-By` trailer
- `reasonix.toml`（本地 Reasonix 配置）保持 untracked
- 已知遗留（如公共 MQTT 集成测试不可达）在交付总结里显式列出，**不**静默跳过

### 4.3 自检硬性

- 不通过 → 不允许声明"完成"
- 公共 MQTT 集成测试如未通过，必须在交付中显式标记为"已知非阻断"
- 任何"我跑了应该没问题"或"我猜能过"的话术等同于未验证

---

## 5. 常见流程

### 5.1 客户端运行时（进入连接后）

ChatTab 文本消息 / FilesTab 文件传输（拖拽）/ SpeedTab 测速 / TunnelsTab 端口映射（http/ssh/rdp 启动器）。隧道配置持久化 + 重连自愈。

### 5.2 新增桌面 Tab

1. `cmd/desktop/frontend/src/components/tabs/<Name>Tab.svelte` 新建组件
2. `cmd/desktop/frontend/src/App.svelte` 在 `TABS` 数组 + `tt(q, ...)` 分支里挂载
3. 需要后端：先在 `cmd/desktop/app.go` 加 wails 绑定（`App` struct 方法），`wails generate module` 重新生成 `frontend/wailsjs/`
4. 纯前端逻辑：抽到 `cmd/desktop/frontend/src/lib/<name>.js`，在组件内 import
5. 跑：`npm test`（如有纯函数 helper）+ `npm run build` + `wails dev` 肉眼验证
6. **提交 dist/**（`wails:embed` 打包到 exe）

### 5.3 新增 API（wails 桥接或 CLI REST）

**wails（桌面）**：
1. `cmd/desktop/app.go` 加方法，导出供 `frontend/wailsjs/go/main/App` 重新生成
2. `cmd/desktop/frontend/src/lib/api.js` 加 wrapper
3. 组件内 import 调用
4. 跑：`go test ./cmd/desktop` + `npm run build`

**CLI REST**：
1. `cmd/cli/api.go` 加 handler，注册到路由
2. 写测试：`cmd/cli/api_test.go`（已有模式，参考 `handleConfig` / `handleConnect`）
3. 跑：`go test ./cmd/cli`
4. 前端：`cmd/cli/frontend/src/lib/api.js` 调用 fetch/SSE

### 5.4 新增持久化字段

- `cmd/desktop/config.go` `Config` struct 加字段 + `defaultRoom()` 衍生逻辑
- `cmd/desktop/app.go` `SaveConnectConfig` / `LoadConfig` 读写新字段（注意保留 `TunnelConfigs` 不被覆盖）
- 前端：`cmd/desktop/frontend/src/lib/api.js` + ConnectTab 模板 + 必要的 localStorage（与 Go 配置分开）
- CLI 端若需要：`cmd/cli/config.go` 对称扩展
- 兼容旧配置文件：新字段缺省值要能在 `LoadConfig` 读不到时安全 fallback
- 跑：`go test ./cmd/desktop` + `npm run build`（如有前端）

### 5.5 新增连接模式

- 5 模式新增是 breaking change（影响 `internal/engine/registry.go` `AllModes` / `DefaultModes` / `MODE_LIST` 三处一致性）
- 在 `internal/engine/` 新建 `mode_<name>.go`，实现 `Mode` 接口
- `internal/engine/registry.go` 注册；同时同步前端 `MODE_LIST`（`cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte` + `cmd/cli/frontend/src/components/tabs/ConnectTab.svelte`）
- 跑：`go test ./internal/engine ./internal/session`

### 5.6 文档/计划

- 设计 → `docs/superpowers/specs/YYYY-MM-DD-<topic>-design.md`，自检（占位/矛盾/范围/歧义），用户 review 后才进入实施
- 实施 → `docs/superpowers/plans/YYYY-MM-DD-<topic>.md`，按 TDD bite-sized step 组织

---

## 6. 安全边界

### 6.1 不可改 / 慎改

- `internal/netx/` / `internal/secure/` / `internal/easyp2p/`：fork 自 gonc/gonc，原则上不重写内部；扩展应加在新包而非修改 fork 内核
- `internal/crypto/ecdhe.go`：密钥协商核心，**改前必须 review 整条 ECDHE→HKDF→PSK 链路**
- `internal/transport/` 的 `SO_REUSEADDR` / `SO_REUSEPORT` 设置：动这里会破坏打洞 socket 复用
- `cmd/relaysrv/` 的 token 配对逻辑：动这里会破坏 ECDHE→token 链路，relay 即不再零信任
- wails 生成的 `cmd/desktop/frontend/wailsjs/`：不要手改，wails 会重生成

### 6.2 需先确认才执行的操作

- 推送 (`git push`) 到 `master` / `main` 之外的分支：必须先与用户确认远端
- 删分支 / 删 tag / `git reset --hard` / 改写历史（`rebase -i` 后 push force）：必须先确认
- 修改 public release（`bash build.sh`、发布到 GitHub）：先确认签名/版本号
- relaysrv 部署到生产 VPS：先确认 vps 配置 + token 派生正确
- 修改 `STUNServers` 公共列表顺序：先确认 NAT 国内低延迟优先不被破坏

### 6.3 不输出 / 不记录

- 不要把 `SharedKey` / `ECDHE 公钥` / MQTT broker 凭据 打印到日志（`log.Printf`）
- 不要把 room 历史（localStorage 内容）写进 git 仓库（不进 Go 配置）
- 不要把 wails 生成的私钥 / dev 证书入仓
- 错误日志里不要含完整 broker / peer URL 含敏感参数（只记 host:port）
- relaysrv 启动时不要 `-relay 0.0.0.0:9999` 对公网开放 admin 端口（默认关闭，建议 `127.0.0.1:9998`）

### 6.4 不静默跳过的失败

- 任何测试 FAIL：禁止在交付中宣称"测试通过"
- 任何 `go build` 错误：禁止在交付中宣称"构建完成"
- 任何"应该是这样"的猜测：必须先验证再写进交付
- 任何被跳过的相关测试：在交付里显式标注"已跳过 X，原因 Y"

### 6.5 自升级端点的部署安全

- CLI daemon 的 `POST /api/update` 可远程触发**二进制替换 + 进程重启**（断开活跃 P2P 连接）；`-api` 默认 `:45580` 监听所有接口且无鉴权（既有架构，与 `/api/connect`、`/api/sendfile` 等一致）
- 切勿将 daemon 直接暴露到公网 / 不可信网络；仅限可信内网（盒子在 NAT 后），公网访问必须前置认证网关（nginx + token）
- 远程运维升级优先走 SSH 本地执行 `p2punchd -self-update`，而非 REST `POST /api/update`
- 自升级安全性由 sha256 校验 + HTTPS（默认源）+ 受控升级服务器（`UPDATE_BASE`）三重兜底；但 `P2PUNCH_UPDATE_URL` 可被 env 覆盖为 http，生产环境勿误配
- 整体的 REST 鉴权（含 update 端点 token 化）是独立议题，不在自升级功能范围内；本轮仅文档警示，不改监听/鉴权代码

---

## 7. 交付格式

每次完成开发动作，**最后一条消息**必须包含以下结构（不漏项、不多空话）：

### 7.1 改动总结

- 文件清单：每文件 `path:line-range` + 一句话变更
- 新增 / 删除 / 依赖 / 迁移（如有）
- 关联 issue / spec / plan 路径

### 7.2 验证命令与结果

逐条列出本轮实际跑过的命令，附**关键输出尾**（不是 PASS/FAIL 字面）：

```bash
# 例如
$ go test ./internal/session ./internal/engine
ok  p2punch/internal/session  0.421s
ok  p2punch/internal/engine   0.161s

$ cd cmd/desktop/frontend && npm test
Test Files  1 passed (1)
     Tests  9 passed (9)

$ cd cmd/desktop/frontend && npm run build
dist/index.html                 0.39 kB │ gzip:  0.28 kB
dist/assets/index-CRAaa4Rc.js  66.53 kB │ gzip: 25.09 kB
✓ built in 716ms
```

### 7.3 风险与未覆盖点

- 已知遗留（公共 MQTT 集成测试不可达 / wails 不支持 headless / 端口被占用 / 跨平台未测等）
- 假设（外网可达 / 端口可用 / vps 配置正确等）
- 显式标"未跑：X"，避免读者误以为已覆盖

### 7.4 后续可执行的下一步（如有）

- 是否需要我跑 X / 推送到 Y / 写 Z
- 留白 = 本轮结束，无下一步

---

## 附：最近一次更新

- 2026-07-24 重构为 7 大类（项目地图 / 常用命令 / 编码约定 / 验证规则 / 常见流程 / 安全边界 / 交付格式），加入验证规则、常见流程、安全边界、交付格式 4 个新章节；保留 8 条硬约束与连接策略栈
- 2026-07-23 首次成文（项目概览 / 构建 / 分层架构 / 连接策略栈 / 关键不变量 / 加密 / room / 信令 / 客户端运行时 / 代码风格 / 设计文档）
