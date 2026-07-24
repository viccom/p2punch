# p2punch 使用体验改进方案与风险评估

> **日期**：2026-07-24  
> **状态**：需求 1（CLI room）/ 需求 4（文件接收目录）技术方案已确认（2026-07-24 复核，见 §3.1 / §3.4 末尾"已确认技术方案"）；需求 2 / 3 沿用原方案，尚未进入实现  
> **仓库**：`E:\github.com\p2punch`  
> **关联架构**：`CLAUDE.md`、`docs/superpowers/specs/2026-07-21-p2punch-design.md`  
> **范围**：CLI room 约束、desktop room history、relaysrv 内嵌 Mochi MQTT、文件接收目录

---

## 1. 文档目的

本文将前文对四项使用体验改进的分析固化为可执行的设计和风险评估，作为后续实现前的约束基线。

本文只定义方案、影响范围、风险、测试和分阶段实施顺序，**不包含本次功能实现**。

核心原则：

1. 当前 p2punch 已经可以稳定使用，改动必须优先保持现有连接、加密、session 和 relay 行为。
2. 能在前端解决的问题不扩展到 Go 后端。
3. 必须以后端校验作为 CLI/API 的最终安全边界，不能只依赖 UI 隐藏输入框。
4. 文件接收目录为空时继续保存到 CWD，避免无必要的默认行为变化。
5. Mochi broker 默认关闭，避免影响现有 relaysrv 部署。
6. 不在本次范围内顺带修改文件协议、加 checksum、替换公共 broker fallback 或引入用户认证系统。

---

## 2. 当前仓库基线

### 2.1 CLI room 当前行为

当前 CLI 实际允许前端修改 room，与目标需求存在冲突：

- `cmd/cli/frontend/src/components/tabs/ConnectTab.svelte:12`
  - room 是前端可编辑状态。
- `cmd/cli/frontend/src/components/tabs/ConnectTab.svelte:91-95`
  - 提供 room 输入框和随机 room 按钮。
- `cmd/cli/frontend/src/components/tabs/ConnectTab.svelte:39-55`
  - 前端校验 room 后调用 `connect()`，随后调用 `saveConnectConfig()`。
- `cmd/cli/api.go:44-80`
  - `handleConnect` 接受请求体中的 `opts.Room`。
- `cmd/cli/api.go:114-145`
  - `handleConfig` 会把请求中的 room 持久化。
- `cmd/cli/daemon.go:44-62`
  - `NewDaemon` 只在传入 `-room` 时覆盖已加载配置；未传时继续使用配置文件 room。
- `cmd/cli/config.go:81-97`
  - 配置文件中已有自定义 room 时会保留。
- `cmd/cli/roomid.go`
  - 已有本机 ID 派生的 `defaultRoom()` 和 room 校验能力。

### 2.2 desktop room 当前行为

desktop 当前只保存最后一次连接配置：

- `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte:12-55`
  - room 可以编辑，连接后保存。
- `cmd/desktop/config.go:22-30`
  - `Config` 没有 room history 字段。
- `cmd/desktop/app.go:324-335`
  - `SaveConnectConfig` 只更新连接字段并保留 `TunnelConfigs`。
- `cmd/desktop/frontend/src/`
  - 当前没有 `localStorage`、`sessionStorage`、历史 room 或相关 storage helper。

### 2.3 MQTT 与 relaysrv 当前行为

p2punch 当前使用公共 MQTT broker：

- `internal/easyp2p/p2p.go:38-44`
  - 默认 broker 为 `broker.hivemq.com`、`broker.emqx.io`、`test.mosquitto.org` 的 TCP 1883 地址。
- `internal/easyp2p/mqtt_signal.go:70-146`
  - MQTT signal session 并发连接配置列表中的 broker。
- `internal/easyp2p/mqtt_signal.go:156-183`
  - 已支持 `tcp://`、TLS scheme 和 `servername` query。
- `internal/easyp2p/p2p.go:2490-2504`
  - 已有 `ParseMQTTServerV3()`。
- `cmd/cli/connection.go:20-26`
- `cmd/desktop/connection.go:19-24`
  - 自定义 broker 会被放在默认 broker 前面，默认列表作为 fallback。

当前 `cmd/relaysrv/main.go` 只负责：

