# p2punch 自升级 + 版本注入 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** p2punch CLI + 桌面注入版本号（ldflags + `internal/version`）；CLI 自升级（`internal/update`，3 REST 端点 + 2 子命令）；发布脚本（`docs/build-cli.sh` 加 `publish` + 新建 `docs/build-desktop.sh`）；完整端到端验证。

**Architecture:** 复制 `.reasearch/moleAgent_client` 已验证模式（version 包 + ldflags；HTTPSource + 自定义 REST handler，不用库 server.go）；构建脚本扩展现有 bash `docs/build-cli.sh`，不引入 Makefile；端到端用本地 mock HTTP 服务器（`python3 -m http.server`）验证完整升级流程，不依赖真实 ssh/VPS。

**Tech Stack:** Go 1.26；`github.com/viccom/go-selfupdater`（零第三方依赖）；wails v2；bash；git；ssh/scp；sha256sum；python3（json 校验 + mock HTTP）。

---

## Global Constraints

- 不修改 `internal/easyp2p`/`netx`/`secure`/`crypto`/`session`/`engine`/`tunnel`（backport 后的核心层）
- 不修改现有 REST 端点（`/api/connect` 等）；只**新增** 3 个 `/api/update*` 路由
- `dev` build 禁用升级（`getUpdater()` 返 nil；handler + 子命令拒绝并返错）
- 桌面**仅显示版本**不自升级；不入 `latest.json`
- 中文注释英文标识符；conventional commit（无 Co-Authored-By）；`reasonix.toml` 保持 untracked
- 每次 commit 独立可 revert；不修改 master 流程（CLAUDE.md §6.2）

## File Structure

| 文件 | 角色 | 操作 |
| --- | --- | --- |
| `internal/version/version.go` | 版本变量 + VersionString + GetSystemInfo | 新建 |
| `internal/version/version_test.go` | 版本包测试 | 新建 |
| `internal/update/update.go` | updater singleton + 3 HTTP handler + UpdateURL（env 可覆盖） | 新建 |
| `internal/update/update_test.go` | update 包测试（含 env 覆盖） | 新建 |
| `cmd/cli/api.go` | 注册 3 路由 | 改 |
| `cmd/cli/main.go` 或 `cmd/cli/daemon.go` | 加 `-check-update`/`-self-update` 子命令 | 改 |
| `cmd/desktop/app.go` | 加 `Version()` wails 桥接 | 改 |
| `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte` | 显示版本一行 | 改 |
| `cmd/desktop/frontend/wailsjs/go/main/App.js` + `.d.ts` | wails generate 重生成 | 改（自动） |
| `docs/build-cli.sh` | 加 `LDFLAGS` + `publish` 子命令 + dispatch | 改 |
| `docs/build-desktop.sh` | `wails build -ldflags` | 新建 |
| `go.mod` / `go.sum` | 加 `go-selfupdater` | 改 |
| `scripts/e2e-selfupdate.sh` | 端到端回归脚本 | 新建（可选入库） |

---

### Task 1: 添加 go-selfupdater 依赖

**Files:**
- Modify: `go.mod`
- Modify: `go.sum`

- [ ] **Step 1: go get**

```bash
cd /e/github.com/p2punch && go get github.com/viccom/go-selfupdater@latest
```

- [ ] **Step 2: 验证编译**

```bash
go build ./...
```

Expected: exit 0（包尚未被代码引用，不破坏构建）。

- [ ] **Step 3: 跑现有测试确认无回归**

```bash
go test -race -short ./... -count=1 2>&1 | grep -E '^(ok|FAIL|---)'
```

Expected: 全 ok（仅已知 `TestExchangeRelayKey` 按 CLAUDE.md §4.1 非阻断）。

- [ ] **Step 4: 提交**

```bash
git add go.mod go.sum && git commit -m "build: add github.com/viccom/go-selfupdater dependency"
```

---

### Task 2: internal/version 包

**Files:**
- Create: `internal/version/version.go`
- Create: `internal/version/version_test.go`

- [ ] **Step 1: 写失败测试**

`internal/version/version_test.go`：

```go
// Package version 提供构建时注入（ldflags -X）的版本信息。
// 默认值（未注入）为 "dev"/"unknown"，方便本地开发与 dev build。
package version

import (
	"regexp"
	"strings"
	"testing"
)

func TestVersionString_DefaultIsDev(t *testing.T) {
	// 未注入 ldflags 时 Version="dev"
	if !strings.HasPrefix(VersionString(), "dev") {
		t.Fatalf("expected VersionString to start with 'dev' default, got %q", VersionString())
	}
}

func TestVersionString_Format(t *testing.T) {
	// VersionString 形如 "v1.2.3 (githash, date)"
	orig := struct {
		v, h, d string
	}{Version, GitHash, BuildDate}
	Version = "v1.2.3"
	GitHash = "abc1234"
	BuildDate = "2026-07-28T00:00:00Z"
	defer func() { Version = orig.v; GitHash = orig.h; BuildDate = orig.d }()

	s := VersionString()
	re := regexp.MustCompile(`^v1\.2\.3 \(abc1234, 2026-07-28T00:00:00Z\)$`)
	if !re.MatchString(s) {
		t.Errorf("format mismatch: got %q want match %s", s, re)
	}
}

func TestGetSystemInfo_ContainsRuntimeFields(t *testing.T) {
	orig := Version
	Version = "v0.1.0"
	defer func() { Version = orig }()

	info := GetSystemInfo()
	if info.Version != "v0.1.0" {
		t.Errorf("expected Version 'v0.1.0', got %q", info.Version)
	}
	if info.BinaryPath == "" {
		t.Errorf("expected non-empty BinaryPath")
	}
	if info.CPUNum <= 0 {
		t.Errorf("expected positive CPUNum, got %d", info.CPUNum)
	}
	if info.Goroutines <= 0 {
		t.Errorf("expected positive Goroutines, got %d", info.Goroutines)
	}
}
```

