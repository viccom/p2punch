# p2punch Relay 兜底实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 实现 p2punch relay 兜底（`cmd/relaysrv` 二进制 + 客户端 `v4-relay` mode），对称 NAT 等 P2P 全失败场景下经 VPS 中转 100% 可连通。

**Architecture:** 移植 nattraversal 的 TCP relay（io.Copy 配对）+ STUN 响应器为独立 `cmd/relaysrv`；客户端新增 `v4-relay` mode（MQTT ECDHE 换密钥 → token → TCP relay 配对 → secureUpgrade TLS + yamux）。手选触发（`-modes v4-relay`），ECDHE token 配对（relay server 零状态），端到端加密（relay 透传不解密）。

**Tech Stack:** Go 1.26，pion/stun（已依赖），crypto/ecdh + HKDF（`internal/crypto`），yamux（已依赖），MQTT paho（已依赖）。复用 p2punch `easyp2p`/`crypto`/`engine`/`secure`/`session`。

**Spec:** `docs/superpowers/specs/2026-07-22-p2punch-relay-design.md`（含完整组件规格 + 代码骨架 + 决策记录）。本计划与之配套，代码段引用 spec §节号。

**nattraversal 源**（移植基准）：`E:\tmp\nattraversal\cmd\signal\`（`relay.go` / `relay_fdlimit_{unix,windows}.go` / `main.go` 的 `startSTUN`）。

---

## 文件结构总览

```
cmd/relaysrv/                      # 新增二进制
  main.go                          # flag + handle + admin + graceful（~150 行）
  relay.go                         # 移植 nattraversal（RelayManager/relaySession，~230 行）
  relay_fdlimit_unix.go            # 移植（raiseFDLimit，原样）
  relay_fdlimit_windows.go         # 移植（no-op，原样）
  stun.go                          # 移植 startSTUN（~50 行）
  relay_test.go                    # 移植 + 改 room→token
  stun_test.go                     # 移植
internal/easyp2p/relay_keyx.go     # 新增（ExchangeRelayKey + RelayPairingToken，~55 行）
internal/easyp2p/relay_keyx_test.go# 新增（真实 MQTT 交换测试）
internal/engine/mode_v4_relay.go   # 新增（ModeV4Relay + readRelayReply，~80 行）
internal/engine/dep.go             # 改（AllModes + Deps.RelayServer + 注释）
internal/engine/registry.go        # 改（注册 v4-relay）
internal/engine/dep_test.go        # 改（改写 TestParseModes_RejectsRelay）
cmd/cli/{main,config,connection}.go# 改（-relay flag + Deps）
cmd/desktop/...                    # 改（同 cli）
cmd/{cli,desktop}/frontend/...ConnectTab.svelte  # 改（MODE_LIST 加 v4-relay）
docs/relaysrv.service              # 新增（systemd）
```

---

## Phase 0：移植 relay server 核心组件

### Task 0.1：移植 relay.go（RelayManager + relaySession）

**Files:**
- Create: `cmd/relaysrv/relay.go`
- Test: `cmd/relaysrv/relay_test.go`

- [ ] **Step 1：复制源 + 改 package**

  从 `E:\tmp\nattraversal\cmd\signal\relay.go` 复制到 `cmd/relaysrv/relay.go`，改 `package main`（已是）。relay.go 仅依赖标准库（fmt/io/log/net/sync/sync/atomic/time），无 nattraversal 内部 import，**零改 import**。

- [ ] **Step 2：配对 key room→token**

  relay.go 中 `RequestRelay(room string, ...)`、`CancelRelay(room ...)`、`pending map[string]*relayPending` 的语义 key 从 "room" 改为 "token"（参数名 `room`→`token`，注释改）。逻辑不变（map key 就是个字符串）。全局搜索 `room` 在 relay.go 内的出现，逐个改为 `token`（仅限 relay.go 内部语义，不影响 main.go）。

- [ ] **Step 3：移植测试**

  从 `E:\tmp\nattraversal\cmd\signal\relay_test.go` + `relay_timeout_test.go` 复制到 `cmd/relaysrv/relay_test.go`，改 package，改测试里的 room→token 入参。合并两个文件到一个 relay_test.go。

- [ ] **Step 4：跑测试**

  Run: `go test ./cmd/relaysrv/ -run TestRelay -v`
  Expected: PASS（配对、pending 超时、满、并发、一端断开传导全过）

- [ ] **Step 5：commit**

  ```bash
  git add cmd/relaysrv/relay.go cmd/relaysrv/relay_test.go
  git commit -m "feat(relaysrv): 移植 RelayManager（配对 io.Copy，room→token）"
  ```

### Task 0.2：移植 relay_fdlimit

**Files:**
- Create: `cmd/relaysrv/relay_fdlimit_unix.go`（`//go:build !windows`）
- Create: `cmd/relaysrv/relay_fdlimit_windows.go`（`//go:build windows`）