- relay TCP listener；
- 可选 STUN；
- 可选 admin HTTP；
- relay token 配对和密文透传；
- signal 退出和 graceful shutdown。

当前 relaysrv 没有 MQTT server。

本地 sibling 仓库 `E:\github.com\mochi-mqtt-server` 当前为 `v2.7.9`，其 `cmd/main.go` 已展示 `mqtt.New()`、`auth.AllowHook` 和 TCP listener 的基本集成方式。该 sibling 仓库存在未跟踪文件，不应作为 p2punch 的源码或二进制依赖直接复制。

### 2.4 文件接收当前行为

文件接收核心位于 `internal/session/filetransfer.go`：

- `HandleFileRX()` 当前在 `internal/session/filetransfer.go:141-205`。
- 当前通过 `uniqueCreate(fileName)` 保存文件，因此目标目录是进程 CWD。
- 已有文件名安全处理：
  - `filepath.Base()`；
  - 拒绝 `/` 和 `\\`；
  - 拒绝 Windows 保留设备名；
  - `O_EXCL` 同名防覆盖；
  - 失败时删除残缺文件。
- 单文件最大值为 `MaxFileSize = 1 << 30`。
- `internal/session/session_secure.go:314-359`
  - 在 stream accept loop 中识别 `FileMagic`，并调用 `HandleFileRX()`。
- `cmd/desktop/connection.go:134-143`
- `cmd/cli/connection.go:133-143`
  - 通过 `session.WithOnFileReceived()` 将结果发送给前端。
- `cmd/desktop/frontend/src/components/tabs/FilesTab.svelte:36-40`
- `cmd/cli/frontend/src/components/tabs/FilesTab.svelte:39-44`
  - 当前 UI 明确说明接收方保存到工作目录。

---

## 3. 需求与目标行为

### 3.1 需求一：CLI room 严格限制

#### 已确认的目标语义

用户已确认：

1. CLI 前端不能修改 room。
2. 未传 `-room` 时，使用当前机器的 `defaultRoom()`。
3. 旧配置文件中已有的自定义 room 必须忽略。
4. 传入 `-room` 时，只改变本次运行时的有效 room。
5. `-room` 不自动写回配置文件。

#### 目标行为

```text
启动 CLI
  ├─ 有 -room
  │    ├─ 校验合法性
  │    ├─ 使用该 room 运行
  │    └─ 不自动持久化
  └─ 无 -room
       ├─ 计算 defaultRoom()
       ├─ 忽略配置文件中的旧自定义 room
       └─ 使用本机默认 room 运行
```

CLI 前端应只展示有效 room，不提供输入框和随机按钮。

#### 后端强制规则

不能只修改前端。后端需要满足：

- `handleConnect()` 不能接受请求体 room 覆盖 effective room；
- `handleConfig()` 不能用请求体 room 修改配置或运行时 room；
- 请求缺少 room 时可以自动补成 effective room；
- 请求携带不同 room 时建议返回 `400`，明确提示 room 由 CLI 启动参数或本机 ID 决定；
- `GET /api/config` 返回当前实际生效的 room；
- `NewDaemon()` 在没有 `roomOverride` 时强制使用 `defaultRoom()`。

#### 兼容性说明

这是四项改进中唯一明确改变已有用户行为的需求。

如果旧配置为：

```json
{
  "room": "old-custom-room"
}
```

升级后直接运行 CLI，不再加入 `old-custom-room`，而会进入本机 `defaultRoom()`。

因此发布说明必须明确：

- 旧版本依赖自定义 room 的 CLI 用户需要改为显式使用 `-room`；
- 多节点部署需要统一启动参数；
- 配置文件中的旧 room 不再作为 CLI room 来源。

#### 已确认技术方案（2026-07-24 复核）

**结论**：需求 1 不能"只改前端"。CLI 前端经 HTTP REST 访问 daemon，隐藏输入框不阻止直接调用 API（`POST /api/connect` / `/api/config` 仍可带任意 room）；且"默认本机 id"本身就是后端 room 来源逻辑，前端无法实现。后端改动全部隔离在 `cmd/cli/daemon.go` + `cmd/cli/api.go`，**不触碰** easyp2p/secure/session/engine 任何连接核心。