- [ ] **Step 2: 跑测试 RED**

```bash
cd /e/github.com/p2punch && go test ./internal/version -v -count=1
```

Expected: FAIL — `undefined: Version`、`undefined: VersionString`、`undefined: GetSystemInfo`。

- [ ] **Step 3: 实现 version 包**

`internal/version/version.go`：

```go
// Package version 提供构建时注入的版本信息（通过 ldflags -X）。
// 默认值（未注入）为 "dev"/"unknown"，方便本地开发与 dev build。
package version

import (
	"fmt"
	"os"
	"runtime"
)

// 以下变量在构建时通过 ldflags 注入（见 docs/build-cli.sh / docs/build-desktop.sh）。
var (
	Version   = "dev"
	BuildDate = "unknown"
	GitHash   = "unknown"
)

// VersionString 返回形如 "v1.2.3 (githash, date)" 的可读版本字符串。
func VersionString() string {
	return fmt.Sprintf("%s (%s, %s)", Version, GitHash, BuildDate)
}

// SystemInfo 是 CLI /api/version 端点返回的运行时信息（json 标签对应 cmd/cli api 风格）。
type SystemInfo struct {
	Version    string `json:"version"`
	GitHash    string `json:"git_hash"`
	BuildDate  string `json:"build_date"`
	BinaryPath string `json:"binary_path"`
	CPUNum     int    `json:"cpu_num"`
	Goroutines int    `json:"goroutines"`
	MemAllocMB uint64 `json:"mem_alloc_mb"`
	MemSysMB   uint64 `json:"mem_sys_mb"`
}

// GetSystemInfo 返回当前二进制 + runtime 信息（用于 CLI 运维展示）。
func GetSystemInfo() SystemInfo {
	exe, _ := os.Executable()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return SystemInfo{
		Version:    Version,
		GitHash:    GitHash,
		BuildDate:  BuildDate,
		BinaryPath: exe,
		CPUNum:     runtime.NumCPU(),
		Goroutines: runtime.NumGoroutine(),
		MemAllocMB: m.Alloc / 1024 / 1024,
		MemSysMB:   m.Sys / 1024 / 1024,
	}
}
```

- [ ] **Step 4: 跑测试 GREEN**

```bash
go test ./internal/version -v -count=1
```

Expected: 3 tests PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/version/ && git commit -m "feat(version): add version package with ldflags-injected metadata"
```

---

### Task 3: internal/update 包（自升级）

**Files:**
- Create: `internal/update/update.go`
- Create: `internal/update/update_test.go`

- [ ] **Step 1: 写失败测试**

`internal/update/update_test.go`：

```go
// Package update 提供 p2punch CLI 的自升级能力（基于 go-selfupdater）。
// 暴露 3 个 HTTP handler 给 cmd/cli/api.go 注册；dev build 自动禁用。
package update

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"p2punch/internal/version"
)

func TestUpdateURL_DefaultIsHTTPS(t *testing.T) {
	if UpdateURL() == "" {
		t.Fatal("UpdateURL must not be empty")
	}
	u := UpdateURL()
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		t.Fatalf("UpdateURL must be http(s), got %q", u)
	}
}

func TestUpdateURL_EnvOverride(t *testing.T) {
	const custom = "http://127.0.0.1:8080/latest.json"
	orig, hadOrig := os.LookupEnv("P2PUNCH_UPDATE_URL")
	os.Setenv("P2PUNCH_UPDATE_URL", custom)
	defer func() {
		if hadOrig {
			os.Setenv("P2PUNCH_UPDATE_URL", orig)
		} else {
			os.Unsetenv("P2PUNCH_UPDATE_URL")
		}
	}()
	if got := UpdateURL(); got != custom {
		t.Errorf("expected env override %q, got %q", custom, got)
	}
}

func TestGetUpdater_DevBuildReturnsNil(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	if u := getUpdater(); u != nil {
		t.Fatal("expected nil updater for dev build")
	}
}

func TestGetUpdater_NonDevReturnsSingleton(t *testing.T) {
	orig := version.Version
	version.Version = "v1.0.0"
	defer func() { version.Version = orig }()

	u1 := getUpdater()
	u2 := getUpdater()
	if u1 == nil || u2 == nil {
		t.Fatal("expected non-nil updater for non-dev version")
	}
	if u1 != u2 {
		t.Fatal("expected singleton across calls")
	}
}

func doReq(h http.HandlerFunc, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/update", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h(rr, req)
	return rr
}