- [ ] **Step 1：原样复制**

  从 nattraversal `relay_fdlimit_unix.go` / `relay_fdlimit_windows.go` 原样复制（改 package main，已是）。零逻辑改动。

- [ ] **Step 2：编译验证**

  Run: `go build ./cmd/relaysrv/`
  Expected: 编译通过（Windows 上 unix 文件被 build tag 排除）

- [ ] **Step 3：commit**

  ```bash
  git add cmd/relaysrv/relay_fdlimit_*.go
  git commit -m "feat(relaysrv): 移植 raiseFDLimit（高并发 fd 自适应）"
  ```

### Task 0.3：移植 STUN 响应器

**Files:**
- Create: `cmd/relaysrv/stun.go`
- Test: `cmd/relaysrv/stun_test.go`

- [ ] **Step 1：抽出 startSTUN**

  从 `E:\tmp\nattraversal\cmd\signal\main.go` 第 766-814 行（`startSTUN` 函数）抽出到 `cmd/relaysrv/stun.go`。import：`fmt`/`log`/`net` + `github.com/pion/stun/v3`（p2punch go.mod 已有）。package main。

- [ ] **Step 2：移植 STUN 测试**

  从 nattraversal `cmd/signal/stun_test.go` 复制到 `cmd/relaysrv/stun_test.go`，改 package。

- [ ] **Step 3：跑测试**

  Run: `go test ./cmd/relaysrv/ -run TestSTUN -v`
  Expected: PASS（BindingRequest → XOR-Mapped-Address 响应）

- [ ] **Step 4：commit**

  ```bash
  git add cmd/relaysrv/stun.go cmd/relaysrv/stun_test.go
  git commit -m "feat(relaysrv): 移植 STUN 响应器（单 goroutine UDP）"
  ```

---

## Phase 1：relaysrv main + handle + admin

### Task 1.1：relaysrv main 骨架 + handle

**Files:**
- Create: `cmd/relaysrv/main.go`