**根因**：`config.go:84-97` `LoadConfig` 仅在配置文件 `Room` 字段为空时才调 `defaultRoom()`；`daemon.go:46-48` `NewDaemon` 仅在传入 `-room` 时覆盖。因此未传 `-room` 时运行时 room = 配置文件存的 room（可能是旧版自定义值），而非本机 id。要让"默认本机 id"生效，必须改 `NewDaemon` 的 room 来源。

**effective room 定义**：

```text
effective room = (-room 非空) ? flag 值 : defaultRoom()
```

配置文件 `room` 字段对 CLI 运行时**不再起作用**，仅作上次运行快照（见"持久化语义"）。

**改动清单**：

| # | 文件 / 位置 | 改动 |
|---|---|---|
| 1 | `cmd/cli/daemon.go` `NewDaemon` | room 来源唯一化：`-room` 非空用 flag，否则强制 `defaultRoom()`，**无视配置文件旧 room** |
| 2 | `cmd/cli/daemon.go` | 新增 `effectiveRoom()` 快照读（持 `d.mu` 读 `d.cfg.Room`） |
| 3 | `cmd/cli/api.go` `handleConnect` | 忽略请求体 `opts.Room`，强制 `opts.Room = d.effectiveRoom()` |
| 4 | `cmd/cli/api.go` `handleConfig` | 不接受请求体 room 覆盖；持久化时 `cfg.Room = d.effectiveRoom()` |
| 5 | `GET /api/config` | 无需改（已返回含 effective room 的 `d.cfg`） |
| 6 | `cmd/cli/frontend/.../ConnectTab.svelte` | 移除 room 输入框与随机按钮，只读展示 `GET /api/config` 的 room |

关键伪代码：

```go
// NewDaemon —— room 来源唯一化
if roomOverride != "" {
    cfg.Room = roomOverride   // -room 本次运行时生效
} else {
    cfg.Room = defaultRoom()  // 无视配置文件旧 room，强制本机 id
}

// handleConnect —— 忽略请求体 room
opts.Room = d.effectiveRoom()
// validateRoom / ParseModes / runConnection 后续不变

// handleConfig —— 不接受请求体 room
cfg.Room = d.effectiveRoom()  // 保留 effective room
// Modes/STUN/MQTTBrokers/RelayServer/ListenPort 照常接受
```

**持久化语义**：`handleConfig` 的 `SaveConfig` 会把 effective room 写回配置文件 `room` 字段；下次启动 `LoadConfig` 读到它，但 `NewDaemon` 立即用 `defaultRoom()`/`-room` 覆盖，故对运行时无影响，仅作快照。`LoadConfig`/`SaveConfig` 结构不变。

**不触碰的稳定核心**：`runConnection`（`connection.go:28`）`deps.Room = opts.Room` → `engine.Deps.Room`（字符串）→ 打洞。room 来源变化对 engine/easyp2p/secure/session/yamux/relay 透明，连接、加密、打洞、relay 行为零影响。这是"改后端"与"破坏稳定性"不划等号的具体依据。

---

### 3.2 需求二：desktop room history

#### 推荐方案

使用 desktop 前端 `localStorage`，不扩展 Go `Config`，不修改 Wails bindings。

建议 key：

```text
p2punch.roomHistory.v1
```

建议数据结构：

```js
[
  {
    "room": "example-room",
    "note": "家里电脑",
    "lastUsed": 1721817600000
  }
]
```

#### 目标行为

- Room 输入框仍然允许手动输入新 room；
- 增加历史 room 下拉选择；
- 增加可选备注字段；
- 选择历史项后自动填充 room 和备注；
- 同一 room 去重并移动到顶部；
- 最多保留 20 条；
- storage JSON 损坏时回退为空列表；
- 连接请求被接受后记录为最近使用；
- 清空浏览器 storage 不影响 Go 配置和网络连接。

推荐使用 `<select>` 展示历史项，而不是单独依赖 `<datalist>`，因为 `<select>` 更容易稳定地同步 room 与备注。

#### 连接成功语义

当前 `connect()` 返回只代表连接循环已经启动，不代表底层 P2P 已经连接成功。

第一版建议把历史定义为“用户使用过的 room”，在 `connect()` 请求被接受后记录。如果未来需要只记录真正连接成功的 room，再改为监听 `status:changed` 事件。