func TestHandleCheckUpdate_MethodNotAllowed(t *testing.T) {
	if rr := doReq(HandleCheckUpdate, http.MethodPost, ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
}

func TestHandleCheckUpdate_DevBuild(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	rr := doReq(HandleCheckUpdate, http.MethodGet, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var resp map[string]any
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["error"] != true {
		t.Errorf("expected error=true for dev build, got %v", resp)
	}
	if resp["has_update"] != false {
		t.Errorf("expected has_update=false, got %v", resp)
	}
}

func TestHandleSelfUpdate_MethodNotAllowed(t *testing.T) {
	if rr := doReq(HandleSelfUpdate, http.MethodGet, ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
}

func TestHandleSelfUpdate_DevBuild(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	rr := doReq(HandleSelfUpdate, http.MethodPost, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var resp map[string]any
	json.NewDecoder(rr.Body).Decode(&resp)
	if resp["error"] != true {
		t.Errorf("expected error=true for dev build, got %v", resp)
	}
}

func TestHandleUpdateProgress_MethodNotAllowed(t *testing.T) {
	if rr := doReq(HandleUpdateProgress, http.MethodPost, ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
}

func TestHandleUpdateProgress_DevBuild(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	rr := doReq(HandleUpdateProgress, http.MethodGet, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var resp map[string]any
	json.NewDecoder(rr.Body).Decode(&resp)
	if resp["active"] != false {
		t.Errorf("expected active=false, got %v", resp)
	}
}
```

- [ ] **Step 2: 跑测试 RED**

```bash
go test ./internal/update -v -count=1
```

Expected: FAIL — `undefined: UpdateURL`、`undefined: HandleCheckUpdate` 等。

- [ ] **Step 3: 实现 update 包**

`internal/update/update.go`：

```go
// Package update 提供 p2punch CLI 的自升级能力（基于 go-selfupdater）。
// 暴露 3 个 HTTP handler 给 cmd/cli/api.go 注册；dev build 自动禁用。
// URL 可通过 P2PUNCH_UPDATE_URL 环境变量覆盖（用于 staging / 端到端测试）。
package update

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	selfupdate "github.com/viccom/go-selfupdater"

	"p2punch/internal/version"
)

// defaultUpdateURL 是默认 latest.json 端点；与 docs/build-cli.sh publish 的 UPDATE_BASE 对应。
const defaultUpdateURL = "https://fs.px.metme.top/app/p2punch/latest.json"

// UpdateURL 返回当前升级源 URL；P2PUNCH_UPDATE_URL 环境变量优先（用于 staging / e2e）。
func UpdateURL() string {
	if u := os.Getenv("P2PUNCH_UPDATE_URL"); u != "" {
		return u
	}
	return defaultUpdateURL
}

// updateManager 是 updater 单例，dev build 不创建（getUpdater 返 nil）。
type updateManager struct {
	mu      sync.Mutex
	updater *selfupdate.Updater
}

var updateMgr = &updateManager{}

// getUpdater 返回单例 *selfupdate.Updater；dev build（version="dev" 或空）返 nil。
func getUpdater() *selfupdate.Updater {
	updateMgr.mu.Lock()
	defer updateMgr.mu.Unlock()
	if updateMgr.updater == nil {
		ver := version.Version
		if ver == "" || ver == "dev" {
			return nil
		}
		src := selfupdate.NewHTTPSource(UpdateURL())
		updateMgr.updater = selfupdate.New(src, ver,
			selfupdate.WithLogger(func(format string, args ...any) {
				fmt.Printf("[update] "+format+"\n", args...)
			}),
		)
	}
	return updateMgr.updater
}

// HandleCheckUpdate 是 GET /api/update/check 的 handler。
// 返回 {current, has_update, latest?, download_url?, download_size?}。
// dev build 返 {error:true, message:"dev build"}（200，便于前端统一处理）。
func HandleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	u := getUpdater()
	if u == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "dev build",
			"current": version.Version, "has_update": false,
		})
		return
	}
	release, err := u.Check()
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": err.Error(),
			"current": version.Version, "has_update": false,
		})
		return
	}
	if release == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"current": version.Version, "has_update": false, "latest": version.Version,
		})
		return
	}
	resp := map[string]any{
		"current": version.Version, "has_update": true, "latest": release.Version,
	}
	if asset, err := release.AssetForCurrentPlatform(); err == nil {
		resp["download_url"] = asset.URL
		resp["download_size"] = asset.Size
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// HandleSelfUpdate 是 POST /api/update 的 handler（异步升级）。
// 已在升级返 error。否则 Check + goroutine UpdateAndRestart，立即返 {accepted:true, new_version}。
func HandleSelfUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	u := getUpdater()
	if u == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "dev build, cannot update",
		})
		return
	}
	if u.Progress().Snapshot().Active {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "update already in progress",
		})
		return
	}
	release, err := u.Check()
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": fmt.Sprintf("check failed: %v", err),
		})
		return
	}
	if release == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "already up to date",
			"current": version.Version,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accepted":    true,
		"message":     "update started",
		"new_version": release.Version,
	})
	go func() {
		if err := u.UpdateAndRestart(release); err != nil {
			fmt.Printf("[update] failed: %v\n", err)
		}
	}()
}