- [ ] **Step 1：写 main.go**

  按 spec §5.1 实现。关键结构（完整代码见 spec §5.1，此处给出骨架）：

  ```go
  package main

  import ("bufio"; "context"; "fmt"; "log"; "net"; "net/http"; "os"; "os/signal"; "strings"; "sync"; "syscall"; "time")

  func main() {
      // flag: -relay :9999 -stun "" -admin ""
      relayAddr := flag.String("relay", ":9999", "relay TCP listen")
      stunAddr := flag.String("stun", "", "STUN UDP listen (empty=off)")
      adminAddr := flag.String("admin", "", "admin HTTP listen (empty=off)")
      flag.Parse()

      cur, _ := raiseFDLimit(65535)
      maxSessions := DefaultMaxRelaySessions
      if d := cur/3; d > 0 && d < maxSessions { maxSessions = d }
      maxPending := DefaultMaxPending
      if d := cur/3; d > 0 && d < maxPending { maxPending = d }

      if *stunAddr != "" { startSTUN(*stunAddr) }
      relay := NewRelayManager(maxSessions, maxPending)

      // admin HTTP（可选）：/health + /stats
      // listen TCP → accept → SetKeepAlive(30s) → go handle(conn, relay)
      // SIGTERM/SIGINT → close listener + handleWG.Wait(10s)
  }
  ```

  参考 nattraversal `cmd/signal/main.go` 的 `main()`（graceful shutdown/admin HTTP 模式），精简掉房间地址协议（无 JOIN/MYADDR/PEER）。完整 handle 逻辑：

  ```go
  func handle(conn net.Conn, relay *RelayManager, wg *sync.WaitGroup) {
      wg.Add(1); defer wg.Done()
      rawConn := conn; transferred := false
      defer func(){ if !transferred { conn.Close() } }()
      // 1. readLineStrict 读首行（10s 超时）→ "RELAY <token>"
      line, err := readLineStrict(conn, time.Now().Add(10*time.Second))
      if err != nil { return }
      parts := strings.SplitN(strings.TrimSpace(line), " ", 2)
      if len(parts) != 2 || parts[0] != "RELAY" { fmt.Fprintln(conn, "ERROR usage: RELAY <token>"); return }
      token := parts[1]
      // 2. RequestRelay
      paired, notify, err := relay.RequestRelay(token, rawConn)
      if err != nil { fmt.Fprintf(conn, "ERROR %s\n", err); return }
      transferred = true  // conn 已交 relay 接管
      if paired { fmt.Fprintln(conn, "RELAY_READY"); return }  // 第二端
      // 第一端：pending 等 notify 或超时
      select {
      case <-notify: fmt.Fprintln(conn, "RELAY_READY"); return
      case <-time.After(RelayPendingTimeout):
          relay.CancelRelay(token, rawConn)
          fmt.Fprintf(conn, "ERROR relay timeout (no peer within %v)\n", RelayPendingTimeout)
          conn.Close(); return
      }
  }
  ```

  `readLineStrict` 直接移植 nattraversal `cmd/signal/main.go` 同名函数（按字节读到 \n，1024 上限）。

- [ ] **Step 2：编译**

  Run: `go build -o /tmp/relaysrv.exe ./cmd/relaysrv/`
  Expected: 编译通过

- [ ] **Step 3：冒烟测试**

  手动：起 `/tmp/relaysrv.exe -relay :9999`，用 `nc` 连发 `RELAY testtoken123456`，应 pending（无输出，阻塞）；再起一个 nc 同 token，两端应收到 `RELAY_READY`，输入互通。

- [ ] **Step 4：commit**

  ```bash
  git add cmd/relaysrv/main.go
  git commit -m "feat(relaysrv): main + handle（RELAY <token> 配对 + graceful）"
  ```

---

## Phase 2：客户端密钥交换 relay_keyx

### Task 2.1：relay_keyx.go（ExchangeRelayKey + RelayPairingToken）

**Files:**
- Create: `internal/easyp2p/relay_keyx.go`
- Test: `internal/easyp2p/relay_keyx_test.go`

- [ ] **Step 1：写 relay_keyx.go**

  完整代码（spec §5.2）：

  ```go
  package easyp2p

  import (
      "bytes"; "context"; "encoding/base64"; "encoding/hex"; "fmt"; "time"
      "p2punch/internal/crypto"
  )

  type relayKeyExchange struct {
      PubKey string // base64(uncompressed P-256, 65 字节)
  }

  // ExchangeRelayKey: MQTT 交换 ECDHE 公钥 → sharedKey + isClient。
  // 参考 v6_direct.go:27-37（同款 signal + EXMODE_mutual）。用 crypto.ECDHEKey（ecdh+HKDF）。
  func ExchangeRelayKey(ctx context.Context, signal *MQTTSignalSession, sessionUid string, timeout time.Duration) (
      sharedKey *[crypto.KeyLen]byte, isClient bool, err error,
  ) {
      myKey, err := crypto.GenerateECDHEKey()
      if err != nil { return nil, false, err }
      myPub := myKey.PublicKeyBytes()
      payload := relayKeyExchange{PubKey: base64.StdEncoding.EncodeToString(myPub)}
      if err := signal.prepareTopic("p2punch-relay-keyx", sessionUid); err != nil {
          return nil, false, err
      }
      remote, _, err := MQTT_SecureExchangeWithSession[relayKeyExchange](
          ctx, signal, EXMODE_mutual, payload,
          MQTT_GenerateClientID(TopicDesc_Signal, sessionUid, 0),
          "p2punch-relay-keyx", sessionUid, timeout, nil)
      if err != nil { return nil, false, err }
      peerPubBytes, err := base64.StdEncoding.DecodeString(remote.PubKey)
      if err != nil { return nil, false, fmt.Errorf("decode peer pubkey: %w", err) }
      peerPub, err := crypto.FromPublicKeyBytes(peerPubBytes)
      if err != nil { return nil, false, fmt.Errorf("parse peer pubkey: %w", err) }
      sharedKey, err = myKey.DeriveSharedKey(peerPub)
      if err != nil { return nil, false, err }
      isClient = bytes.Compare(myPub, peerPubBytes) < 0
      return sharedKey, isClient, nil
  }

  // RelayPairingToken: HKDF(sharedKey,"p2punch-relay-pairing-v1")[:16] hex。
  func RelayPairingToken(sharedKey *[crypto.KeyLen]byte) (string, error) {
      t, err := crypto.DeriveKey(string(sharedKey[:]), "p2punch-relay-pairing-v1")
      if err != nil { return "", err }
      return hex.EncodeToString((*t)[:16]), nil
  }
  ```

