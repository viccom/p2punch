# p2punch 自升级 + 版本注入设计 spec

> **日期**：2026-07-28
> **状态**：设计完成，待用户评审后进入实施计划
> **范围**：新建 `internal/version` + `internal/update`；改 `cmd/cli`（REST + 子命令）+ `cmd/desktop`（版本显示）；扩展 `docs/build-cli.sh` + 新建 `docs/build-desktop.sh`
> **不修改**：`internal/easyp2p`/`netx`/`secure`/`crypto`/`session`/`engine`/`tunnel`；MQTT/STUN/secure 核心逻辑；现有 REST 端点（`/api/connect` 等）

---

## 1. 背景

p2punch 当前构建（桌面 `wails build`、CLI `docs/build-cli.sh` 三架构）**无版本注入**（ldflags 仅 `-s -w`，无 `-X`）、**无自升级**、**无发布自动化**。运维升级 CLI 需手动 scp 替换二进制。

参考 `.reasearch/moleAgent_client`（viccom 自有项目，已用 `github.com/viccom/go-selfupdater` 实现自升级），**低代价复制其已验证模式**：版本注入（ldflags → `internal/version` 包）+ CLI 自升级（`internal/update` 包，REST + 子命令）+ 发布脚本（`latest.json` + scp）。

**go-selfupdater**（`github.com/viccom/go-selfupdater`，viccom 自研，零第三方依赖）：
- `HTTPSource` 拉 `latest.json`（SemVer 2.0 + sha256 + 原子替换 + `.old` 回滚）
- 重启：Linux `syscall.Exec`（PID 保持，systemd 友好）；Windows 新进程组 + 健康检查
- 不关心版本怎么注入，只接收 `currentVersion string`

**升级服务器**（viccom 已有基础设施）：
- `UPLOAD_DIR  = px:/lhcos-data/appupdater/p2punch`（ssh 上传目标）
- `UPDATE_BASE = https://fs.px.metme.top/app/p2punch`（程序默认升级源）

## 2. 目标 / 非目标

### 2.1 目标

1. **版本注入**：CLI + 桌面编译时注入 `Version`/`GitHash`/`BuildDate`（来源 `git describe --tags --always --dirty`）
2. **CLI 自升级**：REST 端点（远程触发，运维场景）+ 子命令（本地手动），`dev` build 禁用
3. **桌面版本显示**：UI 显示当前版本（**仅显示，不升级**）
4. **发布脚本**：`docs/build-cli.sh` 加 `publish`（生成 `latest.json` + scp 三架构）；`docs/build-desktop.sh` 桌面 wails build 加 ldflags

### 2.2 非目标

- **桌面自升级**（wails exe 替换复杂；本轮仅版本显示）
- **桌面发布自动化**（桌面不入 `latest.json`；仅 CLI 自升级）
- **签名校验**（go-selfupdater 仅 sha256；本轮不加额外签名）
- **启动时自动检查**（仅手动 REST/子命令触发，避免噪声）
- **GitHub Releases 渠道**（用现有自部署 VPS）

## 3. 设计

### 3.1 模块边界

| 文件 | 操作 | 职责 | 风险 |
|------|------|------|------|
| `internal/version/version.go` | 新建 | `Version`/`GitHash`/`BuildDate` 变量 + `VersionString()` + `GetSystemInfo()` | 低 |
| `internal/version/version_test.go` | 新建 | `VersionString` 格式 + `dev` 默认值测试 | 低 |
| `internal/update/update.go` | 新建 | updater singleton + URL 常量 + 3 HTTP handler | 中 |
| `internal/update/update_test.go` | 新建 | handler 单元测试（dev build 禁用、method 校验、Check 失败处理） | 低 |
| `cmd/cli/api.go` | 改 | 注册 3 路由：`/api/update/check`、`/api/update`、`/api/update/progress` | 低 |
| `cmd/cli/main.go`（或 `daemon.go`） | 改 | 加 `-check-update`、`-self-update` 子命令（同步） | 低 |
| `cmd/desktop/app.go` | 改 | 加 `Version()` wails 桌面方法 | 低 |
| `cmd/desktop/frontend/...ConnectTab.svelte` | 改 | 最小显示版本（标题区一行） | 低 |
| `docs/build-cli.sh` | 改 | 加 `LDFLAGS` + `publish` 命令（latest.json + scp） | 中 |
| `docs/build-desktop.sh` | 新建 | `wails build -ldflags`（桌面版本注入） | 低 |
| `go.mod` / `go.sum` | 改 | 加 `github.com/viccom/go-selfupdater` | 低 |

### 3.2 数据流（不变量）