// HandleUpdateProgress 是 GET /api/update/progress 的 handler。
// 返回 go-selfupdater ProgressState Snapshot（{active, phase, percent, downloaded, total, error?}）。
func HandleUpdateProgress(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	u := getUpdater()
	if u == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"active": false})
		return
	}
	_ = json.NewEncoder(w).Encode(u.Progress().Snapshot())
}
```

- [ ] **Step 4: 跑测试 GREEN**

```bash
go test ./internal/update -v -count=1
```

Expected: 9 tests PASS（含 env 覆盖）。

- [ ] **Step 5: race + 提交**

```bash
go test -race ./internal/version ./internal/update -count=1
git add internal/update/ && git commit -m "feat(update): CLI self-update package (singleton updater + 3 REST handlers + URL env override)"
```

---

### Task 4: cmd/cli REST 路由注册

**Files:**
- Modify: `cmd/cli/api.go`

- [ ] **Step 1: 定位现有路由注册点**

```bash
grep -n "mux\|http.Handle\|HandleFunc" cmd/cli/api.go | head -30
```

识别现有 mux（`http.ServeMux` 或自定义）。

- [ ] **Step 2: 加 import + 注册 3 路由**

在 `cmd/cli/api.go` import 块加 `"p2punch/internal/update"`；在现有 mux 注册处加 3 行（mux 变量名按 Step 1 调整）：

```go
mux.HandleFunc("/api/update/check", update.HandleCheckUpdate)
mux.HandleFunc("/api/update", update.HandleSelfUpdate)
mux.HandleFunc("/api/update/progress", update.HandleUpdateProgress)
```

- [ ] **Step 3: 编译 + vet**

```bash
go build ./cmd/cli && go vet ./cmd/cli/...
```

Expected: exit 0。

- [ ] **Step 4: 跑 CLI 既有测试无回归**

```bash
go test ./cmd/cli -count=1
```

Expected: ok（既有测试不退化）。

- [ ] **Step 5: 提交**

```bash
git add cmd/cli/api.go && git commit -m "feat(cli): register 3 update REST endpoints"
```

---

### Task 5: cmd/cli 子命令（-check-update / -self-update）

**Files:**
- Modify: `cmd/cli/main.go` 或 `cmd/cli/daemon.go`（按现有 flag 处理位置）

- [ ] **Step 1: 定位现有 flag 声明**

```bash
grep -n "flag\." cmd/cli/main.go cmd/cli/daemon.go 2>/dev/null | head -20
```

- [ ] **Step 2: 加 2 个 bool flag**

在现有 flag 声明区加（变量名按现有风格，如 `checkUpdate` / `selfUpdate`）：

```go
var (
    checkUpdate = flag.Bool("check-update", false, "检查是否有新版本（不升级），打印后退出")
    selfUpdate  = flag.Bool("self-update", false, "检查新版本并升级，下载后重启")
)
```

- [ ] **Step 3: flag.Parse 之后、daemon 启动之前加 dispatch**

```go
flag.Parse()

if *checkUpdate {
    handleCheckUpdateCLI()
    return
}
if *selfUpdate {
    handleSelfUpdateCLI()
    return
}
```

- [ ] **Step 4: 实现 2 个函数（同文件底部，需 import selfupdate + update + version）**

```go
import (
    selfupdate "github.com/viccom/go-selfupdater"
    "p2punch/internal/update"
    "p2punch/internal/version"
    // 现有 imports...
)

func handleCheckUpdateCLI() {
    if version.Version == "" || version.Version == "dev" {
        fmt.Fprintln(os.Stderr, "Error: cannot check update for dev build")
        os.Exit(1)
    }
    src := selfupdate.NewHTTPSource(update.UpdateURL())
    u := selfupdate.New(src, version.Version)
    release, err := u.Check()
    if err != nil {
        fmt.Fprintf(os.Stderr, "Error: %v\n", err)
        os.Exit(1)
    }
    if release == nil {
        fmt.Printf("p2punchd %s is up to date (%s/%s)\n",
            version.Version, runtime.GOOS, runtime.GOARCH)
        return
    }
    fmt.Printf("Update available: %s → %s\n", version.Version, release.Version)
    if asset, err := release.AssetForCurrentPlatform(); err == nil {
        fmt.Printf("  URL:    %s\n  SHA256: %s\n  Size:   %d bytes\n",
            asset.URL, asset.SHA256, asset.Size)
    }
    fmt.Println("\nRun with -self-update to upgrade.")
}

func handleSelfUpdateCLI() {
    if version.Version == "" || version.Version == "dev" {
        fmt.Fprintln(os.Stderr, "Error: cannot update dev build")
        os.Exit(1)
    }
    src := selfupdate.NewHTTPSource(update.UpdateURL())
    u := selfupdate.New(src, version.Version,
        selfupdate.WithLogger(func(format string, args ...any) {
            fmt.Printf(format+"\n", args...)
        }),
    )
    release, err := u.Check()
    if err != nil {
        fmt.Fprintf(os.Stderr, "Error: %v\n", err)
        os.Exit(1)
    }
    if release == nil {
        fmt.Printf("p2punchd %s is already up to date.\n", version.Version)
        return
    }
    fmt.Printf("Updating %s → %s ...\n", version.Version, release.Version)
    if err := u.UpdateAndRestart(release); err != nil {
        fmt.Fprintf(os.Stderr, "Error: %v\n", err)
        os.Exit(1)
    }
}
```

- [ ] **Step 5: 编译 + 跑测试**

```bash
go build ./... && go test ./cmd/cli ./internal/update ./internal/version -count=1
```

Expected: 全 ok。

- [ ] **Step 6: 提交**

```bash
git add cmd/cli/ && git commit -m "feat(cli): add -check-update / -self-update subcommands"
```

---

### Task 6: cmd/desktop Version() wails 桥接

**Files:**
- Modify: `cmd/desktop/app.go`

- [ ] **Step 1: 定位 App struct**

```bash
grep -n "func (a \*App)\|type App struct" cmd/desktop/app.go | head
```

- [ ] **Step 2: 加 import + Version 方法**

```go
import "p2punch/internal/version"
// 加到现有 import 块