- [ ] **Step 2：写测试（真实 MQTT）**

  `relay_keyx_test.go`：两端各起 goroutine 调 `NewMQTTSignalSession` + `ExchangeRelayKey`（同一 sessionUid/room，连公共 broker 如 broker.hivemq.com 或测试 broker），断言：
  - 两端 sharedKey 相等
  - isClient 一真一假（互补）
  - 两端 `RelayPairingToken(sharedKey)` 字符串相等（32 字符 hex）

  注意：`MQTTSignalSession` 是 struct 非 interface，无法 mock，测试用真实 MQTT broker（`-short` 跳过：`if testing.Short() { t.Skip("needs MQTT") }`）。

- [ ] **Step 3：跑测试**

  Run: `go test ./internal/easyp2p/ -run TestExchangeRelayKey -v`
  Expected: PASS（两端 sharedKey/token 一致、isClient 互补）

- [ ] **Step 4：commit**

  ```bash
  git add internal/easyp2p/relay_keyx.go internal/easyp2p/relay_keyx_test.go
  git commit -m "feat(easyp2p): relay_keyx（ECDHE 公钥交换 + 配对 token 派生）"
  ```

---

## Phase 3：engine mode_v4_relay + 集成

### Task 3.1：mode_v4_relay.go

**Files:**
- Create: `internal/engine/mode_v4_relay.go`

- [ ] **Step 1：写 ModeV4Relay + readRelayReply**

  完整代码（spec §5.3）+ readRelayReply 辅助：

  ```go
  package engine

  import (
      "bufio"; "context"; "errors"; "fmt"; "net"; "strings"; "time"
      "p2punch/internal/crypto"; "p2punch/internal/easyp2p"; "p2punch/internal/session"; "p2punch/internal/transport"
  )

  func ModeV4Relay(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error) {
      if deps.RelayServer == "" {
          return nil, nil, errors.New("v4-relay: no relay server configured (-relay)")
      }
      logw := logWriter(deps)
      signal, err := easyp2p.NewMQTTSignalSession(ctx,
          easyp2p.MQTT_GenerateClientID(easyp2p.TopicDesc_Signal, deps.Room, 0), "", logw)
      if err != nil { return nil, nil, fmt.Errorf("v4-relay mqtt: %w", err) }
      defer signal.Close()
      sharedKey, isClient, err := easyp2p.ExchangeRelayKey(ctx, signal, deps.Room, 25*time.Second)
      if err != nil { return nil, nil, fmt.Errorf("v4-relay keyx: %w", err) }
      token, err := easyp2p.RelayPairingToken(sharedKey)
      if err != nil { return nil, nil, fmt.Errorf("v4-relay token: %w", err) }
      tcpConn, err := net.DialTimeout("tcp", deps.RelayServer, 15*time.Second)
      if err != nil { return nil, nil, fmt.Errorf("v4-relay dial: %w", err) }
      fmt.Fprintf(tcpConn, "RELAY %s\n", token)
      line, err := readRelayReply(tcpConn, 130*time.Second)
      if err != nil || !strings.HasPrefix(line, "RELAY_READY") {
          tcpConn.Close()
          return nil, nil, fmt.Errorf("v4-relay pair: %s (%v)", line, err)
      }
      transport.TuneTCPConn(tcpConn.(*net.TCPConn))
      mux, err := secureUpgrade(ctx, tcpConn, sharedKey, isClient, false, logw)
      if err != nil { tcpConn.Close(); return nil, nil, fmt.Errorf("v4-relay secure: %w", err) }
      return &session.Outcome{Mux: mux, IsClient: isClient,
          Local: tcpConn.LocalAddr(), Remote: tcpConn.RemoteAddr()}, sharedKey, nil
  }

  // readRelayReply 读 relay server 首行应答（RELAY_READY / ERROR），带超时。
  func readRelayReply(conn net.Conn, timeout time.Duration) (string, error) {
      conn.SetReadDeadline(time.Now().Add(timeout))
      defer conn.SetReadDeadline(time.Time{})
      line, err := bufio.NewReader(conn).ReadString('\n')
      return strings.TrimSpace(line), err
  }
  ```