```
编译时：git tag → ldflags -X → internal/version.{Version,GitHash,BuildDate}
发布：  docs/build-cli.sh publish
          → 三架构交叉编译（linux arm64/amd64/arm）
          → sha256sum + stat -c%s
          → 生成 latest.json（{version,date,assets{"linux/amd64":{url,sha256,size}}}）
          → scp 到 UPLOAD_DIR
CLI 升级（两种触发）：
  REST：  POST /api/update → getUpdater().Check + UpdateAndRestart（goroutine 异步）
          GET /api/update/progress 轮询 ProgressState
  子命令：p2punchd -self-update → 同步 Check + UpdateAndRestart + syscall.Exec 重启
桌面：    app.Version() → 前端 ConnectTab 显示（仅显示）
```

### 3.3 各组件详细

#### 3.3.1 `internal/version/version.go`（新建，复制 moleAgent 改 module path）

```go
package version

var (
    Version   = "dev"     // ldflags 注入：git describe --tags --always --dirty
    BuildDate = "unknown" // ldflags 注入：date -u
    GitHash   = "unknown" // ldflags 注入：git rev-parse --short HEAD
)

// VersionString 返回 "版本 (githash, builddate)" 形式
func VersionString() string { ... }

// GetSystemInfo 返回版本 + runtime 信息（CLI /api/version 用）
type SystemInfo struct { ... }
func GetSystemInfo() SystemInfo { ... }
```

#### 3.3.2 `internal/update/update.go`（新建，复制 moleAgent `builtin/update.go` 模式）

```go
package update

import selfupdate "github.com/viccom/go-selfupdater"
import "p2punch/internal/version"

const updateURL = "https://fs.px.metme.top/app/p2punch/latest.json"

type updateManager struct {
    mu      sync.Mutex
    updater *selfupdate.Updater
}
var updateMgr = &updateManager{}

// getUpdater 返回单例；dev build（version=dev 或空）返回 nil，禁用升级
func getUpdater() *selfupdate.Updater { ... }

// 3 个导出 HTTP handler（cmd/cli/api.go 注册）：
// HandleCheckUpdate  GET  /api/update/check    → {current, has_update, latest, download_url, download_size}
// HandleSelfUpdate   POST /api/update          → 异步 UpdateAndRestart，立即返 {accepted, new_version}
// HandleUpdateProgress GET /api/update/progress → ProgressState Snapshot
```

关键行为：
- `HandleSelfUpdate`：先 `Progress().Snapshot().Active` 检查（已在升级中则拒绝），再 `Check`，再 goroutine 跑 `UpdateAndRestart`，立即返回 `{accepted:true}`（不阻塞 HTTP）
- `dev` build：`getUpdater()` 返 nil，3 个 handler 返 `"dev build"` 错误
- 不用 go-selfupdater 的 `server.go`，自定义 handler 贴合 p2punch 现有 REST 框架

#### 3.3.3 `cmd/cli` 改造

**`api.go`**：在现有 router 注册 3 路由（复用现有中间件/响应风格）：
```go
mux.HandleFunc("/api/update/check", update.HandleCheckUpdate)
mux.HandleFunc("/api/update", update.HandleSelfUpdate)
mux.HandleFunc("/api/update/progress", update.HandleUpdateProgress)
```

**`main.go`/`daemon.go`**：加 2 子命令（与现有 `-room` 等 flag 并列）：
```go
// -check-update：检查并打印（不升级）
// -self-update：检查 + 升级 + 重启（同步，前台）
```
dev build（`version.Version == "dev"`）子命令直接报错退出（不调 getUpdater）。

#### 3.3.4 `cmd/desktop` 版本显示

- `app.go` 加方法：
```go
func (a *App) Version() string {
    return version.VersionString()
}
```
- `wails generate module` 重生成 `frontend/wailsjs/go/main/App`
- 前端 `ConnectTab.svelte` 在标题区/底部加一行版本显示（最小改动，调用 `App.Version()`）

#### 3.3.5 `docs/build-cli.sh` 扩展（bash 语法，非 Makefile）

现有脚本是 bash（`#!/usr/bin/env bash`），扩展沿用 bash 变量语法（`=`、`$()`），**不**引入 Makefile `:=`/`$(shell ...)`：

```bash
# 版本信息（bash）
VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')

GO_LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$BUILD -X p2punch/internal/version.BuildDate=$DATE"

# 现有三架构 build 循环里 GO_LDFLAGS="-s -w" 改为上面的 $GO_LDFLAGS

# 新增 publish 子命令（接受命令行第一个参数 dispatch，如 bash docs/build-cli.sh publish）：
#   - 三架构交叉编译到 build/p2punchd_linux_{arm64,amd64,arm}
#     （实施时扩展为全平台，对标 moleAgent Makefile：linux/windows/darwin × amd64/arm64/armv7，
#      产物 build/p2punchd-{os}-{arch_tag}[.exe]，latest.json key 为 {os}/{arch_tag}）
#   - sha256sum + stat -c%s 每个
#   - 生成 build/latest.json（bash 拼接 JSON，或 python3 -m json.tool 校验）
#   - scp build/p2punchd_* build/latest.json 到 UPLOAD_DIR

UPLOAD_DIR="px:/lhcos-data/appupdater/p2punch"
UPDATE_BASE="https://fs.px.metme.top/app/p2punch"
```