#### 安全与数据边界

room 与 MQTT 信令 PSK 相关，`localStorage` 中的 room 是明文保存。该行为由需求明确要求，可以接受，但不应将备注用于保存其他敏感信息。

CLI 不实现 room history，因为 CLI room 被设计为不可由前端修改。

---

### 3.3 需求三：relaysrv 集成 Mochi MQTT

#### 已确认的启动方式

用户已确认使用：

```bash
relaysrv -broker <addr>
```

例如：

```bash
relaysrv -relay :9999 -broker :1883
```

其中：

- `-broker ""`：关闭内嵌 MQTT；
- `-broker :1883`：监听本机所有默认接口的 TCP 1883；
- `-broker 127.0.0.1:1883`：仅监听本机；
- `-broker 0.0.0.0:1883`：显式监听全部 IPv4 接口。

#### 目标架构

建议新增：

```text
cmd/relaysrv/broker.go
```

由该文件封装：

- 创建 `mqtt.Server`；
- 添加匿名访问策略；
- 创建 `listeners.NewTCP()`；
- 启动 `server.Serve()`；
- 暴露关闭能力。

`cmd/relaysrv/main.go` 只负责参数解析、启动和关闭协调。

#### 依赖策略

正式依赖使用 Go module：

```text
github.com/mochi-mqtt/server/v2 v2.7.9
```

不提交绝对路径 `replace`，不依赖本地 `.exe`，不复制 sibling 仓库未跟踪文件。

#### 与 p2punch 客户端的关系

启动 relaysrv 的 `-broker` 不会自动通知客户端。

客户端仍需显式配置：

```text
tcp://relay-host:1883
```

配置入口：

- desktop Connect 页面里的 `MQTT Brokers`；
- CLI 的 `cli.json`；
- CLI `/api/config`。

当前自定义 broker 的行为是“优先使用，公共 broker fallback”，不是完全替换默认 broker。如果未来需要强制所有信令只走自建 broker，需要另行设计 `disable-default-fallback` 语义，不放入本次最小改动。

#### relay 与 broker 的职责边界

```text
MQTT broker
  → 只负责信令和 ECDHE 公钥交换

relay TCP :9999
  → 负责两端 TLS/yamux 密文透传

两端 p2punch
  → 负责真正的端到端加密和 session
```

Mochi broker 不解密 relay 数据，也不替代 relay TCP listener。

#### 匿名 broker 风险边界

“无需认证”表示不要求 username/password，不表示可以忽略公网服务风险。

直接使用 `auth.AllowHook` 可能允许任意匿名用户：

- 连接 broker；
- 订阅任意 topic；
- 发布任意 topic；
- 消耗连接和消息资源。

最低限度应评估：

- 只允许 `nat-exchange/#`；
- 限制消息大小；
- 限制连接/发布速率；
- 通过 firewall 限制来源；
- 明确文档中标注“匿名公网 broker 可被滥用”。

如果第一版只做 `AllowHook`，必须将其视为已知风险，而不是安全默认值。

---

### 3.4 需求四：文件接收目录

#### 目标语义

```text
ReceiveDir == ""
  → 保持当前行为，保存到 CWD

ReceiveDir != ""
  → 保存到指定目录
```

不修改文件协议头，不增加 checksum，不改变 `FileMagic`、TLS、KCP、yamux 或 relay 数据流。

#### desktop 行为

Files tab 增加接收目录设置：

- 使用 Wails `OpenDirectoryDialog` 选择目录；
- 可以恢复到 CWD；
- 当前选择立即对后续接收生效；
- 使用过的目录写入 browser `localStorage`；
- 历史目录去重并按最近使用排序。

#### CLI 行为

Files tab 使用字符串输入：

- 用户输入 daemon 所在机器上的路径；
- 后端校验路径存在且为目录；
- 空字符串恢复 CWD；
- 不是目录、路径不存在时返回 `400`；
- 远程访问 CLI Web UI 时，路径解释为 CLI daemon 主机路径，而不是浏览器主机路径。

#### 推荐 session 设计

不建议只在 `NewSession()` 时传一个固定目录，因为用户在连接建立后修改目录时必须重连。

推荐增加动态 getter：