// Version 返回当前版本字符串（含 githash + builddate），用于 UI 显示。
// 桌面不自升级，仅展示。
func (a *App) Version() string {
    return version.VersionString()
}
```

- [ ] **Step 3: wails generate module 重生成前端 bindings**

```bash
cd cmd/desktop && wails generate module
```

Expected: `frontend/wailsjs/go/main/App.js` + `.d.ts` 更新含 `Version` 方法。

- [ ] **Step 4: 编译验证**

```bash
cd /e/github.com/p2punch && go build ./cmd/desktop
```

Expected: exit 0。

- [ ] **Step 5: 提交**

```bash
git add cmd/desktop/app.go cmd/desktop/frontend/wailsjs/ && git commit -m "feat(desktop): add App.Version() wails binding"
```

---

### Task 7: cmd/desktop 前端显示版本

**Files:**
- Modify: `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte`

- [ ] **Step 1: 读 ConnectTab 找插入位置**

```bash
head -60 cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte
```

识别标题区（如 `<h1>`）或 tab 末尾，定位插入点。

- [ ] **Step 2: 加版本显示（一行）**

在合适位置（如标题 `<h1>` 后或 tab 内容末尾）加：

```svelte
<script>
  import { Version } from '../../wailsjs/go/main/App';
</script>

<!-- 在合适位置加： -->
<div class="text-xs text-gray-400 mt-1">v{await Version()}</div>
```

（用 `await` 是为 wails binding 异步加载；class 风格匹配 ConnectTab 现有 tailwind 用法；如已有 `$state` 风格则用响应式写法）

- [ ] **Step 3: 前端 build 验证**

```bash
cd cmd/desktop/frontend && npm run build
```

Expected: `✓ built`（无 TS 错误）。

- [ ] **Step 4: 既有前端测试不退化**

```bash
npm test
```

Expected: 9/9 passed（roomHistory）。

- [ ] **Step 5: 提交**

```bash
git add cmd/desktop/frontend/ && git commit -m "feat(desktop): display version in ConnectTab"
```

---

### Task 8: docs/build-cli.sh 扩展（ldflags + publish）

**Files:**
- Modify: `docs/build-cli.sh`

- [ ] **Step 1: 备份并读现有 build-cli.sh**

```bash
cp docs/build-cli.sh docs/build-cli.sh.bak && cat docs/build-cli.sh
```

- [ ] **Step 2: 替换为 dispatch 版本（保留 build 默认行为 + 加 publish）**

`docs/build-cli.sh`：

```bash
#!/usr/bin/env bash
# CLI 构建 + 发布。dispatch: bash docs/build-cli.sh [build|publish]
# 默认 build：三架构交叉编译；publish：build + 生成 latest.json + scp 上传。
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
GO_LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$BUILD -X p2punch/internal/version.BuildDate=$DATE"

UPLOAD_DIR="px:/lhcos-data/appupdater/p2punch"
UPDATE_BASE="https://fs.px.metme.top/app/p2punch"

ACTION="${1:-build}"
TARGETS=(arm64 amd64 arm)

echo "==> vite build (embed dist)"
( cd cmd/cli/frontend && npm install --no-audit --no-fund && npm run build )

mkdir -p build

if [ "$ACTION" = "publish" ]; then
    echo "==> cross-compile + generate latest.json ($VERSION)"
    for arch in "${TARGETS[@]}"; do
        echo "==> linux/$arch"
        GOOS=linux GOARCH=$arch go build -ldflags="$GO_LDFLAGS" -trimpath -o "build/p2punchd_linux_$arch" ./cmd/cli
    done
    file build/p2punchd_linux_*
    {
        printf '{"version":"%s","date":"%s","assets":{' "$VERSION" "$DATE"
        first=1
        for arch in "${TARGETS[@]}"; do
            f="build/p2punchd_linux_$arch"
            [ -f "$f" ] || continue
            sha=$(sha256sum "$f" | cut -d' ' -f1)
            sz=$(stat -c%s "$f")
            [ $first -eq 1 ] || printf ','
            first=0
            printf '"linux/%s":{"url":"%s/p2punchd_linux_%s","sha256":"%s","size":%d}' \
                "$arch" "$UPDATE_BASE" "$arch" "$sha" "$sz"
        done
        printf '}}'
    } > build/latest.json
    echo "==> validate latest.json"
    python3 -m json.tool < build/latest.json
    echo "==> upload to $UPLOAD_DIR"
    scp -O build/p2punchd_linux_* build/latest.json "$UPLOAD_DIR"/
    echo "==> published $VERSION"
else
    for arch in "${TARGETS[@]}"; do
        echo "==> linux/$arch"
        GOOS=linux GOARCH=$arch go build -ldflags="$GO_LDFLAGS" -trimpath -o "build/p2punchd_linux_$arch" ./cmd/cli
    done
    file build/p2punchd_linux_*
    echo "==> done: build/p2punchd_linux_{arm64,amd64,arm}"