`latest.json` 格式（go-selfupdater HTTPSource 要求）：
```json
{
  "version": "v1.2.3",
  "date": "2026-07-28T...",
  "assets": {
    "linux/amd64": {"url": "https://fs.px.metme.top/app/p2punch/p2punchd_linux_amd64", "sha256": "...", "size": 12345},
    "linux/arm64": {"url": "...", "sha256": "...", "size": 12345},
    "linux/arm":   {"url": "...", "sha256": "...", "size": 12345}
  }
}
```

#### 3.3.6 `docs/build-desktop.sh`（新建）

```bash
#!/usr/bin/env bash
# 桌面 wails build 加版本注入（不入 latest.json，桌面不自升级）
set -euo pipefail
cd "$(dirname "$0")/../cmd/desktop"

VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$BUILD -X p2punch/internal/version.BuildDate=$DATE"

wails build -ldflags "$LDFLAGS"
```

### 3.4 关键常量

```
UPLOAD_DIR  = px:/lhcos-data/appupdater/p2punch       # ssh 上传目标
UPDATE_BASE = https://fs.px.metme.top/app/p2punch     # 程序默认升级源
updateURL   = https://fs.px.metme.top/app/p2punch/latest.json  # internal/update 常量
```

### 3.5 不变量（硬约束，CLAUDE.md §3.2 + §6）

1. 不动 `internal/easyp2p`/`netx`/`secure`/`crypto`/`session`/`engine`/`tunnel`（backport 后的核心）
2. 不改现有 REST 端点（`/api/connect` 等）；只**新增** 3 个 `/api/update*` 路由
3. 不改 MQTT/STUN/secure 核心逻辑
4. `dev` build 禁用升级（`getUpdater()` 返 nil）
5. 桌面仅显示版本，不升级
6. 不新增除 `go-selfupdater` 外的依赖

## 4. 风险与回退

| 风险 | 缓解 |
|------|------|
| go-selfupdater 无 LICENSE（viccom 自研） | viccom 自有库，使用前确认（用户自己的库，通常 OK） |
| daemon 升级重启断现有 P2P 连接 | Linux `syscall.Exec` PID 保持（systemd 友好）；活跃 P2P 连接走既有重连退避（硬约束 7：5/10/20/40/60s）。运维场景可接受，文档明示 |
| 二进制命名与 `latest.json` asset key 不一致 | 脚本统一 `p2punchd_linux_<arch>`；库按 `runtime.GOOS/runtime.GOARCH` 匹配（`linux/amd64` 等） |
| 升级中途失败 | go-selfupdater 原子替换 + `.old` 回滚（库内置） |
| sha256 不匹配 | 库内置校验，失败拒绝替换 |
| `dev` build 误升级 | `getUpdater()` 返 nil，3 handler + 2 子命令均拒绝 |

**回退**：每个组件独立可回退——`update` 包可删（移除路由 + 子命令）；版本注入可回退（ldflags 删 `-X`）；构建脚本改动可 revert。

## 5. 验收标准

1. `go build ./...` + `go test ./...` 全 ok（`internal/version` + `internal/update` 测试通过）
2. CLI `p2punchd -check-update` / `p2punchd -self-update` 子命令工作（dev build 报错退出）
3. REST `/api/update/check` / `/api/update` / `/api/update/progress` 返回正确 JSON
4. 桌面 `App.Version()` 返回版本字符串，前端 ConnectTab 显示
5. `docs/build-cli.sh publish` 生成 `latest.json` + scp 成功；`latest.json` 通过 `python3 -m json.tool` 校验
6. `docs/build-desktop.sh` 产出含版本的 desktop.exe
7. 既有 `internal/easyp2p`/`cmd/cli` 现有端点测试不回归
8. 硬约束不破

## 6. 后续可能（不在本次范围）

- 桌面自升级（wails exe 替换 + UI 升级体验）
- 启动时自动检查（带退避，避免噪声）
- 额外签名校验（GPG / minisign）
- `internal/netx`/`secure` 与上游进一步合并（独立议题）

## 附：参考实现

- `.reasearch/moleAgent_client/Makefile`（版本注入 + 交叉编译 + latest.json + scp 完整模式）
- `.reasearch/moleAgent_client/internal/version/version.go`（version 包）
- `.reasearch/moleAgent_client/internal/builtin/update.go`（update handler 模式）
- `.reasearch/moleAgent_client/cmd/moleagent-client/main.go` 的 `handleCheckUpdate`/`handleSelfUpdate`（CLI 子命令模式）