```text
FilesTab 修改路径
  → App/Daemon 更新 receiveDir
  → 当前 session 不需要重建
  → 下一次 HandleFileRX 动态读取最新路径
```

公共核心保持统一：

```text
session.WithFileReceiveDir(getter)
  → secureSession 接收文件流
  → HandleFileRX 读取当前目录
  → filepath.Join(receiveDir, sanitizedFileName)
```

空目录必须特殊处理，确保仍然使用 CWD。

#### 必须保留的现有安全行为

路径功能不能破坏当前接收安全措施：

- `filepath.Base()`；
- 拒绝 `/` 和 `\\`；
- 拒绝 Windows 保留设备名；
- `O_EXCL` 防止并发覆盖；
- 传输失败删除残缺文件；
- `MaxFileSize` 1 GiB 限制。

#### 已确认技术方案（2026-07-24 复核）

**关键发现（降低风险）**：全仓库 `HandleFileRX` 唯一调用点是 `session_secure.go:337`；`internal/session/` 下**无独立 TCP 文件接收路径**（`filetransfer.go:28` 注释里的 `tcpFileRX` 是早期双后端历史残留）。所有传输（UDP-DTLS+KCP / TCP-TLS / LAN / relay）经 secureUpgrade + yamux 后统一走 `secureSession`，文件接收只有一条路径。改动收敛在 session 包内 3 个文件 + 应用层配置链。

**空值即 CWD 的零风险实现点**：`uniqueCreate` 接收的 name 当前是相对路径（落 CWD）。改为传 `filepath.Join(dir, fileName)`：

```go
filepath.Join("",      "foo.txt") == "foo.txt"        // 空 → 相对 → CWD，行为完全不变
filepath.Join("/data", "foo.txt") == "/data/foo.txt"  // 非空 → 绝对 → 指定目录
```

`uniqueCreate` 内部 `filepath.Ext` / 序号 `" (N)"` 对绝对路径同样正确，无需改动；所有安全校验（`filepath.Base`、拒绝分隔符、Windows 保留名、`O_EXCL`、删残文件、`MaxFileSize`）原样保留。

**动态 getter（连接后改目录不重连）**：

| # | 文件 / 位置 | 改动 |
|---|---|---|
| 1 | `internal/session/session.go` | 新增 `WithFileReceiveDir(func() string)` option + `sessionOpts.fileDir` 字段 |
| 2 | `internal/session/session_secure.go` | `secureSession` 持有 getter；`:337` 调 `HandleFileRX` 前快照读 dir |
| 3 | `internal/session/filetransfer.go` | `HandleFileRX` 签名加 `dir string`；内部 `target := filepath.Join(dir, fileName)` 后交 `uniqueCreate` |
| 4 | desktop `config.go`/`app.go`/`connection.go` | `Config` 加 `ReceiveDir`；`SetReceiveDir` 校验+更新内存+持久化；`NewSession` 传 getter |
| 5 | CLI `config.go`/`daemon.go`/`api.go`/`connection.go` | `Config`/`ConnectOpts` 加 `ReceiveDir`；daemon 持内存字段；`handleConfig` 接受并校验；`NewSession` 传 getter |
| 6 | desktop `FilesTab.svelte` / CLI `FilesTab.svelte` | desktop 用 Wails `OpenDirectoryDialog` + localStorage 历史；CLI 字符串输入（解释为 daemon 主机路径） |

关键伪代码：

```go
// session.go —— option
func WithFileReceiveDir(getter func() string) Option {
    return func(o *sessionOpts) { o.fileDir = getter }
}

// session_secure.go —— 调用前快照读
dir := ""
if s.fileDir != nil { dir = s.fileDir() }
HandleFileRX(st, dir, func(name, savePath string, size int64, elapsed time.Duration) {
    s.cb.fireFile(FileTransferResult{FileName: name, Path: savePath, Size: size, Elapsed: elapsed})
})

// filetransfer.go —— 签名加 dir，join 后交 uniqueCreate
func HandleFileRX(st net.Conn, dir string, onComplete func(fileName, savePath string, size int64, elapsed time.Duration)) {
    // ... 读 header / sanitize fileName 不变 ...
    target := filepath.Join(dir, fileName)
    out, saveName, err := uniqueCreate(target)
    // ... io.Copy / 失败删残 / onComplete 不变 ...
}
```