- [ ] **Step 2：编译**

  Run: `go build ./internal/engine/`
  Expected: 通过

- [ ] **Step 3：commit**

  ```bash
  git add internal/engine/mode_v4_relay.go
  git commit -m "feat(engine): mode_v4_relay（MQTT 换密钥 → relay → secureUpgrade）"
  ```

### Task 3.2：engine 集成（AllModes + Deps + Registry + 测试改写）

**Files:**
- Modify: `internal/engine/dep.go`
- Modify: `internal/engine/registry.go`
- Modify: `internal/engine/dep_test.go`

- [ ] **Step 1：改 dep.go（TDD — 先改测试）**

  `dep_test.go` 的 `TestParseModes_RejectsRelay`（line 23-27）当前断言 `ParseModes("v4-relay")` 返 error。改为放行：

  ```go
  func TestParseModes_AllowsRelay(t *testing.T) {
      got, err := ParseModes("v4-relay")
      if err != nil { t.Fatalf("v4-relay should be allowed: %v", err) }
      if len(got) != 1 || got[0] != "v4-relay" { t.Fatalf("got %v", got) }
  }
  ```

  并补 DefaultModes 不含 v4-relay 的回归：

  ```go
  func TestDefaultModes_ExcludesRelay(t *testing.T) {
      got, _ := ParseModes("")
      for _, m := range got { if m == "v4-relay" { t.Fatal("default chain must not include v4-relay") } }
  }
  ```

- [ ] **Step 2：跑测试确认失败**

  Run: `go test ./internal/engine/ -run TestParseModes_AllowsRelay`
  Expected: FAIL（v4-relay 仍被 AllModes 拒绝）

- [ ] **Step 3：改 dep.go 放行 v4-relay**

  ```go
  // dep.go AllModes 加 v4-relay
  var AllModes = map[string]bool{
      "lan": true, "tcp-v6": true, "udp-v6": true, "udp-v4": true, "tcp-v4": true,
      "v4-relay": true,
  }
  // Deps 加 RelayServer
  type Deps struct {
      // ... 现有字段 ...
      RelayServer string // v4-relay mode 用（空=不启用）；类比 STUNServers/MQTTBrokers
  }
  // ParseModes 注释：移除 "v4-relay is rejected"，改为 "v4-relay 手选（不在 DefaultModes）"
  ```
  DefaultModes **不变**（`["lan","tcp-v6","udp-v6","udp-v4"]`）。

- [ ] **Step 4：改 registry.go 注册**

  ```go
  Registry["v4-relay"] = ModeV4Relay
  ```

- [ ] **Step 5：跑测试通过**

  Run: `go test ./internal/engine/ -v`
  Expected: PASS（含新 AllowsRelay + ExcludesRelay）