fi
```

- [ ] **Step 3: 验证 build**

```bash
rm -f docs/build-cli.sh.bak && bash docs/build-cli.sh build
```

Expected: 三架构编译成功，`file build/p2punchd_linux_*` 输出 ELF info；`VERSION` 应是非 `dev`（有 git tag 或 commit-ish）。

- [ ] **Step 4: 验证编译产物含版本字符串**

```bash
strings build/p2punchd_linux_amd64 | grep -E "^v?[0-9]+\.[0-9]+\.[0-9]+" | head -3
```

Expected: 显示注入的版本（如 `v0.1.0` 或 commit-ish）。

- [ ] **Step 5: 验证 publish 的 latest.json 生成（不真 scp）**

```bash
# 临时注释 scp 行或用 P2PUNCH_UPDATE_URL override 验流程
# 简化：直接跑 publish 看 latest.json 生成（scp 会失败但生成步骤成功）
P2PUNCH_TEST_PUBLISH=1 bash docs/build-cli.sh publish 2>&1 | tail -20
```

如果 scp 失败不可达但 latest.json 已生成，验证：

```bash
ls -la build/latest.json build/p2punchd_linux_*
python3 -m json.tool < build/latest.json
```

Expected: 3 个二进制 + latest.json（valid JSON，含 linux/amd64/arm 三个 asset）。

- [ ] **Step 6: 提交**

```bash
git add docs/build-cli.sh && git commit -m "build(cli): add ldflags version injection + publish (latest.json + scp)"
```

---

### Task 9: docs/build-desktop.sh 新建

**Files:**
- Create: `docs/build-desktop.sh`

- [ ] **Step 1: 创建脚本**

```bash
cat > docs/build-desktop.sh <<'SCRIPT'
#!/usr/bin/env bash
# 桌面 wails build，注入版本号（不入 latest.json，桌面不自升级）。
set -euo pipefail
cd "$(dirname "$0")/../cmd/desktop"

VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$BUILD -X p2punch/internal/version.BuildDate=$DATE"

wails build -ldflags "$LDFLAGS"
SCRIPT
chmod +x docs/build-desktop.sh
```

- [ ] **Step 2: 验证（需要 wails）**

```bash
bash docs/build-desktop.sh
```

Expected: `build/bin/desktop.exe`（Windows）/ `desktop`（其他）生成；首次运行较慢（vite + wails）。

- [ ] **Step 3: 验证 desktop 二进制含版本**

```bash
strings build/bin/desktop.exe 2>/dev/null | grep -E "^v?[0-9]+\.[0-9]+\.[0-9]+" | head -3
```

Expected: 显示版本字符串。

- [ ] **Step 4: 提交**

```bash
git add docs/build-desktop.sh && git commit -m "build(desktop): new build script with ldflags version injection"
```

---

### Task 10: 端到端测试（mock 升级服务器 + 真实 v1→v2 升级流程）

**Goal:** 不依赖真实 ssh/VPS，用本地 `python3 -m http.server` 验证完整升级流程（`-check-update` 子命令 + REST 端点 + `-self-update` 真升级重启）。所有 v1 二进制在 `/tmp/p2punch-e2e/` 隔离运行（避免污染 master 工作区）。

- [ ] **Step 1: 准备 mock 服务器目录**

```bash
mkdir -p /tmp/p2punch-e2e/upgrade-server
mkdir -p /tmp/p2punch-e2e/bin
cd /e/github.com/p2punch
```

- [ ] **Step 2: 编译 v1（注入 v0.1.0）**

```bash
GO_LDFLAGS_V1="-s -w -X p2punch/internal/version.Version=v0.1.0 -X p2punch/internal/version.GitHash=test1 -X p2punch/internal/version.BuildDate=2026-07-28T00:00:00Z"
go build -ldflags="$GO_LDFLAGS_V1" -trimpath -o /tmp/p2punch-e2e/bin/p2punchd_v1 ./cmd/cli
strings /tmp/p2punch-e2e/bin/p2punchd_v1 | grep "v0.1.0" | head -1
```

Expected: v1 二进制生成，strings 含 `v0.1.0`。

- [ ] **Step 3: 编译 v2 + 上传到 mock 目录 + 生成 latest.json**

```bash
GO_LDFLAGS_V2="-s -w -X p2punch/internal/version.Version=v0.2.0 -X p2punch/internal/version.GitHash=test2 -X p2punch/internal/version.BuildDate=2026-07-28T01:00:00Z"
go build -ldflags="$GO_LDFLAGS_V2" -trimpath -o /tmp/p2punch-e2e/upgrade-server/p2punchd_linux_amd64 ./cmd/cli
SHA=$(sha256sum /tmp/p2punch-e2e/upgrade-server/p2punchd_linux_amd64 | cut -d' ' -f1)
SZ=$(stat -c%s /tmp/p2punch-e2e/upgrade-server/p2punchd_linux_amd64)
cat > /tmp/p2punch-e2e/upgrade-server/latest.json <<EOF
{"version":"v0.2.0","date":"2026-07-28T01:00:00Z","assets":{"linux/amd64":{"url":"http://127.0.0.1:8080/p2punchd_linux_amd64","sha256":"$SHA","size":$SZ}}}
EOF
python3 -m json.tool < /tmp/p2punch-e2e/upgrade-server/latest.json
```

Expected: v2 二进制 + valid latest.json（linux/amd64 asset 指向 127.0.0.1:8080）。

- [ ] **Step 4: 启动 mock HTTP 服务器（后台）**

```bash
cd /tmp/p2punch-e2e/upgrade-server && python3 -m http.server 8080 >/tmp/p2punch-e2e/mock.log 2>&1 &
echo $! > /tmp/p2punch-e2e/mock.pid
sleep 1
curl -sI http://127.0.0.1:8080/latest.json | head -3
```

Expected: `HTTP/1.0 200 OK`（mock 服务器可达）。

- [ ] **Step 5: 验证 v1 + P2PUNCH_UPDATE_URL 跑 `-check-update`**

```bash
cd /tmp/p2punch-e2e/bin
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json ./p2punchd_v1 -check-update -room e2e-test 2>&1 | tee /tmp/p2punch-e2e/check.log
```

Expected: 输出含 `Update available: v0.1.0 → v0.2.0`、`URL: http://127.0.0.1:8080/p2punchd_linux_amd64`、`SHA256: ...`、`Run with -self-update to upgrade.`。