**路径校验层级（重要决策）**：目录存在性 / 权限校验放在**应用层**（desktop `SetReceiveDir` / CLI `handleConfig`），校验不过返回 400，不让无效 dir 进入 session。session 核心只负责 join，不每次接收重复 `stat`——保持核心简单，校验单一来源。

**并发安全**：getter 只做快照读（持 `d.mu`），复用现有 mutex；新增 race test 覆盖"接收中改目录"（R11）。

---

## 4. 文件影响范围

### 4.1 CLI room

生产后端：

```text
cmd/cli/daemon.go
cmd/cli/api.go
```

前端：

```text
cmd/cli/frontend/src/components/tabs/ConnectTab.svelte
```

测试建议：

```text
cmd/cli/daemon_test.go
cmd/cli/api_test.go
```

预计代码量：

| 类别 | 估计 |
|---|---:|
| 后端生产代码 | 30～60 行 |
| 前端代码 | 20～40 行 |
| 测试代码 | 60～120 行 |

`cmd/cli/main.go`、`cmd/cli/config.go`、`cmd/cli/roomid.go` 理论上可以不改，因为 flag、默认 room 和校验函数已经存在。

### 4.2 desktop room history

后端：

```text
无后端修改
```

前端：

```text
cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte
cmd/desktop/frontend/src/lib/roomHistory.js
```

预计代码量：

| 类别 | 估计 |
|---|---:|
| Go 后端 | 0 行 |
| 前端生产代码 | 80～150 行 |
| Go 测试 | 0 行 |

### 4.3 Mochi broker

生产后端：

```text
cmd/relaysrv/main.go
cmd/relaysrv/broker.go
```

依赖：

```text
go.mod
go.sum
```

测试：

```text
cmd/relaysrv/broker_test.go
```

可选调整：

```text
cmd/relaysrv/e2e_test.go
```

预计代码量：

| 类别 | 估计 |
|---|---:|
| broker/relay 生产代码 | 90～160 行 |
| topic 限制和限流 | 额外 80～200 行 |
| 测试代码 | 80～160 行 |
| `go.mod/go.sum` | 依赖变更，不计入业务代码 |

### 4.4 文件接收目录

公共 session：

```text
internal/session/filetransfer.go
internal/session/session.go
internal/session/session_secure.go
```

desktop 后端：

```text
cmd/desktop/config.go
cmd/desktop/app.go
cmd/desktop/connection.go
```

CLI 后端：

```text
cmd/cli/config.go
cmd/cli/daemon.go
cmd/cli/api.go
cmd/cli/connection.go
```

测试：

```text
internal/session/filetransfer_test.go
cmd/desktop/app_test.go
cmd/cli/api_test.go
```

预计代码量：

| 类别 | 估计 |
|---|---:|
| session 核心生产代码 | 40～80 行 |
| desktop 后端 | 40～90 行 |
| CLI 后端 | 50～100 行 |
| session 测试 | 120～220 行 |
| CLI/desktop 测试 | 50～100 行 |

### 4.5 全部合并估算

推荐方案全部实施后：

```text
后端生产代码：约 250～490 行
测试代码：约 300～550 行
新增后端文件：约 2 个
修改已有后端文件：约 10～12 个
```

以上估算不包含：

- 前端生产代码；
- `frontend/dist` 构建产物；
- `wailsjs` 自动生成文件；
- `go.sum` 依赖文本；
- 文档和部署配置。

前端构建可能导致 minified `dist/assets/*.js` 出现较大的文本 diff，但不代表逻辑代码同等规模增加。

---

## 5. 风险评估

风险等级定义：

- 低：局部故障，容易回滚，不影响连接核心；
- 中：可能影响一个功能或一类部署，需要专项测试；
- 高：可能影响已有用户行为、网络可用性或公网安全。

