# p2punch CLI (daemon) 设计

> **状态**：待审。审阅后转 writing-plans 生成任务级实施计划。

## Context（为什么做）

p2punch 当前只有桌面版（wails + Svelte），无法部署到无桌面环境：Linux 服务器、ARM 盒子（NAS、路由器、树莓派类设备）。这些设备通常作为 P2P 的**被动服务端**——桌面 p2punch 连上盒子、建隧道访问盒子上的服务（SSH/HTTP/RDP）。

目标：衍生一个 **daemon 版本**（`cmd/cli/`），后台常驻、REST API 管理、带 Web UI（复用桌面前端）、开机自连，交叉编译 Linux ARM。**尽可能重用现有代码**（internal/ 零改动，前端高复用）。

## 决策（已确认）

| 决策点 | 选择 | 理由 |
|---|---|---|
| CLI 形态 | **daemon + REST API** | 盒子常驻作被动服务端，远程/自动管理 |
| Web UI | **带，复用桌面前端** | 浏览器管理盒子，UI 已成型 |
| 启动行为 | **开机自连** | systemd + 持久化配置，盒子重启即恢复 |
| API 监听 | **0.0.0.0 无认证** | 内网信任环境，最方便（⚠️ 见风险） |

## 架构总览

```
┌─────────────────────────────────────────────────┐
│  cmd/cli/  (p2punchd 二进制)                     │
│  ┌───────────────────────────────────────────┐  │
│  │ main.go        flag 解析（-api -config）   │  │
│  │ daemon.go      HTTP server（0.0.0.0:port） │  │
│  │ api.go         REST handler + SSE 推送     │  │
│  │ connection.go  重连循环+退避（参考桌面）    │  │
│  │ events.go      SSE broadcast（emit→订阅）  │  │
│  └───────────────────────────────────────────┘  │
│  frontend/dist/  嵌入式 Web UI（go:embed）       │
└─────────────────────────────────────────────────┘
        │ 复用（零改动）
        ▼
┌─────────────────────────────────────────────────┐
│  internal/  （桌面版同款，全复用）                │
│  engine（5模式+secureUpgrade） session（API）     │
│  easyp2p netx secure（打洞+加密） tunnel transport│
│  crypto heartbeat netutil misc                   │
│  appcfg（新：config+roomid 移此，desktop+cli 共享）│
└─────────────────────────────────────────────────┘
```

## 复用边界

### 100% 零改动复用（internal/ 全部）
engine / session / easyp2p / netx / secure / tunnel / transport / crypto / heartbeat / netutil / misc。

- `engine.Deps` 用 `OnModeLog func(string)` 回调注入，CLI 传 `log.Printf` 即可，**不依赖 wails**。
- `session.Session` 接口（SendText/File/Speedtest/Tunnel/Run）CLI 直接调。

### 移到共享（internal/appcfg/，新）
`cmd/desktop/config.go`（Config struct + LoadConfig/SaveConfig）、`cmd/desktop/roomid.go`（defaultRoom/validateRoom/machineUUID）是**纯逻辑无 wails 依赖**，仅受 package main 限制。移到 `internal/appcfg/`，desktop + cli 都 import。

- `LoadConfig` 的 `defaultRoom()` 填充逻辑保留（CLI 也用硬件 ID 默认 room）。
- desktop 改 import `p2punch/internal/appcfg`（小重构，加测试保护）。

### CLI 独立写（参考桌面，不共享）
- `connection.go`（重连循环 + 退避）：桌面版耦合 `App.emit`（wails 事件）；CLI 用 SSE broadcast。**核心逻辑（runConnection 循环 + reconnectBackoff 退避）相同**，事件分发层不同。为避免过度抽象，CLI 独立写一份（~80 行，参考桌面 connection.go）。
- `launcher.go`（http/ssh/rdp 启动器）：桌面专属（开本机程序），CLI daemon 不需要（盒子无桌面）——**不复用**。

### 不复用（wails 桌面专属）
`app.go`（App 结构 + wails 绑定方法）、`events.go`、`main.go`（wails 启动）、`tray_*.go`、`icon.go`、`statemachine.go`（UI 状态机）。

## 前端复用策略（关键优势）

桌面前端数据层**集中在 2 个文件**：组件统一经 `api.js`（后端调用）+ `events.js`（事件订阅）访问后端，不直接碰 wails。

**复制** `cmd/desktop/frontend` → `cmd/cli/frontend`，仅改 3 处：

| 文件 | 桌面（wails） | daemon（REST） |
|---|---|---|
| `lib/api.js` | `import * as App from wailsjs/go/main/App` | `fetch('/api/...')` 各端点 |
| `lib/events.js` | `EventsOn('evt', cb)` | `new EventSource('/api/events')` 解析 SSE |
| `components/tabs/FilesTab.svelte` | `SelectFile()` 本地路径 + `SendFile(path)` | `<input type=file>` + multipart 上传 `/api/sendfile` |

其余组件（`App.svelte`、`ConnectTab`、`ChatTab`、`SpeedTab`、`TunnelsTab`、`stores.js`、`style.css`）**零改动**——它们只依赖 api.js + stores。

## REST API 设计