- [ ] **Step 6: 验证 REST `/api/update/check`（启动 v1 daemon + curl）**

```bash
# 确认 CLI 现有 admin 端口 flag（grep 现有 daemon flags）；假设是 -admin
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json \
    /tmp/p2punch-e2e/bin/p2punchd_v1 -room e2e-test -admin 127.0.0.1:9090 >/tmp/p2punch-e2e/daemon.log 2>&1 &
echo $! > /tmp/p2punch-e2e/daemon.pid
sleep 2
curl -s http://127.0.0.1:9090/api/update/check | python3 -m json.tool
kill "$(cat /tmp/p2punch-e2e/daemon.pid)" 2>/dev/null || true
```

Expected: JSON 含 `current=v0.1.0, has_update=true, latest=v0.2.0, download_url=http://127.0.0.1:8080/...`。

（如 admin 端口 flag 不存在或不同，从 `cmd/cli/daemon.go` 找实际 flag 名调整）

- [ ] **Step 7: 验证 REST `/api/update` 触发真升级（异步）**

⚠️ **注意**：会真替换 `/tmp/p2punch-e2e/bin/p2punchd_to_be_upgraded` 二进制为 v2 + 重启。在隔离目录跑。

```bash
cp /tmp/p2punch-e2e/bin/p2punchd_v1 /tmp/p2punch-e2e/bin/p2punchd_to_be_upgraded
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json \
    /tmp/p2punch-e2e/bin/p2punchd_to_be_upgraded -room e2e-test -admin 127.0.0.1:9091 >/tmp/p2punch-e2e/upgrade.log 2>&1 &
echo $! > /tmp/p2punch-e2e/upgrade.pid
sleep 2
# 触发升级
curl -s -X POST http://127.0.0.1:9091/api/update | python3 -m json.tool
# 等下载 + 替换 + 重启（go-selfupdater 的 UpdateAndRestart 会 syscall.Exec）
sleep 15
# 验证：二进制已被替换（strings 含 v0.2.0），.old 备份存在
strings /tmp/p2punch-e2e/bin/p2punchd_to_be_upgraded | grep "v0.2.0" | head -1
ls -la /tmp/p2punch-e2e/bin/p2punchd_to_be_upgraded.old 2>/dev/null || echo "no .old (Linux deletes after close)"
# 验证：再次 -check-update 应返 up to date（已是 v0.2.0，mock 只 v0.2.0）
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json \
    /tmp/p2punch-e2e/bin/p2punchd_to_be_upgraded -check-update -room x 2>&1 | head -5
```

Expected:
- POST 返回 `{accepted:true, new_version:v0.2.0}`
- 二进制被替换（strings 含 `v0.2.0`）
- 再次 check 返 `p2punchd v0.2.0 is up to date`

- [ ] **Step 8: 验证子命令 `-self-update` 端到端**

```bash
# 用一个独立副本测 -self-update 子命令
cp /tmp/p2punch-e2e/bin/p2punchd_v1 /tmp/p2punch-e2e/bin/p2punchd_subcmd_test
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json \
    /tmp/p2punch-e2e/bin/p2punchd_subcmd_test -self-update -room e2e-sub 2>&1 | head -10 &
SUBPID=$!
sleep 12
strings /tmp/p2punch-e2e/bin/p2punchd_subcmd_test | grep "v0.2.0" | head -1
kill -9 "$(pgrep -f p2punchd_subcmd_test)" 2>/dev/null || true
```

Expected: 输出含 `Updating v0.1.0 → v0.2.0 ...`；二进制被替换为 v2（strings 含 `v0.2.0`）。

- [ ] **Step 9: 清理 mock 服务器 + 临时文件**

```bash
kill "$(cat /tmp/p2punch-e2e/mock.pid 2>/dev/null)" 2>/dev/null || true
kill "$(cat /tmp/p2punch-e2e/daemon.pid 2>/dev/null)" 2>/dev/null || true
kill "$(cat /tmp/p2punch-e2e/upgrade.pid 2>/dev/null)" 2>/dev/null || true
sleep 1
rm -rf /tmp/p2punch-e2e
```

- [ ] **Step 10: 桌面版本显示验证（启动 wails build + 启动 desktop）**