| 编号 | 风险 | 可能性 | 影响 | 等级 | 缓解措施 |
|---|---|---:|---:|---:|---|
| R1 | CLI 旧配置中的自定义 room 被忽略，已有用户无法自动进入旧 room | 高 | 高 | 高 | 发布说明；提供 `-room` 迁移方式；单独测试并单独 commit |
| R2 | 只隐藏 CLI room UI，REST API 仍可绕过限制 | 中 | 高 | 高 | 在 `handleConnect` 和 `handleConfig` 后端强制 effective room |
| R3 | room history 的明文 localStorage 暴露 room/PSK 相关数据 | 低 | 中 | 中 | 明确数据边界；不保存额外敏感备注；storage 损坏安全回退 |
| R4 | room history 误以为连接成功，实际只记录了连接请求 | 中 | 低 | 低 | 明确记录语义；第一版定义为“最近使用” |
| R5 | `-broker` 端口被占用 | 中 | 中 | 中 | broker 启动失败时明确报错；提供地址参数 |
| R6 | Mochi broker graceful shutdown 不完整，残留 listener/goroutine | 中 | 中高 | 中高 | 封装 broker lifecycle；增加启动/关闭测试；单独 E2E |
| R7 | 匿名公网 MQTT 被第三方滥用或 flooding | 高 | 高 | 高 | topic 限制、消息/连接限流或 firewall；文档明确风险 |
| R8 | 新 Mochi 依赖或错误 `replace` 导致 CI/跨平台无法构建 | 中 | 高 | 中高 | 使用固定 module version，不使用绝对路径；执行全量短测试和交叉构建 |
| R9 | 修改 `HandleFileRX` 影响所有 LAN/IPv4/IPv6/relay 文件接收 | 中 | 高 | 中高 | 空目录保持 CWD；补充 `internal/session` 文件接收测试 |
| R10 | 指定目录不存在、无权限或在接收期间失效 | 中 | 中 | 中 | 前端选择时校验；CLI API 后端校验；保留创建失败日志和事件 |
| R11 | 动态 receive dir getter 引入并发读写或死锁 | 中 | 中高 | 中高 | 使用现有 App/Daemon mutex；getter 只做快照读取；增加 race test |
| R12 | 接收目录修改后覆盖/破坏已有隧道配置 | 低 | 高 | 中高 | 延续 `SaveConnectConfig` 的读-改-写模式；配置 round-trip 测试 |
| R13 | 生成的 frontend/dist 或 Wails bindings 未同步 | 中 | 中 | 中 | 明确前端构建步骤；检查 generated artifacts 和 embed build |
| R14 | 一次性合并四项改动后难以定位回归 | 高 | 中高 | 中高 | 按阶段拆分 commit；每阶段独立测试和可回滚 |

---

## 6. 分阶段实施方案

### 阶段 0：基线确认

目标：在修改前记录当前稳定状态。

验证建议：

```bash
git status --short --branch
go test ./... -short
cd cmd/desktop/frontend && npm run build
cd ../../cli/frontend && npm run build
```

如果基线测试存在环境相关失败，必须在实施前记录，避免后续将既有问题误判为新回归。

### 阶段 1：desktop room history

改动：

```text
cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte
cmd/desktop/frontend/src/lib/roomHistory.js
```

验证：

- 新 room 可连接并出现在历史列表；
- 备注可保存和回填；
- 同 room 去重；
- 重启 desktop 后历史仍存在；
- storage JSON 损坏时页面仍可使用；
- Go 配置和 tunnel 配置没有变化。

这是最适合首先实现和发布的改动。

### 阶段 2：文件接收目录

改动公共 session 和 desktop/CLI 配置链路。

验证：

```bash
go test ./internal/session/... -short
go test -race ./internal/session/... ./cmd/cli/... ./cmd/desktop/...
```

功能验证：

- 空目录仍保存到 CWD；
- 指定目录保存成功；
- 指定路径为文件时拒绝；
- 指定不存在路径时拒绝；
- 同名文件仍然安全生成序号文件；
- 传输中断不会留下残缺文件；
- desktop 选择目录后不需要重连；
- CLI 目录修改对 daemon 主机生效。

### 阶段 3：CLI room 严格限制

改动：

```text
cmd/cli/daemon.go
cmd/cli/api.go
cmd/cli/frontend/src/components/tabs/ConnectTab.svelte
```

验证：

- 旧配置自定义 room 被忽略；
- 不传 `-room` 时使用本机 `defaultRoom()`；
- 传 `-room` 时使用 flag room；
- `-room` 不被前端覆盖；
- `/api/config` 不改变 room；
- `/api/connect` 不能使用不同 room；
- modes/STUN/MQTT/relay/tunnel 配置仍正常保存。