REST 端点对应桌面 wails 方法（一对一映射，降低前端改造）：

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/connect` | body `{room,modes,stun,mqttBrokers,listenPort}` → 启动连接 |
| POST | `/api/disconnect` | 断开 |
| GET | `/api/status` | `{state,transport,mode,local,remote}` |
| GET | `/api/config` | LoadConfig（含默认 room 填充） |
| POST | `/api/config` | SaveConnectConfig |
| GET | `/api/tunnels` | ListTunnelConfigs（含运行时状态） |
| POST | `/api/tunnels` | AddTunnelConfig |
| PUT | `/api/tunnels/:i` | UpdateTunnelConfig |
| DELETE | `/api/tunnels/:i` | RemoveTunnelConfig |
| POST | `/api/tunnels/:i/open` | OpenTunnel（盒子侧可能无意义，保留兼容） |
| POST | `/api/message` | `{text}` SendText |
| POST | `/api/speedtest` | `{mb}` |
| POST | `/api/sendfile` | multipart 上传 → daemon 临时存 → SendFile |
| GET | `/api/events` | **SSE**：推送 `status`/`modeLog`/`message`/`file`/`speed` 事件 |

SSE 事件格式：`event: status\ndata: {state:...}\n\n`，前端 `EventSource.addEventListener('status', ...)`。

## 代码组织

```
cmd/cli/
  main.go           flag（-api :8080 -config ~/.config/p2punch/cli.json -room -modes），加载配置→若持久化有 room 则自连
  daemon.go         *http.Server（0.0.0.0:api），路由注册，embed dist
  api.go            REST handler（上述端点）+ 业务调 engine/session/appcfg
  connection.go     runConnection 重连循环 + reconnectBackoff（参考桌面）+ SSE broadcast
  events.go         SSE hub（订阅/推送，替换 wails emit）
  embed.go          //go:embed frontend/dist
internal/appcfg/    （新，从 cmd/desktop 移入）
  config.go         Config + LoadConfig/SaveConfig（含 defaultRoom 填充）
  roomid.go         defaultRoom/validateRoom/machineUUID
  config_test.go, roomid_test.go
docs/
  p2punchd.service  systemd unit 模板
```

## 开机自连 + systemd

- daemon 启动：LoadConfig → 若 `Room != ""`（持久化或 flag 指定）→ 自动 `runConnection`（同桌面，重连循环+退避+隧道自愈）。
- flag 覆盖：`-room`/`-modes` 覆盖配置文件。
- `docs/p2punchd.service`：
  ```ini
  [Unit]
  Description=p2punch daemon
  After=network-online.target
  [Service]
  ExecStart=/usr/local/bin/p2punchd -api :8080
  Restart=on-failure
  [Install]
  WantedBy=multi-user.target
  ```

## 交叉编译

```bash
# Linux ARM64（主流盒子：树莓派4/5、现代安卓盒子）
GOOS=linux GOARCH=arm64 go build -o p2punchd_linux_arm64 ./cmd/cli
# Linux ARM 32（老盒子：树莓派3、部分路由器）
GOOS=linux GOARCH=arm GOARM=7 go build -o p2punchd_linux_arm ./cmd/cli
# Linux x86_64（服务器）
GOOS=linux GOARCH=amd64 go build -o p2punchd_linux_amd64 ./cmd/cli
```

前端构建：`cd cmd/cli/frontend && npm run build` → `dist/` → go:embed（同 wails 模式，但不用 wails build，用纯 vite）。

## 风险与权衡

1. **0.0.0.0 无认证**：内网信任假设。若盒子暴露公网，任何人可调 REST（连接/读消息/建隧道）。**缓解**：文档强调仅内网；后续可加 token（`-token` flag，API header 校验）作可选增强。
2. **文件上传**：daemon 无桌面，`SendFile(path)` 需浏览器 multipart 上传到 daemon 临时目录再发。临时文件清理 + 大文件内存（限制 multipart 大小，走临时文件流式）。
3. **config/roomid 移 internal/appcfg**：重构 desktop import，有测试保护（roomid_test/config_test 随迁），风险低。
4. **前端分叉**：cli frontend 复制独立，后续桌面/daemon 前端演进可能分叉。权衡：独立简单 vs 共享耦合。选独立（互不影响，符合"复制一份"指示）。
5. **ARM 上的 secure/easyp2p**：纯 Go + syscall（golang.org/x/sys），ARM 支持完好。DTLS/KCP/yamux 跨架构。无 cgo 依赖（关键，ARM 交叉编译友好）。

## 任务划分预览（for writing-plans）

1. **Phase 0**：抽 `internal/appcfg/`（config+roomid+测试），desktop 改 import，验证 desktop 不破。
2. **Phase 1**：`cmd/cli/` 骨架（main + daemon HTTP + 嵌入空 dist + 健康端点），交叉编译通过。
3. **Phase 2**：REST API（connect/disconnect/status/config + connection.go 重连 + SSE hub），无前端先 curl 验证。
4. **Phase 3**：隧道/消息/测速/文件 REST 端点。
5. **Phase 4**：前端复制 + api.js/events.js/FilesTab 改造，vite build + embed，浏览器端到端。
6. **Phase 5**：systemd unit + 开机自连 + ARM 交叉编译脚本 + 文档。