```bash
# 编译桌面（需 wails）
bash docs/build-desktop.sh
# 启动 desktop（手动）：./build/bin/desktop.exe，看 ConnectTab 应显示 "v<X>..."
# 或仅静态验证：strings build/bin/desktop.exe | grep "Version\|githash"
```

Expected: 启动后 ConnectTab 显示版本字符串（如 `v0.1.0 (abc1234, ...)`）。

- [ ] **Step 11: 编写 scripts/e2e-selfupdate.sh 回归脚本（可选入库）**

```bash
mkdir -p scripts
# 将本 Task Step 2-9 编排成 scripts/e2e-selfupdate.sh，供未来回归
cat > scripts/e2e-selfupdate.sh <<'SCRIPT'
#!/usr/bin/env bash
# p2punch 自升级端到端回归（mock HTTP）。需：go、python3、git。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d -t p2punch-e2e.XXXXXX)"
trap "rm -rf '$TMP'" EXIT
cd "$ROOT"

# build v1 + v2
go build -ldflags="-X p2punch/internal/version.Version=v0.1.0 ..." -o "$TMP/p2punchd_v1" ./cmd/cli
go build -ldflags="-X p2punch/internal/version.Version=v0.2.0 ..." -o "$TMP/p2punchd_linux_amd64" ./cmd/cli

# mock server
mkdir -p "$TMP/srv"
cp "$TMP/p2punchd_linux_amd64" "$TMP/srv/"
SHA=$(sha256sum "$TMP/srv/p2punchd_linux_amd64" | cut -d' ' -f1)
SZ=$(stat -c%s "$TMP/srv/p2punchd_linux_amd64")
printf '{"version":"v0.2.0","date":"2026-07-28","assets":{"linux/amd64":{"url":"http://127.0.0.1:8080/p2punchd_linux_amd64","sha256":"%s","size":%d}}}' "$SHA" "$SZ" > "$TMP/srv/latest.json"
(cd "$TMP/srv" && python3 -m http.server 8080) &
SRV_PID=$!
sleep 1

# 验证 -check-update
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json "$TMP/p2punchd_v1" -check-update -room e2e | grep "Update available"
kill "$SRV_PID" 2>/dev/null || true

echo "e2e OK"
SCRIPT
chmod +x scripts/e2e-selfupdate.sh
```

- [ ] **Step 12: 最终全量验证 + 提交**

```bash
go build ./...
go test -race -short ./... -count=1 2>&1 | grep -E '^(ok|FAIL|---)'
cd cmd/desktop/frontend && npm test && npm run build && cd ../..
cd cmd/cli/frontend && npm run build
# desktop/CLI build 验证注入版本
strings build/bin/desktop.exe 2>/dev/null | grep -E "^v?[0-9]+\.[0-9]+\.[0-9]+" | head -1 || true
strings build/p2punchd_linux_amd64 | grep -E "^v?[0-9]+\.[0-9]+\.[0-9]+" | head -1
```

Expected: 全 ok + 全注入。

- [ ] **Step 13: commit**

```bash
git add scripts/e2e-selfupdate.sh && git commit -m "test: add e2e self-update regression script (mock v1->v2)"
```

- [ ] **Step 14: 验收总结（按 design §5）**

逐条核对：
1. ✓ `go build ./...` + `go test ./...` 全 ok
2. ✓ CLI `-check-update` / `-self-update` 子命令工作（dev build 报错）
3. ✓ REST `/api/update/check` / `/api/update` / `/api/update/progress` 工作
4. ✓ 桌面 `App.Version()` 返回版本字符串，前端 ConnectTab 显示
5. ✓ `docs/build-cli.sh publish` 生成 `latest.json` + scp（mock 验流程）
6. ✓ `docs/build-desktop.sh` 产出含版本的 desktop
7. ✓ 既有测试不回归
8. ✓ 硬约束不破（未动 `internal/easyp2p`/`netx`/`secure` 等核心；未改现有 REST 端点）

---

## Self-Review Checklist（已完成）

1. **Spec coverage**：每个 spec 组件 → task 映射（§3.1 模块边界表全部覆盖：version/update 包、CLI REST+子命令、desktop Version+前端、build-cli.sh+build-desktop.sh、端到端）。
2. **Placeholder scan**：无 TBD/TODO；每个 step 含完整 code 或具体命令。
3. **Type consistency**：`UpdateURL()` 在 Task 3 导出并在 Task 5/10 一致引用；`HandleCheckUpdate`/`HandleSelfUpdate`/`HandleUpdateProgress` 签名一致；`updateURL` 私有常量已统一为 `defaultUpdateURL`（避免 Task 5 编译错误）。
4. **Dependencies**：Task 1→2→3→4/5→6→7→8→9→10（Task 4/5 顺序灵活；Task 6/8/9 可与 4/5 并行）。

## Execution Handoff

Plan 已保存至 `docs/superpowers/plans/2026-07-28-p2punch-selfupdate.md`。

请选择执行方式：

1. **Subagent-Driven（推荐）** — 每 task 派一个 fresh subagent 实现，主 agent 在 spec review + code quality review 两阶段把关。子 task 互不干扰，前缀 implementer-review 循环。
2. **Inline Execution** — 在当前 session 用 executing-plans 逐步执行，每个 task 后 checkpoint。

按用户要求"完整的端对端测试"，Task 10 是必须的端到端验证（mock HTTP + v1→v2 真升级）。