由于这是行为变更，建议单独写 release note。

### 阶段 4：Mochi MQTT broker

改动：

```text
cmd/relaysrv/main.go
cmd/relaysrv/broker.go
go.mod
go.sum
```

验证：

- 不带 `-broker` 时现有 relaysrv 行为不变；
- `-broker 127.0.0.1:0` 可启动；
- 匿名 MQTT client 可以连接；
- p2punch 两端可以通过本地 broker 完成信令；
- relay TCP 仍能按 token 配对；
- broker 端口冲突时明确失败；
- SIGTERM 后 broker、relay、admin 都能退出；
- `go test -race` 不出现 lifecycle 数据竞争。

建议不要在该阶段顺便改变公共 broker fallback 语义。

---

## 7. 回滚策略

每个阶段使用独立 commit，建议不要合并成一个大 commit。

推荐 commit 边界：

```text
feat(frontend): add desktop room history
feat(session): configurable file receive directory
fix(cli): enforce machine-derived room unless -room is provided
feat(relaysrv): optionally embed anonymous Mochi MQTT broker
```

回滚方式：

- room history：删除前端 helper 或回退单个 frontend commit；
- 文件接收目录：删除配置字段和 session option，空目录逻辑可以恢复原实现；
- CLI room：回退 API/daemon/frontend 三个文件；
- broker：移除 `-broker` 相关代码和 module dependency，现有 relay TCP 不应依赖它。

特别是 broker 集成必须保证：

```text
broker 未启用时，relaysrv 不依赖 broker 才能启动 relay。
```

---

## 8. 明确不在本次范围内的内容

以下事项不纳入本次改进：

1. 文件传输 checksum 或协议头升级；
2. 文件传输应用层签名；
3. MQTT 用户认证系统；
4. 公共 broker fallback 完全替换；
5. broker 自动发现；
6. CLI room history；
7. desktop 与 CLI 共用 room history；
8. relay 管理后台增加 broker 管理 API；
9. 接收文件列表、打开文件、迁移旧 CWD 文件；
10. 修改现有 LAN/IPv4/IPv6/relay 连接策略。

这些功能可以后续单独立项，避免扩大本次稳定性风险。

---

## 9. 验收标准

全部改动完成后，至少满足以下标准：

### 稳定性

- 默认不启用 broker 时，现有 relay 行为不变；
- `ReceiveDir == ""` 时，文件仍保存到 CWD；
- desktop room history 不影响连接和配置文件；
- CLI room 规则由后端强制执行；
- 不改变 P2P、secure、yamux、tunnel 协议。

### 构建

```bash
go build ./...
go test ./... -short
go test -race ./...
```

前端：

```bash
cd cmd/desktop/frontend && npm run build
cd ../../cli/frontend && npm run build
```

如果构建流程要求重新生成 Wails bindings，应同时检查：

```text
cmd/desktop/frontend/wailsjs/
cmd/desktop/frontend/dist/
cmd/cli/frontend/dist/
```

### 功能

- CLI room 行为符合本机 ID/`-room` 规则；
- desktop room history 可保存 room + 备注；
- relaysrv 可选启动 Mochi broker；
- p2punch 可以显式使用内嵌 broker；
- desktop 可以选择接收目录；
- CLI 可以输入并校验接收目录；
- 空目录仍使用 CWD；
- 文件接收安全校验全部保留。

---

## 10. 最终建议

如果稳定性优先，推荐实施顺序为：

```text
1. desktop room history
2. 文件接收目录
3. CLI room 严格限制
4. relaysrv Mochi MQTT
```

原因：

- room history 几乎是纯前端、风险最低；
- 文件接收目录需要动公共 session，应独立测试；
- CLI room 代码量小，但会改变已有用户行为；
- Mochi broker 涉及依赖、端口、生命周期和公网安全，应最后单独验证。

总体判断：

- 四项需求全部可实现；
- 逻辑代码量预计为几百行，不属于大规模重构；
- 但风险主要来自行为变化、公共 session 修改和匿名公网 broker，而不是代码行数本身；
- 在用户确认本文方案后，才应进一步编写实施计划并开始修改代码。