- [ ] **Step 6：commit**

  ```bash
  git add internal/engine/dep.go internal/engine/registry.go internal/engine/dep_test.go
  git commit -m "feat(engine): 注册 v4-relay mode（AllModes + Deps.RelayServer）"
  ```

---

## Phase 4：客户端入口（cli / desktop / 前端）

### Task 4.1：cmd/cli -relay flag + Deps

**Files:**
- Modify: `cmd/cli/main.go`（flag）
- Modify: `cmd/cli/config.go`（Config.RelayServer + ConnectOpts.RelayServer）
- Modify: `cmd/cli/connection.go`（runConnection 构造 Deps 时填 RelayServer）

- [ ] **Step 1：Config + ConnectOpts 加 RelayServer**

  `config.go`：`ConnectOpts` 加 `RelayServer string \`json:"relayServer"\``；`Config` 加同字段。`Config.ConnectOpts()` 投影补 `RelayServer: c.RelayServer`。

- [ ] **Step 2：main.go flag**

  ```go
  relay := flag.String("relay", "", "relay server host:port（v4-relay mode 用，空=不启用）")
  // 传入 NewDaemon：覆盖 cfg.RelayServer if *relay != ""
  ```

  `NewDaemon` 加 relayOverride 参数（类比 room/modes override）。

- [ ] **Step 3：connection.go Deps**

  `runConnection` 的 `engine.Deps{...}` 加 `RelayServer: opts.RelayServer`。

- [ ] **Step 4：编译 + 测试**

  Run: `go build ./cmd/cli/ && go test ./cmd/cli/`
  Expected: 通过（现有测试不回归）

- [ ] **Step 5：commit**

  ```bash
  git add cmd/cli/main.go cmd/cli/config.go cmd/cli/connection.go
  git commit -m "feat(cli): -relay flag + Deps.RelayServer"
  ```

### Task 4.2：cmd/desktop -relay flag + Deps

**Files:**
- Modify: `cmd/desktop/config.go`（Config/ConnectOpts.RelayServer）
- Modify: `cmd/desktop/connection.go`（Deps）

- [ ] **Step 1：同 cli 模式**

  desktop `config.go` 加 RelayServer 字段（Config + ConnectOpts）；`connection.go` Deps 填 RelayServer。desktop 前端会通过 ConnectOpts 传（下个 task）。

- [ ] **Step 2：编译**

  Run: `go build ./cmd/desktop/`
  Expected: 通过

- [ ] **Step 3：commit**

  ```bash
  git add cmd/desktop/config.go cmd/desktop/connection.go
  git commit -m "feat(desktop): ConnectOpts.RelayServer"
  ```

### Task 4.3：前端 ConnectTab MODE_LIST + relay 输入

**Files:**
- Modify: `cmd/cli/frontend/src/components/tabs/ConnectTab.svelte`
- Modify: `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte`

- [ ] **Step 1：MODE_LIST 加 v4-relay**

  ```js
  const MODE_LIST = ['lan', 'tcp-v6', 'udp-v6', 'udp-v4', 'tcp-v4', 'v4-relay']
  ```

- [ ] **Step 2：relay server 输入框 + connect 参数**

  ConnectTab 加 relay 输入框（`relay` 变量），`connect({..., relayServer: relay})`。回填 `cfg.relayServer`。

- [ ] **Step 3：构建前端**

  cli: `cd cmd/cli/frontend && npm run build`
  desktop: `cd cmd/desktop && wails build`（或 dev 验证）

- [ ] **Step 4：commit**

  ```bash
  git add cmd/cli/frontend/ cmd/desktop/frontend/
  git commit -m "feat(frontend): ConnectTab 加 v4-relay + relay server 输入"
  ```

---

## Phase 5：端到端测试 + 文档 + 构建验证

### Task 5.1：端到端集成测试

**Files:**
- Test: `cmd/relaysrv/e2e_test.go`（或 `internal/engine/mode_v4_relay_test.go`）

- [ ] **Step 1：写 e2e 测试**

  测试流程（`-short` 跳过，需真实 MQTT）：
  1. `net.Listen("tcp", ":0")` 起本地 relaysrv（in-process，复用 main 的 handle 逻辑或直接 `NewRelayManager` + 手动 accept）
  2. 两端 goroutine 各跑 `ModeV4Relay`（同 room，RelayServer=本地 listener 地址）
  3. 断言两端 session 建立，`sess.SendText` 双向收发成功

- [ ] **Step 2：跑 e2e**

  Run: `go test ./cmd/relaysrv/ -run TestE2E -v`
  Expected: PASS（验证 TLS 穿透 io.Copy 时序 + isClient 互补）

- [ ] **Step 3：commit**

  ```bash
  git add cmd/relaysrv/e2e_test.go
  git commit -m "test(relaysrv): 端到端集成（本地 relay + 两端 v4-relay）"
  ```

### Task 5.2：文档（CLAUDE.md + README + systemd）

**Files:**
- Modify: `CLAUDE.md`（加 relaysrv + v4-relay 说明）
- Modify: `README.md`（部署 + 用法）
- Create: `docs/relaysrv.service`（systemd unit）

- [ ] **Step 1：写 systemd unit**

  参考 `docs/p2punchd.service`，写 `docs/relaysrv.service`（ExecStart=/usr/local/bin/relaysrv -relay :9999 -stun :3478）。

- [ ] **Step 2：CLAUDE.md / README**

  加 relaysrv 章节（构建/部署/flag）+ v4-relay mode 说明（手选 `-modes v4-relay`，需配 `-relay`）。

- [ ] **Step 3：commit**

  ```bash
  git add CLAUDE.md README.md docs/relaysrv.service
  git commit -m "docs(relay): relaysrv 部署 + v4-relay 用法"
  ```

### Task 5.3：全量构建 + 测试 + vet

- [ ] **Step 1：全量验证**

  ```bash
  go build ./...          # 所有包编译
  go test ./...           # 所有测试
  go test -race ./...     # race 检测
  go vet ./...            # 静态检查
  ```

  Expected: 全绿（relay feature 不破坏现有 desktop/cli）

- [ ] **Step 2：交叉编译 relaysrv（Linux 部署）**

  ```bash
  GOOS=linux GOARCH=amd64 go build -o relaysrv_linux_amd64 ./cmd/relaysrv
  ```

- [ ] **Step 3：commit（若有构建产物修正）**

  ```bash
  git add -A
  git commit -m "chore(relay): 全量构建验证通过"
  ```

---

## 自审（计划完成后核对）

- [ ] **Spec 覆盖**：spec §1-12 每节是否都有对应 task？（Context/目标→计划目标；决策→各 task 实现；组件§5→Phase 0-3；协议§6→Task 1.1 handle；错误§7→relay.go 移植 + handle；安全§8→token+TLS；测试§9→各 task test + Task 5.1；文件清单§10→文件结构总览；风险§11→Task 5.1 e2e 覆盖时序）
- [ ] **类型一致**：`RelayPairingToken` 返回 `(string, error)` 在 Task 2.1 定义、Task 3.1 调用一致；`ExchangeRelayKey` 返回 `(sharedKey, isClient, err)` 一致；`Deps.RelayServer` 在 dep.go 定义、connection.go 填充一致。
- [ ] **占位符扫描**：无 TBD/TODO，代码段完整。

---

## 执行说明

任务有强依赖链（Phase 0 移植 → Phase 1 main → Phase 2 keyx → Phase 3 mode/集成 → Phase 4 入口 → Phase 5 e2e/文档）。适合 **subagent-driven-development**（每 task fresh subagent + 两阶段 review）。Phase 0-3 可 TDD 快速迭代；Phase 5 的 e2e 需真实 MQTT broker。

**风险聚焦**（实现期重点验证）：
1. Task 2.1 的 `ExchangeRelayKey` 真实 MQTT 双向交换（两端 sessionUid 一致 → sharedKey 一致）—— Phase 2 测试覆盖。
2. Task 5.1 的 TLS 穿透 io.Copy 时序 + isClient 互补 —— e2e 覆盖（spec §11 risk②）。
