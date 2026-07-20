# p2punch 实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 从零构建 p2punch——零基础设施的 P2P 桌面工具，fork gonc 的 easyp2p+netx 作打洞核心，复刻 nattraversal desktop 全部功能。

**Architecture:** 两层来源——fork gonc `easyp2p`+`netx`（~7000 行，负责 MQTT 信令/多 STUN/NAT 分类/低 TTL 打洞/生日悖论/LAN 发现，产出裸 conn + ECDHE SharedKey）+ 新写应用层（crypto/session/tunnel/engine，参考 nattraversal，负责加密/会话/隧道/模式编排）+ 复刻 desktop（wails v2 + Svelte）。数据流：easyp2p 打洞 → session 包装 QUIC/TCP → desktop 调用。

**Tech Stack:** Go 1.26、`paho.mqtt.golang`、`pion/stun/v3`、`quic-go`、`golang.org/x/crypto`、`golang.org/x/net`（IPv4 多播）、`golang.org/x/sys`（Windows IP_TTL）、wails v2、Svelte。

**设计依据:** `docs/superpowers/specs/2026-07-21-p2punch-design.md`

**源仓库定位:**
- gonc（fork 源）: `E:\github.com\p2p-gonc\gonc`
- nattraversal（移植源）: `E:\tmp\nattraversal`
- p2punch（目标）: `E:\github.com\p2punch`

---

## 文件结构总览

### 阶段 1 — fork gonc（拷贝现有代码 + import 替换，非新写）
| 操作 | 文件 |
|---|---|
| Create（从 gonc 拷贝） | `internal/netx/*.go`（9 文件 + test）、`internal/easyp2p/*.go`（5 文件 + test）、`internal/misc/logger.go` |
| Modify | 上述文件 import path；`internal/easyp2p/p2p.go`（删 gonc.cc 默认列表 + 换 p2punch 列表 + 替换 secure 调用）|
| Modify | `go.mod`（加依赖）|

### 阶段 2 — 应用基础层（新写 + 从 nattraversal 移植）
| 操作 | 文件 | 责任 |
|---|---|---|
| Create | `internal/crypto/key.go` | HKDF 派生 |
| Create | `internal/crypto/rand.go` | 随机串（替代 gonc secure 的 3 函数）|
| Create | `internal/crypto/ecdhe.go` | ECDHE P-256 + HKDF SharedKey |
| Create | `internal/crypto/conn.go` | AES-256-GCM 包装 net.Conn |
| Create | `internal/tunnel/{protocol,tunnel,tcp,udp}.go` | 端口映射（从 nattraversal 移植）|
| Create | `internal/transport/config.go` | QUIC/TCP 调优（从 nattraversal 移植）|
| Create | `internal/session/{session,heartbeat,speedtest,filetransfer,tcp,quic}.go` | 统一会话层 |

### 阶段 3 — 模式链编排（新写）
| 操作 | 文件 | 责任 |
|---|---|---|
| Create | `internal/engine/dep.go` | Deps/Outcome/ParseModes/Registry |
| Create | `internal/engine/mode_lan.go` `mode_v6.go` `mode_v4_udp.go` `mode_v4_tcp.go` | 4 模式调 easyp2p |

### 阶段 4 — desktop 移植（从 nattraversal 移植 + 改造）
| 操作 | 文件 |
|---|---|
| Create | `cmd/desktop/{main,app,config,connection,events,statemachine,tray_windows,tray_other,launcher,icon}.go` |
| Create | `cmd/desktop/frontend/src/**`（Svelte 5 Tab + lib）|
| Create | `cmd/desktop/wails.json`、`cmd/desktop/embed.go` |

### 阶段 5 — 端到端 + 构建
验证 + `wails build` + 文档。

---

## 阶段 1: fork gonc + 仓库基础

> 本阶段是**机械移植**：拷贝 gonc 现有代码 + 全局替换 import path + 删 gonc.cc。代码已存在且经 gonc 测试验证，故用"拷贝/替换/编译/test 通过/commit"粒度，不走 TDD。

### Task 1.1: 拷贝 gonc netx → internal/netx + 替换其 misc import

**Files:**
- Create: `internal/netx/*.go`（从 `E:\github.com\p2p-gonc\gonc\netx\` 拷贝全部 `.go`）

- [ ] **Step 1: 拷贝 netx 包**

```bash
mkdir -p "E:/github.com/p2punch/internal/netx"
cp "E:/github.com/p2p-gonc/gonc/netx/"*.go "E:/github.com/p2punch/internal/netx/"
```

- [ ] **Step 2: 修复 netx 内部对 gonc misc 的引用**

`netx/UDPSession_test.go:13` 引用了 `github.com/threatexpert/gonc/v2/misc`。先看它用了 misc 的什么（应只是 logger），再决定替换。运行：

```bash
grep -n "misc\." "E:/github.com/p2punch/internal/netx/UDPSession_test.go"
```

预期：测试里用 `misc.NewLog`。这会在 Task 1.3 fork `internal/misc/logger.go` 后改为 `p2punch/internal/misc`，无需现在处理。**本步仅记录，不改。**

- [ ] **Step 3: package 名保持 `netx`**

确认所有拷贝来的文件 `package netx` 声明不变（gonc 原就是 `package netx`）：

```bash
grep -n "^package " "E:/github.com/p2punch/internal/netx/"*.go | sort -u
```

预期：全部 `package netx`。

- [ ] **Step 4: 暂不编译（依赖未就绪），进入 Task 1.2**

### Task 1.2: 拷贝 gonc easyp2p → internal/easyp2p + 替换 import path

**Files:**
- Create: `internal/easyp2p/*.go`（从 `E:\github.com\p2p-gonc\gonc\easyp2p\` 拷贝全部 `.go`）

- [ ] **Step 1: 拷贝 easyp2p 包**

```bash
mkdir -p "E:/github.com/p2punch/internal/easyp2p"
cp "E:/github.com/p2p-gonc/gonc/easyp2p/"*.go "E:/github.com/p2punch/internal/easyp2p/"
```

- [ ] **Step 2: 全局替换 easyp2p + netx 内部 import path**

对所有 fork 来的文件（easyp2p + netx），把 gonc module path 替换为 p2punch：

```bash
cd "E:/github.com/p2punch"
sed -i 's|github.com/threatexpert/gonc/v2/easyp2p|p2punch/internal/easyp2p|g' internal/easyp2p/*.go internal/netx/*.go
sed -i 's|github.com/threatexpert/gonc/v2/netx|p2punch/internal/netx|g' internal/easyp2p/*.go internal/netx/*.go
sed -i 's|github.com/threatexpert/gonc/v2/misc|p2punch/internal/misc|g' internal/easyp2p/*.go internal/netx/*.go
```

- [ ] **Step 3: 确认 secure 引用待 Task 1.4 处理**

```bash
grep -rn "gonc/v2/secure" "E:/github.com/p2punch/internal/easyp2p/"
```

预期：仍有 3 处 `secure.MakeSeed` / `secure.GenerateSeededRandomString` / `secure.GenerateSecureRandomString`（p2p.go），import 行 1 处。Task 1.4 替换。

- [ ] **Step 4: 确认无残留 gonc import**

```bash
grep -rn "threatexpert/gonc" "E:/github.com/p2punch/internal/" | grep -v "secure"
```

预期：空（secure 的在 Task 1.4 清除）。

### Task 1.3: fork misc/logger.go → internal/misc

easyp2p + netx test 用了 `misc.NewLog`。misc 包有 6 文件，但 easyp2p 只用 logger.go 的 `NewLog`。只 fork 这一个文件。

**Files:**
- Create: `internal/misc/logger.go`（从 `E:\github.com\p2p-gonc\gonc\misc\logger.go` 拷贝）

- [ ] **Step 1: 拷贝 logger.go**

```bash
mkdir -p "E:/github.com/p2punch/internal/misc"
cp "E:/github.com/p2p-gonc/gonc/misc/logger.go" "E:/github.com/p2punch/internal/misc/"
```

- [ ] **Step 2: 确认 package 名 + 无外部 gonc 依赖**

```bash
head -1 "E:/github.com/p2punch/internal/misc/logger.go"
grep -n "gonc/v2" "E:/github.com/p2punch/internal/misc/logger.go" || echo "无 gonc 依赖 ✓"
```

预期：`package misc`；无 gonc 依赖。若 logger.go 内部引用了 misc 其他文件（如 strx.go）的符号，按报错把对应函数一并拷入；`misc.NewLog` 通常只依赖标准库 `log`/`io`。

- [ ] **Step 3: 确认 easyp2p/netx 的 misc import 已指向 p2punch/internal/misc**（Task 1.2 Step 2 已替换）

```bash
grep -rn "p2punch/internal/misc" "E:/github.com/p2punch/internal/"
```

预期：easyp2p 4 处 + netx test 1 处。

### Task 1.4: 剥离 secure 依赖（3 个随机函数内联到 internal/crypto/rand.go）

easyp2p/p2p.go 用了 secure 的 3 个随机串函数。这 3 个函数本质是基于 `crypto/rand` 的随机字符串生成。新建 `internal/crypto/rand.go` 提供等价实现，替换 easyp2p 的调用。

**Files:**
- Create: `internal/crypto/rand.go` + `internal/crypto/rand_test.go`
- Modify: `internal/easyp2p/p2p.go`（替换 import 与 3 处调用）

- [ ] **Step 1: 写 internal/crypto/rand.go**

```go
// Package crypto provides ECDHE key agreement, HKDF derivation, and AES-256-GCM
// channel encryption for p2punch P2P sessions.
package crypto

import (
	"crypto/rand"
	"encoding/hex"
)

// MakeSeed returns a 32-byte random seed (crypto/rand). Replaces gonc secure.MakeSeed.
func MakeSeed() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// GenerateSecureRandomString returns n*0.5 bytes of hex-encoded crypto-random.
// Replaces gonc secure.GenerateSecureRandomString (used for MQTT topicSalt / tid).
func GenerateSecureRandomString(n int) (string, error) {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b)[:n], nil
}

// GenerateSeededRandomString returns n hex chars derived deterministically from seed.
// Replaces gonc secure.GenerateSeededRandomString (used for clientID derivation).
// Determinism matches gonc: SHA-256 of seed, hex-encoded, truncated to n.
func GenerateSeededRandomString(n int, seed []byte) string {
	h := sha256Sum(seed)
	s := hex.EncodeToString(h[:])
	if n < len(s) {
		return s[:n]
	}
	return s
}

// sha256Sum is a tiny helper to avoid pulling crypto/sha256 into every caller.
func sha256Sum(b []byte) [32]byte {
	return sha256SumImpl(b)
}
```

> 注：gonc secure 的精确实现需在 Step 2 比对（见下）。若 gonc 用的是 base64 或不同截断，以 gonc 行为为准——**必须保证 p2punch 两端派生结果一致**（两端用同一 rand.go，天然一致）。

- [ ] **Step 2: 比对 gonc secure 的精确实现，修正 rand.go**

```bash
grep -n -A 15 "func MakeSeed\|func GenerateSecureRandomString\|func GenerateSeededRandomString" \
  "E:/github.com/p2p-gonc/gonc/secure/utils.go" "E:/github.com/p2p-gonc/gonc/secure/"*.go 2>/dev/null
```

读 gonc 原实现，把 rand.go 改成**行为完全一致**（编码方式、长度、截断）。由于 p2punch 两端都用我们的 rand.go，只要内部一致即可，但贴近 gonc 实现能减少意外。

- [ ] **Step 3: 写 rand_test.go（TDD：验证长度与随机性）**

```go
package crypto

import (
	"strings"
	"testing"
)

func TestGenerateSecureRandomString_Length(t *testing.T) {
	for _, n := range []int{1, 8, 10, 16} {
		s, err := GenerateSecureRandomString(n)
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		if len(s) != n {
			t.Errorf("n=%d: got len %d", n, len(s))
		}
	}
}

func TestGenerateSecureRandomString_Uniqueness(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		s, _ := GenerateSecureRandomString(10)
		if seen[s] {
			t.Fatal("dup random string")
		}
		seen[s] = true
	}
}

func TestGenerateSeededRandomString_Deterministic(t *testing.T) {
	seed := []byte("fixed-seed")
	a := GenerateSeededRandomString(8, seed)
	b := GenerateSeededRandomString(8, seed)
	if a != b {
		t.Fatalf("seeded not deterministic: %q vs %q", a, b)
	}
	if len(a) != 8 {
		t.Errorf("len %d", len(a))
	}
}

func TestGenerateSeededRandomString_HexOnly(t *testing.T) {
	s := GenerateSeededRandomString(16, []byte("x"))
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			t.Fatalf("non-hex char %q in %q", c, s)
		}
	}
}
```

- [ ] **Step 4: 补 rand.go 缺失的 import（sha256SumImpl）**

在 rand.go 末尾补一个真实实现，把 `sha256SumImpl` 指向 `crypto/sha256`：

```go
import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

// ... existing code ...

func sha256SumImpl(b []byte) [32]byte { return sha256.Sum256(b) }
```

并删除前面的占位 `sha256Sum` 包装，直接让 `GenerateSeededRandomString` 调 `sha256.Sum256(seed)`。最终 rand.go 应无 `sha256Sum`/`sha256SumImpl` 中间层——这两步合并后 rand.go 形如：

```go
package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

func MakeSeed() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

func GenerateSecureRandomString(n int) (string, error) {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b)[:n], nil
}

func GenerateSeededRandomString(n int, seed []byte) string {
	h := sha256.Sum256(seed)
	s := hex.EncodeToString(h[:])
	if n < len(s) {
		return s[:n]
	}
	return s
}
```

- [ ] **Step 5: 替换 easyp2p/p2p.go 的 secure 调用**

```bash
cd "E:/github.com/p2punch"
# 删 secure import 行
sed -i '/"github.com\/threatexpert\/gonc\/v2\/secure"/d' internal/easyp2p/p2p.go
# 加 p2punch crypto import（在 import 块内 misc 行后）
sed -i 's|"p2punch/internal/misc"|"p2punch/internal/misc"\n\t"p2punch/internal/crypto"|' internal/easyp2p/p2p.go
# 替换 3 处调用
sed -i 's|secure\.MakeSeed()|crypto.MakeSeed()|g' internal/easyp2p/p2p.go
sed -i 's|secure\.GenerateSeededRandomString|crypto.GenerateSeededRandomString|g' internal/easyp2p/p2p.go
sed -i 's|secure\.GenerateSecureRandomString|crypto.GenerateSecureRandomString|g' internal/easyp2p/p2p.go
```

注意：`crypto.GenerateSecureRandomString` 返回 `(string, error)`，而 gonc `secure.GenerateSecureRandomString` 可能只返回 `string`（内部 panic on error）。若 gonc 原签名无 error，需在 p2p.go 调用处改为 `tid, err := crypto.GenerateSecureRandomString(10); if err != nil { return ... }`。**Step 2 比对后定签名**：若要零改 p2p.go 调用处，让 rand.go 的 `GenerateSecureRandomString` 返回单 `string`（error 时 panic 或返回空）。**推荐**：rand.go 提供单返回值版 `GenerateSecureRandomString(n) string`（内部 log.Fatal on error，与 gonc 一致），保持 p2p.go 调用零改动。

- [ ] **Step 6: 确认无 secure 残留**

```bash
grep -rn "gonc/v2/secure\|secure\." "E:/github.com/p2punch/internal/easyp2p/"
```

预期：空。

### Task 1.5: 删 gonc.cc 默认列表 + 换 p2punch 默认 STUN/MQTT 列表

**Files:**
- Modify: `internal/easyp2p/p2p.go`（`MQTTBrokerServers` 变量）
- Modify: `internal/easyp2p/stun.go`（`STUNServers` 变量）

- [ ] **Step 1: 定位默认列表定义**

```bash
grep -n "MQTTBrokerServers\|gonc.cc\|STUNServers" "E:/github.com/p2punch/internal/easyp2p/p2p.go" "E:/github.com/p2punch/internal/easyp2p/stun.go"
```

- [ ] **Step 2: 替换 MQTT broker 列表（删 mqtt.gonc.cc）**

在 `internal/easyp2p/p2p.go` 找到 `MQTTBrokerServers = []string{...}`，改为：

```go
MQTTBrokerServers []string = []string{
	"tcp://broker.hivemq.com:1883",
	"tcp://broker.emqx.io:1883",
	"tcp://test.mosquitto.org:1883",
}
```

- [ ] **Step 3: 替换 STUN 列表（删 stun.gonc.cc，用 nattraversal 实测列表）**

在 `internal/easyp2p/stun.go` 找到 `STUNServers = []string{...}`，改为：

```go
STUNServers []string = []string{
	"udp://stun.cloudflare.com:3478",
	"udp://stun.l.google.com:19302",
	"udp://stun1.l.google.com:19302",
	"udp://stun2.l.google.com:19302",
	"udp://stun.ekiga.net:3478",
}
```

> gonc STUN 列表含 TCP STUN（`tcp://turn.cloudflare.com:80`）。p2punch 保留 TCP STUN 条目以支持 v6-tcp/v4-tcp 模式的 NAT 分类，但删 gonc.cc。若 gonc 原 list 有 cloudflare TCP 条目，保留之。Step 1 grep 看清原始格式后精确替换。

- [ ] **Step 4: 确认无 gonc.cc 残留**

```bash
grep -rn "gonc.cc" "E:/github.com/p2punch/internal/"
```

预期：空。

### Task 1.6: go mod tidy + go build + go test 验证 fork

- [ ] **Step 1: 补 go.mod 依赖**

```bash
cd "E:/github.com/p2punch"
go get github.com/eclipse/paho.mqtt.golang@v1.5.1
go get github.com/pion/stun/v3@latest
go get golang.org/x/net@latest
go get golang.org/x/sys@latest
go mod tidy
```

- [ ] **Step 2: 编译全部**

```bash
cd "E:/github.com/p2punch"
go build ./...
```

预期：无编译错误。若有，最可能是：gonc 某文件引用了 misc 非 logger 的符号（如 strx），或 secure 替换处签名不匹配。逐个修复（缺啥补拷啥文件、签名对齐）。

- [ ] **Step 3: 跑 fork 来的测试**

```bash
cd "E:/github.com/p2punch"
go test ./internal/easyp2p/ ./internal/netx/ ./internal/misc/ ./internal/crypto/
```

预期：gonc 原 test（easyp2p/stun_test、lan_test、p2p_context_test、netx/*_test、UDPSession_test）全绿 + 新 rand_test 绿。MQTT/STUN 相关 test 若需外网可能 skip 或失败，记录但不阻塞（标注为集成测试）。

- [ ] **Step 4: go vet**

```bash
cd "E:/github.com/p2punch"
go vet ./...
```

预期：无告警。

### Task 1.7: 提交阶段 1

- [ ] **Step 1: commit**

```bash
cd "E:/github.com/p2punch"
git add -A
git commit -m "feat(fork): fork gonc easyp2p+netx 进 internal/，删 gonc.cc，剥离 secure/misc 依赖"
```

**阶段 1 检查点：** `go build ./...` 通过，`go test ./internal/...` fork 测试绿，无 gonc.cc/secure 残留，import path 全部指向 p2punch。p2punch 已拥有可独立使用的 P2P 打洞库（easyp2p.Easy_P2P_MP 可调）。

---

## 阶段 2: 应用基础层（crypto / tunnel / transport / session）

> 新写核心走 TDD；从 nattraversal 移植的（tunnel/transport/session 协议）拷贝后跑原 test。

### Task 2.1: internal/crypto/key.go（HKDF 派生）

**Files:**
- Create: `internal/crypto/key.go` + `internal/crypto/key_test.go`

- [ ] **Step 1: 写 key.go**

```go
package crypto

import (
	"crypto/sha256"
	"fmt"
	"io"

	"golang.org/x/crypto/hkdf"
)

// KeyLen is the AES-256 key length in bytes.
const KeyLen = 32

// DeriveKey returns a 32-byte key derived from secret and a context string
// via HKDF-SHA256 with a domain-separated salt.
func DeriveKey(secret string, ctx string) (*[KeyLen]byte, error) {
	salt := fmt.Sprintf("p2punch-%s", ctx)
	r := hkdf.New(sha256.New, []byte(secret), []byte(salt), []byte(ctx))
	var key [KeyLen]byte
	if _, err := io.ReadFull(r, key[:]); err != nil {
		return nil, fmt.Errorf("crypto: hkdf: %w", err)
	}
	return &key, nil
}
```

- [ ] **Step 2: 写 key_test.go**

```go
package crypto

import (
	"testing"
)

func TestDeriveKey_Length(t *testing.T) {
	k, err := DeriveKey("secret", "ctx")
	if err != nil {
		t.Fatal(err)
	}
	if len(k) != KeyLen {
		t.Errorf("len %d, want %d", len(k), KeyLen)
	}
}

func TestDeriveKey_Deterministic(t *testing.T) {
	a, _ := DeriveKey("secret", "ctx")
	b, _ := DeriveKey("secret", "ctx")
	if *a != *b {
		t.Fatal("not deterministic")
	}
}

func TestDeriveKey_DifferentContextDiverges(t *testing.T) {
	a, _ := DeriveKey("secret", "ctx-a")
	b, _ := DeriveKey("secret", "ctx-b")
	if *a == *b {
		t.Fatal("different context produced same key")
	}
}
```

- [ ] **Step 3: 跑测试**

```bash
cd "E:/github.com/p2punch"
go test ./internal/crypto/ -run TestDeriveKey -v
```

预期：3 个 PASS。

### Task 2.2: internal/crypto/ecdhe.go（ECDHE P-256 + HKDF SharedKey）

**Files:**
- Create: `internal/crypto/ecdhe.go` + `internal/crypto/ecdhe_test.go`

- [ ] **Step 1: 写 ecdhe.go**

```go
package crypto

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
)

// ECDHEKey is a P-256 ephemeral keypair for ECDH key agreement.
type ECDHEKey struct {
	priv *ecdh.PrivateKey
}

// GenerateECDHEKey generates a new P-256 keypair.
func GenerateECDHEKey() (*ECDHEKey, error) {
	curve := ecdh.P256()
	priv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("crypto: ecdhe generate: %w", err)
	}
	return &ECDHEKey{priv: priv}, nil
}

// PublicKeyBytes returns the uncompressed P-256 public key (65 bytes: 0x04 || X || Y).
func (k *ECDHEKey) PublicKeyBytes() []byte {
	return k.priv.PublicKey().Bytes()
}

// FromPublicKeyBytes parses a peer's uncompressed P-256 public key.
func FromPublicKeyBytes(b []byte) (*ecdh.PublicKey, error) {
	curve := ecdh.P256()
	return curve.NewPublicKey(b)
}

// DeriveSharedKey performs ECDH with the peer's public key, then HKDF-SHA256
// to produce a 32-byte session key. This is the PFS transport key.
func (k *ECDHEKey) DeriveSharedKey(peerPub *ecdh.PublicKey) (*[KeyLen]byte, error) {
	shared, err := k.priv.ECDH(peerPub)
	if err != nil {
		return nil, fmt.Errorf("crypto: ecdh: %w", err)
	}
	// HKDF over the raw shared secret → 32-byte key.
	return DeriveKey(string(shared), "ecdhe-p256-v1")
}
```

> 注：gonc 用 `crypto/ecdsa` + `elliptic ScalarMult` + 裸 `sha256`。p2punch 用 Go 1.20+ 的 `crypto/ecdh`（更安全、API 更干净），HKDF 增强派生。两端都用本实现，一致即可。

- [ ] **Step 2: 写 ecdhe_test.go（双方独立计算结果一致 = ECDHE 正确性核心）**

```go
package crypto

import (
	"testing"
)

func TestECDHE_BothSidesAgree(t *testing.T) {
	alice, err := GenerateECDHEKey()
	if err != nil {
		t.Fatal(err)
	}
	bob, err := GenerateECDHEKey()
	if err != nil {
		t.Fatal(err)
	}
	alicePub, err := FromPublicKeyBytes(alice.PublicKeyBytes())
	if err != nil {
		t.Fatal(err)
	}
	bobPub, err := FromPublicKeyBytes(bob.PublicKeyBytes())
	if err != nil {
		t.Fatal(err)
	}
	aliceShared, err := alice.DeriveSharedKey(bobPub)
	if err != nil {
		t.Fatal(err)
	}
	bobShared, err := bob.DeriveSharedKey(alicePub)
	if err != nil {
		t.Fatal(err)
	}
	if *aliceShared != *bobShared {
		t.Fatal("ECDHE: alice and bob derived different shared keys")
	}
}

func TestECDHE_DifferentKeypairsDiverge(t *testing.T) {
	a1, _ := GenerateECDHEKey()
	a2, _ := GenerateECDHEKey()
	bob, _ := GenerateECDHEKey()
	bobPub, _ := FromPublicKeyBytes(bob.PublicKeyBytes())
	s1, _ := a1.DeriveSharedKey(bobPub)
	s2, _ := a2.DeriveSharedKey(bobPub)
	if *s1 == *s2 {
		t.Fatal("different alice keypairs produced same shared key")
	}
}

func TestECDHE_PublicKeyFormat(t *testing.T) {
	k, _ := GenerateECDHEKey()
	pub := k.PublicKeyBytes()
	if len(pub) != 65 {
		t.Errorf("pub key len %d, want 65 (uncompressed P-256)", len(pub))
	}
	if pub[0] != 0x04 {
		t.Errorf("first byte 0x%02x, want 0x04 (uncompressed)", pub[0])
	}
}
```

- [ ] **Step 3: 跑测试**

```bash
cd "E:/github.com/p2punch"
go test ./internal/crypto/ -run TestECDHE -v
```

预期：3 个 PASS。

### Task 2.3: internal/crypto/conn.go（AES-256-GCM 包装 net.Conn）

**Files:**
- Create: `internal/crypto/conn.go` + `internal/crypto/conn_test.go`

- [ ] **Step 1: 写 conn.go**（参考 nattraversal `internal/crypto/conn.go`，帧格式 `[4B len][12B nonce][ciphertext+16B tag]`）

```go
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	cryptoRand "crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// MaxPayloadSize caps a single encrypted frame's plaintext to 1 MiB.
const MaxPayloadSize = 1 << 20

// NewEncryptedConn wraps conn with AES-256-GCM using key.
// Wire format per Write: [4B len BE uint32][12B nonce][16B GCM tag || ciphertext].
// Satisfies net.Conn.
func NewEncryptedConn(conn net.Conn, key *[KeyLen]byte) (net.Conn, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("crypto: aes: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("crypto: gcm: %w", err)
	}
	return &encryptedConn{conn: conn, aead: aead}, nil
}

type encryptedConn struct {
	conn     net.Conn
	aead     cipher.AEAD
	rdMu     sync.Mutex
	wrMu     sync.Mutex
	plainBuf []byte
}

func (e *encryptedConn) Read(b []byte) (int, error) {
	e.rdMu.Lock()
	defer e.rdMu.Unlock()

	if len(e.plainBuf) > 0 {
		n := copy(b, e.plainBuf)
		e.plainBuf = e.plainBuf[n:]
		return n, nil
	}

	var lenBuf [4]byte
	if _, err := io.ReadFull(e.conn, lenBuf[:]); err != nil {
		return 0, err
	}
	payloadLen := binary.BigEndian.Uint32(lenBuf[:])
	if payloadLen < 28 || payloadLen > MaxPayloadSize+28 {
		return 0, fmt.Errorf("crypto: bad payload length %d", payloadLen)
	}
	frame := make([]byte, payloadLen)
	if _, err := io.ReadFull(e.conn, frame); err != nil {
		return 0, err
	}
	nonce := frame[:12]
	ciphertext := frame[12:]
	plaintext, err := e.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return 0, fmt.Errorf("crypto: decrypt: %w", err)
	}
	e.plainBuf = plaintext
	n := copy(b, e.plainBuf)
	e.plainBuf = e.plainBuf[n:]
	return n, nil
}

func (e *encryptedConn) Write(b []byte) (int, error) {
	e.wrMu.Lock()
	defer e.wrMu.Unlock()

	nonce := make([]byte, 12)
	if _, err := cryptoRand.Read(nonce); err != nil {
		return 0, fmt.Errorf("crypto: random: %w", err)
	}
	ciphertext := e.aead.Seal(nil, nonce, b, nil)
	payloadLen := uint32(12 + len(ciphertext))
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], payloadLen)

	wire := make([]byte, 0, 4+12+len(ciphertext))
	wire = append(wire, hdr[:]...)
	wire = append(wire, nonce...)
	wire = append(wire, ciphertext...)
	if _, err := e.conn.Write(wire); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (e *encryptedConn) Close() error              { return e.conn.Close() }
func (e *encryptedConn) LocalAddr() net.Addr       { return e.conn.LocalAddr() }
func (e *encryptedConn) RemoteAddr() net.Addr      { return e.conn.RemoteAddr() }
func (e *encryptedConn) SetDeadline(t time.Time) error      { return e.conn.SetDeadline(t) }
func (e *encryptedConn) SetReadDeadline(t time.Time) error  { return e.conn.SetReadDeadline(t) }
func (e *encryptedConn) SetWriteDeadline(t time.Time) error { return e.conn.SetWriteDeadline(t) }
```

- [ ] **Step 2: 写 conn_test.go（loopback 往返 + 加密后字节变化）**

```go
package crypto

import (
	"bytes"
	"io"
	"net"
	"testing"
)

func TestEncryptedConn_RoundTrip(t *testing.T) {
	key, _ := DeriveKey("pw", "test")
	a, b := net.Pipe()
	ecA, err := NewEncryptedConn(a, key)
	if err != nil {
		t.Fatal(err)
	}
	ecB, err := NewEncryptedConn(b, key)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("hello p2punch over AES-256-GCM")
	go func() { _, _ = ecA.Write(msg) }()

	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(ecB, buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, msg) {
		t.Fatalf("got %q want %q", buf, msg)
	}
}

func TestEncryptedConn_LargePayload(t *testing.T) {
	key, _ := DeriveKey("pw", "test")
	a, b := net.Pipe()
	ecA, _ := NewEncryptedConn(a, key)
	ecB, _ := NewEncryptedConn(b, key)
	msg := make([]byte, 100000)
	for i := range msg {
		msg[i] = byte(i)
	}
	go func() { _, _ = ecA.Write(msg) }()
	got, err := io.ReadAll(io.LimitReader(ecB, int64(len(msg))))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatal("large payload mismatch")
	}
}

func TestEncryptedConn_WireDiffersFromPlaintext(t *testing.T) {
	key, _ := DeriveKey("pw", "test")
	a, b := net.Pipe()
	ecA, _ := NewEncryptedConn(a, key)
	msg := []byte("plaintext-secret")
	go func() { _, _ = ecA.Write(msg) }()
	wire, _ := io.ReadAll(io.LimitReader(b, 64))
	if bytes.Contains(wire, msg) {
		t.Fatal("plaintext leaked onto wire")
	}
}
```

- [ ] **Step 3: 跑测试**

```bash
cd "E:/github.com/p2punch"
go test ./internal/crypto/ -v
```

预期：crypto 全部测试绿（rand + key + ecdhe + conn）。

- [ ] **Step 4: 提交 crypto 包**

```bash
cd "E:/github.com/p2punch"
git add internal/crypto/
git commit -m "feat(crypto): ECDHE P-256 + HKDF + AES-256-GCM 通道加密"
```

### Task 2.4: internal/tunnel/ 移植（从 nattraversal）

**Files:**
- Create: `internal/tunnel/{protocol,tunnel,tcp,udp}.go` + `tunnel_test.go`（从 `E:\tmp\nattraversal\internal\tunnel\` 拷贝）

- [ ] **Step 1: 拷贝 tunnel 包**

```bash
mkdir -p "E:/github.com/p2punch/internal/tunnel"
cp "E:/tmp/nattraversal/internal/tunnel/"*.go "E:/github.com/p2punch/internal/tunnel/"
```

- [ ] **Step 2: 确认无 nattraversal 内部依赖**

```bash
grep -rn "nattraversal/" "E:/github.com/p2punch/internal/tunnel/"
```

预期：空（tunnel 只依赖 `quic-go` + 标准库）。

- [ ] **Step 3: go mod 加 quic-go + 跑 test**

```bash
cd "E:/github.com/p2punch"
go get github.com/quic-go/quic-go@latest
go test ./internal/tunnel/ -v
```

预期：移植的 tunnel_test 绿。

### Task 2.5: internal/transport/config.go 移植（QUIC/TCP 调优）

**Files:**
- Create: `internal/transport/config.go`（从 `E:\tmp\nattraversal\internal\transport\config.go` 拷贝）

- [ ] **Step 1: 拷贝**

```bash
mkdir -p "E:/github.com/p2punch/internal/transport"
cp "E:/tmp/nattraversal/internal/transport/config.go" "E:/github.com/p2punch/internal/transport/"
```

- [ ] **Step 2: 确认无 nattraversal 依赖 + 编译**

```bash
grep -rn "nattraversal/" "E:/github.com/p2punch/internal/transport/"
cd "E:/github.com/p2punch"
go build ./internal/transport/
```

预期：空依赖 + 编译通过。注意保留 `InitialStreamReceiveWindow: 20MB` 等调优参数（设计文档 §10 不变量 2）。

### Task 2.6: internal/session/session.go（接口 + Option + NewSession）

**Files:**
- Create: `internal/session/session.go`

- [ ] **Step 1: 写 session.go**（接口沿用 nattraversal engine.Session，去掉 UDP transport——p2punch 打洞后必升 QUIC 或保 TCP，无裸 UDP session）

```go
// Package session is the unified application-layer API over an established
// P2P connection. Two transports implement this interface:
//   - QUIC: full capability (text, file, speedtest, tcp+udp tunnels)
//   - TCP:  full capability except udp tunnels
package session

import (
	"context"
	"errors"
	"sync"

	"p2punch/internal/crypto"
	"p2punch/internal/tunnel"
)

// Session is the unified application-layer API over an established P2P conn.
type Session interface {
	Transport() string // "quic" | "tcp"
	SendText(text string) error
	OnMessage(cb func(text string))
	SendFile(path string) (FileTransferResult, error)
	OnFileReceived(cb func(r FileTransferResult))
	RunSpeedtest(sizeMB int) (SpeedtestResult, error)
	OnSpeedtestReceived(cb func(r SpeedtestResult))
	CreateTunnel(p tunnel.Params) (TunnelInfo, error)
	CloseTunnel(id uint32) error
	ListTunnels() []TunnelInfo
	Run(ctx context.Context) error
	Close() error
	Done() <-chan struct{}
}

var (
	ErrUnsupported   = errors.New("session: operation not supported on this transport")
	ErrSessionClosed = errors.New("session: closed")
)

// TunnelInfo is the transport-agnostic summary of an active tunnel.
type TunnelInfo = tunnel.Tunnel // alias; fields: ID, Params, Stats

// Option configures a Session.
type Option func(*sessionOpts)

type sessionOpts struct {
	cb  callbacks
	key *[crypto.KeyLen]byte
}

type callbacks struct {
	mu              sync.RWMutex
	onMessage       func(string)
	onFileReceived  func(FileTransferResult)
	onSpeedtestRecv func(SpeedtestResult)
}

func (c *callbacks) fireMessage(t string) {
	c.mu.RLock(); cb := c.onMessage; c.mu.RUnlock()
	if cb != nil { cb(t) }
}
func (c *callbacks) fireFile(r FileTransferResult) {
	c.mu.RLock(); cb := c.onFileReceived; c.mu.RUnlock()
	if cb != nil { cb(r) }
}
func (c *callbacks) fireSpeedtest(r SpeedtestResult) {
	c.mu.RLock(); cb := c.onSpeedtestRecv; c.mu.RUnlock()
	if cb != nil { cb(r) }
}

func WithOnMessage(cb func(string)) Option                  { return func(o *sessionOpts) { o.cb.onMessage = cb } }
func WithOnFileReceived(cb func(FileTransferResult)) Option { return func(o *sessionOpts) { o.cb.onFileReceived = cb } }
func WithOnSpeedtestReceived(cb func(SpeedtestResult)) Option {
	return func(o *sessionOpts) { o.cb.onSpeedtestRecv = cb }
}

// WithEncryptionKey sets the AES-256-GCM key for the TCP transport.
// (QUIC transport uses TLS 1.3; this key applies when wrapping a raw TCP conn.)
func WithEncryptionKey(key *[crypto.KeyLen]byte) Option {
	return func(o *sessionOpts) { o.key = key }
}

// NewSession wraps an established P2P conn into a Session.
//   transport "quic": conn is a *net.UDPConn over which QUIC is layered.
//   transport "tcp":  conn is a *net.TCPConn (will be wrapped with AES-GCM if key set).
func NewSession(ctx context.Context, conn interface{}, sharedKey *[crypto.KeyLen]byte, transport string, isServer bool, opts ...Option) (Session, error) {
	o := &sessionOpts{}
	for _, opt := range opts { opt(o) }
	switch transport {
	case "quic":
		return newQUICSession(ctx, conn, sharedKey, isServer, o)
	case "tcp":
		return newTCPSession(conn, sharedKey, isServer, o)
	}
	return nil, ErrUnsupported
}
```

> `conn interface{}` 在 quic/tcp 实现里类型断言为 `*net.UDPConn` / `net.Conn`。`FileTransferResult`/`SpeedtestResult` 在 Task 2.7 定义。

### Task 2.7: internal/session/ 协议常量与 result 类型（heartbeat/speedtest/filetransfer）

**Files:**
- Create: `internal/session/protocol.go`

- [ ] **Step 1: 写 protocol.go**（常量与 result 类型，从 nattraversal engine 对应文件提取）

```go
package session

import "time"

// Wire protocol constants over the main control stream.
const (
	PrefixHeartbeat = "HB:"   // HB:<random> keepalive
	PrefixMessage   = "MSG:"  // MSG:<text> user text
	FileMagic       = "FILE"  // 4B magic prefix on file transfer streams
)

// SpeedtestResult is the outcome of a bandwidth test.
type SpeedtestResult struct {
	Bytes    int64         `json:"bytes"`
	Elapsed  time.Duration `json:"elapsed"`
	Mbps     float64       `json:"mbps"`
	Direction string       `json:"direction"` // "send" | "recv"
}

// FileTransferResult is the outcome of a file transfer.
type FileTransferResult struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Elapsed time.Duration `json:"elapsed"`
	Mbps   float64 `json:"mbps"`
	Sender bool   `json:"sender"` // true = this side sent
}
```

> 完整 speedtest/filetransfer 协议逻辑（512KB 块、单向 stream 等）从 nattraversal `internal/engine/speedtest.go` `filetransfer.go` `tcp_file.go` `tcp_mux.go` 移植，适配到 session 包（去掉对 engine 包其他符号的依赖）。这些是成熟代码，移植后跑 loopback test 验证。

### Task 2.8: internal/session/tcp.go（TCP Session）

**Files:**
- Create: `internal/session/tcp.go`（参考 nattraversal `engine/session_tcp.go`）

- [ ] **Step 1: 移植 TCP session 实现**

从 `E:\tmp\nattraversal\internal\engine\session_tcp.go` + `tcp_mux.go` + `tcp_file.go` + `heartbeat_tcp.go` 移植，合并到 `internal/session/tcp.go`。关键改动：
- `package engine` → `package session`
- 入口改为 `newTCPSession(conn net.Conn, key *[crypto.KeyLen]byte, isServer bool, opts *sessionOpts) (*tcpSession, error)`
- 若 `key != nil`，用 `crypto.NewEncryptedConn(conn, key)` 包装
- 心跳/消息/文件/测速逻辑沿用（HB:/MSG:/FILE 协议 + tcp_mux 帧复用）
- `CreateTunnel` 对 `udp` protocol 返回 `ErrUnsupported`（TCP transport 无 UDP 隧道）

- [ ] **Step 2: loopback test（SendText 往返）**

```go
// internal/session/tcp_test.go
package session

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"p2punch/internal/crypto"
)

func TestTCPSession_SendTextRoundTrip(t *testing.T) {
	key, _ := crypto.DeriveKey("pw", "test")
	a, b := net.Pipe()

	var got string
	var wg sync.WaitGroup
	wg.Add(1)

	srv, err := newTCPSession(a, key, true, &sessionOpts{cb: callbacks{onMessage: func(s string) {
		got = s; wg.Done()
	}}})
	if err != nil { t.Fatal(err) }
	go srv.Run(context.Background())

	cli, err := newTCPSession(b, key, false, &sessionOpts{})
	if err != nil { t.Fatal(err) }
	go cli.Run(context.Background())

	time.Sleep(100 * time.Millisecond) // let heartbeat streams settle
	if err := cli.SendText("hello"); err != nil {
		t.Fatal(err)
	}
	if !wait(&wg, 2*time.Second) {
		t.Fatal("timeout waiting for message")
	}
	if got != "hello" {
		t.Fatalf("got %q", got)
	}
	_ = cli.Close(); _ = srv.Close()
}

func wait(wg *sync.WaitGroup, d time.Duration) bool {
	c := make(chan struct{})
	go func() { wg.Wait(); close(c) }()
	select {
	case <-c: return true
	case <-time.After(d): return false
	}
}
```

- [ ] **Step 3: 跑 test**

```bash
cd "E:/github.com/p2punch"
go test ./internal/session/ -run TestTCPSession -v
```

预期：PASS。（若 heartbeat 帧复用实现细节导致 test 时序问题，调整 settle 时间或用同步通道替代 sleep。）

### Task 2.9: internal/session/quic.go（QUIC Session）

**Files:**
- Create: `internal/session/quic.go`（参考 nattraversal `engine/session_quic.go`）

- [ ] **Step 1: 移植 QUIC session**

从 `E:\tmp\nattraversal\internal\engine\session_quic.go` + `speedtest.go` + `filetransfer.go` + `heartbeat.go` 移植到 `internal/session/quic.go`。关键改动：
- `package engine` → `package session`
- 入口 `newQUICSession(ctx, udpConn, key, isServer, opts)`：用 `quic.Transport{Conn: udpConn}`（设计文档不变量：用 `quic.Transport` 而非旧 `quic.Listen` API）+ `transport/config.go` 的调优参数
- `isServer` 决定 Listen/Accept vs Dial
- ECDHE SharedKey 用于 TLS 自签证书 pinning（Task 3.2 集成；此处先用 sharedKey 派生证书或 PSK）
- 主 stream 承载 HB:/MSG:，独立 stream 承载 speedtest/filetransfer/tunnel

- [ ] **Step 2: loopback test（QUIC SendText 往返）**

写 `quic_test.go`：用两个本地 UDP conn 模拟打洞后的 socket，server Listen / client Dial，验证 SendText 往返 + SendFile 往返。参考 nattraversal 是否有现成 quic test 可移植。

```bash
grep -rln "func Test.*QUIC\|func Test.*Session" "E:/tmp/nattraversal/internal/engine/"
```

有则移植适配，无则按 tcp_test 模式新写。

- [ ] **Step 3: 跑 test**

```bash
cd "E:/github.com/p2punch"
go test ./internal/session/ -v
```

预期：tcp + quic session test 全绿。

- [ ] **Step 4: 提交阶段 2**

```bash
cd "E:/github.com/p2punch"
git add -A
git commit -m "feat(session,tunnel,transport): 统一会话层 + 隧道 + QUIC/TCP 调优"
```

**阶段 2 检查点：** `internal/crypto`（ECDHE+HKDF+AES-GCM 全测试绿）、`internal/tunnel`（移植 test 绿）、`internal/transport`（编译通过）、`internal/session`（TCP+QUIC loopback 往返绿）。打洞产出 conn + SharedKey 后，能包成全功能 Session。

---

## 阶段 3: 模式链编排（engine 调 easyp2p）

### Task 3.1: internal/engine/dep.go（Deps/Outcome/ParseModes/Registry）

**Files:**
- Create: `internal/engine/dep.go`

- [ ] **Step 1: 写 dep.go**（参考 nattraversal engine/dep.go，4 模式）

```go
// Package engine orchestrates p2punch's connection modes. Each mode calls
// into internal/easyp2p to punch a hole, then hands the resulting conn +
// ECDHE SharedKey to internal/session.
package engine

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"p2punch/internal/crypto"
)

const (
	HeartbeatFreq    = 10 * time.Second
	ReadTimeout      = 35 * time.Second
	RetryDelay       = 15 * time.Second
)

// DefaultModes is the try-order when -modes is omitted.
//   lan    — same-subnet multicast (<200ms)
//   v6     — IPv6 direct (no NAT) → QUIC
//   v4-udp — IPv4 UDP hole punch (NAT-aware) → QUIC
//   v4-tcp — IPv4 TCP hole punch (birthday paradox)
var DefaultModes = []string{"lan", "v6", "v4-udp", "v4-tcp"}

var AllModes = map[string]bool{"lan": true, "v6": true, "v4-udp": true, "v4-tcp": true}

// Deps holds mode-function dependencies.
type Deps struct {
	Room        string              // PSK for MQTT signaling + ECDHE context
	Modes       []string            // parsed mode chain
	STUNServers []string            // custom STUN list (empty = defaults)
	MQTTBrokers []string            // custom MQTT broker list (empty = defaults)
	ListenPort  int                 // 0 = random
	Verbose     bool
	SharedKey   *[crypto.KeyLen]byte // out: ECDHE-derived session key (set by mode)
}

// Outcome is what a successful mode produces.
type Outcome struct {
	Conn       net.Conn    // raw punched conn (UDP or TCP)
	UDPConn    *net.UDPConn // held for QUIC lifecycle (UDP modes); nil for TCP
	Transport  string      // "quic" | "tcp"
	IsServer   bool        // QUIC role
	Local, Remote net.Addr
}

// ModeFunc establishes a P2P connection using one strategy.
type ModeFunc func(ctx context.Context, deps Deps) (*Outcome, error)

// Registry maps mode names to implementations.
var Registry = map[string]ModeFunc{
	"lan":    ModeLAN,
	"v6":     ModeV6,
	"v4-udp": ModeV4UDP,
	"v4-tcp": ModeV4TCP,
}

// ParseModes parses the -modes flag.
//   ""                → DefaultModes
//   "lan"             → [lan]
//   "lan,v4-udp"      → [lan v4-udp]
func ParseModes(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultModes, nil
	}
	parts := strings.Split(s, ",")
	var modes []string
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" { continue }
		if !AllModes[p] {
			return nil, fmt.Errorf("unknown mode %q (valid: lan, v6, v4-udp, v4-tcp)", p)
		}
		if seen[p] { return nil, fmt.Errorf("duplicate mode %q", p) }
		seen[p] = true
		modes = append(modes, p)
	}
	if len(modes) == 0 { return DefaultModes, nil }
	return modes, nil
}
```

- [ ] **Step 2: 写 dep_test.go（ParseModes 分支）**

```go
package engine

import "testing"

func TestParseModes_Default(t *testing.T) {
	got, err := ParseModes("")
	if err != nil { t.Fatal(err) }
	if len(got) != 4 || got[0] != "lan" {
		t.Fatalf("default chain wrong: %v", got)
	}
}

func TestParseModes_Explicit(t *testing.T) {
	got, _ := ParseModes("lan,v4-udp")
	if len(got) != 2 || got[0] != "lan" || got[1] != "v4-udp" {
		t.Fatalf("got %v", got)
	}
}

func TestParseModes_Unknown(t *testing.T) {
	if _, err := ParseModes("v4-relay"); err == nil {
		t.Fatal("expected error for v4-relay (no relay in p2punch)")
	}
}

func TestParseModes_Duplicate(t *testing.T) {
	if _, err := ParseModes("lan,lan"); err == nil {
		t.Fatal("expected error for duplicate")
	}
}
```

- [ ] **Step 3: 跑 test**

```bash
cd "E:/github.com/p2punch"
go test ./internal/engine/ -run TestParseModes -v
```

预期：4 个 PASS（注意 `v4-relay` 应报错——p2punch 无 relay）。

### Task 3.2: ECDHE 集成（easyp2p exchange 接 crypto）

gonc easyp2p 内部已做 ECDHE（p2p.go:415-459，用 ecdsa+elliptic）。fork 后这段逻辑保留在 easyp2p 内。p2punch 的 `internal/crypto/ecdhe.go` 是给 session 层（QUIC pinning）用的。需确认两者衔接：

**Files:**
- Modify: `internal/easyp2p/p2p.go` 的 `P2PConnInfo` 结构（确认导出 SharedKey）
- Create: `internal/engine/ecdhe_bridge.go`（若 gonc ECDHE 与 session 期望的 key 格式不同，做桥接）

- [ ] **Step 1: 确认 gonc P2PConnInfo 导出 SharedKey**

```bash
grep -n "SharedKey\|type P2PConnInfo" "E:/github.com/p2punch/internal/easyp2p/p2p.go"
```

确认 `P2PConnInfo` 有导出的 `SharedKey [32]byte`（或 `[]byte`）。若 gonc 用 `sha256` 派生（裸），p2punch 直接用此作 session key（不再 HKDF，避免双重派生）；或在此处加一次 HKDF 统一格式。

- [ ] **Step 2: 决定 SharedKey 用法（开放问题 §14.4）**

记录决策：
- **方案 A（推荐）**：gonc ECDHE SharedKey 直接作 session 的 `WithEncryptionKey`（TCP 模式 AES-GCM）+ QUIC TLS PSK。
- **方案 B**：再过一次 HKDF 域分离。

在 `internal/engine/ecdhe_bridge.go` 写一个 `normalizeSharedKey(goncKey []byte) *[32]byte`，方案 A 直传，方案 B 调 `crypto.DeriveKey`。本步选 A（YAGNI）：

```go
package engine

import "p2punch/internal/crypto"

// normalizeSharedKey converts the easyp2p ECDHE shared secret into the
// 32-byte session key. gonc already SHA-256's the ECDH result to 32 bytes,
// so we pass it through directly (no double-derivation).
func normalizeSharedKey(raw []byte) *[crypto.KeyLen]byte {
	var k [crypto.KeyLen]byte
	copy(k[:], raw) // gonc SharedKey is already 32 bytes (sha256 output)
	return &k
}
```

### Task 3.3–3.6: 4 个 mode 实现

每个 mode 调 `easyp2p.Easy_P2P_MP`（或 LAN 专用 `Easy_P2P_LAN`），传入对应 network，产出 `*P2PConnInfo`，转成 `*Outcome`。

**Files:**
- Create: `internal/engine/mode_lan.go`、`mode_v6.go`、`mode_v4_udp.go`、`mode_v4_tcp.go`

- [ ] **Step 1: 写 mode_v4_udp.go（最核心，其他类推）**

```go
package engine

import (
	"context"
	"fmt"

	"p2punch/internal/easyp2p"
)

// ModeV4UDP: IPv4 UDP hole punch (NAT-aware, low-TTL, birthday paradox) → QUIC.
func ModeV4UDP(ctx context.Context, deps Deps) (*Outcome, error) {
	info, err := easyp2p.Easy_P2P_MP(ctx, easyp2p.Opts{
		Network:      "udp4",
		SessionUID:   deps.Room, // PSK
		STUNServers:  deps.STUNServers,
		MQTTBrokers:  deps.MQTTBrokers,
		ListenPort:   deps.ListenPort,
	})
	if err != nil {
		return nil, fmt.Errorf("v4-udp punch: %w", err)
	}
	shared := normalizeSharedKey(info.SharedKey[:])
	deps.SharedKey = shared
	return &Outcome{
		Conn:      info.Conn,
		UDPConn:   info.UDPConn, // held for QUIC transport lifecycle
		Transport: "quic",
		IsServer:  info.IsServer,
		Local:     info.Local,
		Remote:    info.Remote,
	}, nil
}
```

> **关键**：`easyp2p.Opts` 与 `Easy_P2P_MP` 的精确签名以 fork 后的 gonc 代码为准。Step 1 前先 `grep -n "func Easy_P2P_MP\|type.*Opts\|type P2PConnInfo" internal/easyp2p/p2p.go` 看真实签名再适配（gonc 原签名是 `Easy_P2P_MP(ctx, network, bind, sessionUid, multipath, relayConn, log, signal)`，p2punch 可包一个 `Opts` 结构体适配层，或直接按原签名调）。**优先按 gonc 原签名直接调**，少加抽象层（YAGNI）。

- [ ] **Step 2: 写 mode_v6.go**（Network: `"udp6"` 或 `"tcp6"`，transport quic）

- [ ] **Step 3: 写 mode_v4_tcp.go**（Network: `"tcp4"`，transport **tcp**，UDPConn=nil）

- [ ] **Step 4: 写 mode_lan.go**（调 `easyp2p.Easy_P2P_LAN`，transport 视 LAN 返回的 conn 类型定 quic/tcp）

```bash
grep -n "func Easy_P2P_LAN" "E:/github.com/p2punch/internal/easyp2p/lan.go"
```

按真实签名适配。

- [ ] **Step 5: 编译**

```bash
cd "E:/github.com/p2punch"
go build ./internal/engine/
```

### Task 3.7: engine 集成 test（loopback）

真打洞需两端 + 外网 MQTT/STUN，CI 内难测。写**契约 test**：mock `easyp2p.Easy_P2P_MP` 返回一个 loopback conn + 假 SharedKey，验证 mode 函数正确转成 Outcome 并能 NewSession。

**Files:**
- Create: `internal/engine/mode_test.go`

- [ ] **Step 1: 写契约 test（可选，若 easyp2p 支持 mock 注入）**

若 easyp2p 的 `Easy_P2P_MP` 通过包级变量可替换（如 `var punchFn = ...`），写 test 替换为返回 `net.Pipe()` 的 mock，断言 Outcome 字段。否则跳过单测，依赖阶段 5 端到端验证。

- [ ] **Step 2: 提交阶段 3**

```bash
cd "E:/github.com/p2punch"
git add -A
git commit -m "feat(engine): 4 模式编排(lan/v6/v4-udp/v4-tcp)调 easyp2p + ECDHE 桥接"
```

**阶段 3 检查点：** `ParseModes` 测试绿（含 v4-relay 拒绝）；4 个 mode 编译通过；`Easy_P2P_MP` 签名适配正确（以 fork 后 gonc 真实签名为准）。desktop 可通过 `engine.Registry` + `session.NewSession` 串起完整连接。

---

## 阶段 4: desktop 移植（wails + Svelte）

### Task 4.1: wails 项目脚手架

**Files:**
- Create: `cmd/desktop/main.go`、`cmd/desktop/embed.go`、`cmd/desktop/wails.json`、`cmd/desktop/frontend/` 骨架

- [ ] **Step 1: 用 wails init 生成骨架，再合并 nattraversal desktop**

```bash
cd "E:/github.com/p2punch"
mkdir -p cmd/desktop
cd cmd/desktop
wails init -n p2punch-desktop -t svelte .  # 生成 wails.json + frontend + main.go 骨架
```

> 若 `wails init` 不支持当前目录，在临时目录生成后把 `wails.json`/`frontend/`/`main.go` 模板拷入 `cmd/desktop/`，删除临时目录。

- [ ] **Step 2: wails.json 改名**

`cmd/desktop/wails.json` 的 `"name"` 改为 `p2punch`，`"outputfilename"` 改为 `p2punch-desktop`。

### Task 4.2: 移植 Go 后端（除 connection.go/app.go）

**Files:**
- Create: `cmd/desktop/{icon,tray_windows,tray_other,launcher,statemachine,events,config}.go`（从 nattraversal 移植）

- [ ] **Step 1: 拷贝这些文件**

```bash
cd "E:/github.com/p2punch/cmd/desktop"
for f in icon.go tray_windows.go tray_other.go launcher.go statemachine.go events.go config.go; do
  cp "E:/tmp/nattraversal/cmd/desktop/$f" .
done
```

- [ ] **Step 2: config.go 增改**

改 `Config` 结构：移除 `Signal`/`PublicAddr` 字段（p2punch 无 signal server），新增 `MQTTBrokers []string`、`STUN string`（自定义列表）。`ConnectOpts` 同步。`configPath()` 目录改为 `p2punch`。

- [ ] **Step 3: events.go 增事件**

新增事件：NAT 类型、打洞策略、连接路径（lan/v6/v4-udp/v4-tcp）。`Status` 结构加 `NATType string`、`Strategy string`、`Path string` 字段。

- [ ] **Step 4: 移植对应 test**

```bash
cp "E:/tmp/nattraversal/cmd/desktop/statemachine_test.go" .
cp "E:/tmp/nattraversal/cmd/desktop/config_test.go" .
cp "E:/tmp/nattraversal/cmd/desktop/launcher_test.go" .
```

适配字段变化（config_test 里的旧字段断言改新字段）。

### Task 4.3: 重写 connection.go（调 engine + session）

**Files:**
- Create: `cmd/desktop/connection.go`（**重写**，非移植）

- [ ] **Step 1: 重写 connection.go**

核心循环（参考 nattraversal cmd/desktop/connection.go 的 runConnection 结构，但内部调 engine.Registry + session.NewSession）：

```go
package main

import (
	"context"
	"log"

	"p2punch/internal/engine"
	"p2punch/internal/session"
)

// runConnection tries each mode in deps.Modes; first success → session.
func (a *App) runConnection(opts ConnectOpts, modes []string, loopID uint64) {
	deps := engine.Deps{
		Room:        opts.Room,
		Modes:       modes,
		STUNServers: parseList(opts.STUN),
		MQTTBrokers: parseList(opts.MQTTBrokers),
		ListenPort:  opts.ListenPort,
		Verbose:     true,
	}
	for _, mode := range modes {
		if a.isStopping(loopID) { return }
		fn, ok := engine.Registry[mode]
		if !ok { continue }
		a.emitModeAttempt(mode)

		ctx, cancel := context.WithCancel(a.ctx)
		out, err := fn(ctx, deps)
		if err != nil {
			log.Printf("[mode %s] failed: %v", mode, err)
			cancel()
			a.emitModeFailed(mode, err)
			continue
		}
		// success → wrap session
		sess, err := session.NewSession(ctx, out.Conn, deps.SharedKey, out.Transport, out.IsServer)
		if err != nil {
			log.Printf("[mode %s] session: %v", mode, err)
			cancel()
			continue
		}
		a.onConnected(mode, out, sess, cancel, loopID)
		sess.Run(ctx) // blocks until disconnect / conn break
		a.onDisconnected(loopID)
		return
	}
	a.emitAllModesFailed()
}
```

> `parseList`、`isStopping`、`emitModeAttempt/Failed`、`onConnected/Disconnected`、`emitAllModesFailed` 是辅助方法/事件，参考 nattraversal cmd/desktop/connection.go + events.go 实现。重连循环、loopID 竞争防护沿用 nattraversal 的成熟设计。

### Task 4.4: app.go（Session 类型适配）

**Files:**
- Create: `cmd/desktop/app.go`（从 nattraversal 移植，改 Session 类型）

- [ ] **Step 1: 拷贝 app.go**

```bash
cp "E:/tmp/nattraversal/cmd/desktop/app.go" "E:/github.com/p2punch/cmd/desktop/"
```

- [ ] **Step 2: 全局替换 Session 类型**

```bash
cd "E:/github.com/p2punch/cmd/desktop"
sed -i 's|"nattraversal/internal/engine"|"p2punch/internal/engine"|g' app.go connection.go
sed -i 's|"nattraversal/internal/tunnel"|"p2punch/internal/tunnel"|g' app.go
# Session 类型: engine.Session → session.Session; engine.FileTransferResult → session.FileTransferResult 等
sed -i 's|engine\.Session|session.Session|g' app.go
sed -i 's|engine\.FileTransferResult|session.FileTransferResult|g' app.go
sed -i 's|engine\.SpeedtestResult|session.SpeedtestResult|g' app.go
sed -i 's|engine\.TunnelInfo|session.TunnelInfo|g' app.go
# 加 session import
sed -i 's|"p2punch/internal/engine"|"p2punch/internal/engine"\n\t"p2punch/internal/session"|' app.go
```

- [ ] **Step 3: app.go 的 app_test.go 适配**

```bash
cp "E:/tmp/nattraversal/cmd/desktop/app_test.go" .
# 同样替换 engine.Session → session.Session 等
```

### Task 4.5: 移植 frontend Svelte + ConnectTab 改造

**Files:**
- Create: `cmd/desktop/frontend/src/**`（从 nattraversal 移植）

- [ ] **Step 1: 拷贝 frontend**

```bash
cp -r "E:/tmp/nattraversal/cmd/desktop/frontend/src" "E:/github.com/p2punch/cmd/desktop/frontend/"
cp "E:/tmp/nattraversal/cmd/desktop/frontend/"*.{json,js,ts,html} "E:/github.com/p2punch/cmd/desktop/frontend/" 2>/dev/null
```

- [ ] **Step 2: ConnectTab.svelte 改造**

- 移除 relay mode 选项（modes 下拉去掉 v4-relay，换为 lan/v6/v4-udp/v4-tcp）
- 加 MQTT Brokers 配置输入框（逗号分隔，绑定 opts.mqttBrokers）
- 状态区加 NAT 类型 / 打洞策略 / 连接路径显示（绑定 Status 新字段）

- [ ] **Step 3: 前端 API 契约核对**

`frontend/src/lib/api.js` 的 wails 绑定方法名必须与 Go 的 `App` 导出方法一一对应（Connect/SendText/SendFile/SelectFile/StatPath/Speedtest/CreateTunnel/CloseTunnel/ListTunnels/AddTunnelConfig/RemoveTunnelConfig/UpdateTunnelConfig/ListTunnelConfigs/OpenTunnel/Status/Disconnect/LoadConfig/SaveConnectConfig）。逐个核对。

### Task 4.6: desktop 编译验证

- [ ] **Step 1: go build desktop**

```bash
cd "E:/github.com/p2punch"
go build ./cmd/desktop/
```

预期：编译通过（wails 绑定生成 + Go 后端）。若有 frontend 绑定未生成，先 `cd cmd/desktop && wails generate module`。

- [ ] **Step 2: 跑 desktop test**

```bash
cd "E:/github.com/p2punch"
go test ./cmd/desktop/ -v
```

预期：statemachine/config/launcher/app test 绿。

- [ ] **Step 3: 提交阶段 4**

```bash
cd "E:/github.com/p2punch"
git add -A
git commit -m "feat(desktop): wails 桌面应用（复刻 nattraversal desktop + 适配新 engine/session）"
```

**阶段 4 检查点：** `go build ./cmd/desktop/` 通过；desktop test 绿；frontend 绑定契约对齐；wails.json 配置正确。

---

## 阶段 5: 端到端 + 构建

### Task 5.1: 双实例 P2P 连接（loopback，需本地 MQTT broker）

- [ ] **Step 1: 本地起 mosquitto broker**

```bash
# 若已装 mosquitto
mosquitto -p 1883 &
```

或用 docker：`docker run -p 1883:1883 eclipse-mosquitto`

- [ ] **Step 2: 两端 desktop 连同 room**

```bash
cd "E:/github.com/p2punch/cmd/desktop"
# 终端 A（覆盖默认 broker 指向本地）
wails dev   # 开发模式，浏览器或窗口里 Connect(room=test1, mqttBrokers=tcp://127.0.0.1:1883)
# 终端 B 同 room
wails dev
```

预期：一端连上后状态 connected，显示连接路径（lan/v6/v4-udp/v4-tcp 之一）、NAT 类型。

> loopback 同机大概率走 lan 或 v6 直连。验证 v4 打洞需两台不同 NAT 的机器（手动测试，非 CI）。

### Task 5.2: 应用层往返（消息/文件/测速/隧道）

- [ ] **Step 1: ChatTab 文本往返** — 双向发消息，对端收到。
- [ ] **Step 2: FilesTab 文件传输** — 拖入文件，对端收到，大小/速度正确。
- [ ] **Step 3: SpeedTab 测速** — 10MB 测速，两端 Mbps 接近。
- [ ] **Step 4: TunnelsTab 隧道** — 建 TCP 隧道（如本地 8080 → 对端 80），curl 本地 8080 能拿到对端 80 的响应。

每步失败则定位（engine/session/tunnel 哪层）。

### Task 5.3: wails build 单 exe

- [ ] **Step 1: release 构建**

```bash
cd "E:/github.com/p2punch/cmd/desktop"
wails build -ldflags "-s -w" -trimpath
```

预期：`build/bin/p2punch-desktop.exe` 生成，双击可运行。

- [ ] **Step 2: 冒烟** — 双击 exe，能开窗口，Connect 流程正常。

### Task 5.4: 文档 + 提交

- [ ] **Step 1: 写 README.md**

`E:/github.com/p2punch/README.md`：定位、构建（`wails build`）、运行、模式链说明、与 nattraversal/p2p-mesh-platform 差异化、gonc 致谢（MIT）。

- [ ] **Step 2: 写 CLAUDE.md**

`E:/github.com/p2punch/CLAUDE.md`：项目概览、构建命令、分层架构、关键不变量（设计文档 §10）、信令协议（gonc MQTT）、运行时命令、代码风格约定（中文注释、log.Printf、conventional commits）。

- [ ] **Step 3: 最终提交**

```bash
cd "E:/github.com/p2punch"
git add -A
git commit -m "docs: README + CLAUDE.md"
git tag v0.1.0
```

**阶段 5 检查点：** 双实例 loopback 连接成功 + 消息/文件/测速/隧道往返正确；`wails build` 出单 exe 且可运行；README/CLAUDE.md 完整。p2punch v0.1.0 可用。

---

## Self-Review

### 1. Spec 覆盖
| Spec 章节 | 覆盖 task |
|---|---|
| §3 分层架构 | 1.1-1.6(easyp2p/netx) 2.1-2.9(crypto/tunnel/transport/session) 3.1-3.6(engine) |
| §4 fork 范围 + import 替换 | 1.1-1.4 |
| §4.4 删 gonc.cc | 1.5 |
| §5 模式链 lan/v6/v4-udp/v4-tcp | 3.3-3.6 |
| §6 加密 ECDHE+HKDF+AES-GCM | 2.1-2.3, 3.2 |
| §7 broker/STUN 列表 | 1.5 |
| §8 Session 接口 | 2.6-2.9 |
| §9 desktop 移植 | 4.1-4.5 |
| §10 不变量 | 阶段 1 保留 gonc 全部机制；transport Task 2.5 保留 QUIC 调优参数；mode Task 3.3-3.6 不简化 gonc 打洞 |
| §11 测试 | 每 task 带 test；阶段 5 端到端 |
| §14 开放问题 | 3.2(SharedKey 用法 A) — 其余 3 个（ECDHE 失败降级/topic 派生/隧道启动器首阶段与否）实施时定，已在相关 task 标注 |

### 2. 占位符扫描
- fork/移植 task 用 `cp`/`sed` 精确命令（非占位符，源码已存在）
- 新写代码（crypto/session/engine dep）给完整代码
- "参考 nattraversal X 移植" 处都给了具体文件路径 + 改动点（package 名/import/字段）
- 无 TBD/TODO/"add error handling" 等

### 3. 类型一致性
- `session.Session` 接口在 2.6 定义，4.4 替换 `engine.Session` 一致
- `engine.Outcome`/`Deps`/`ModeFunc` 在 3.1 定义，3.3-3.6/4.3 使用一致
- `crypto.KeyLen`/`DeriveKey`/`ECDHEKey`/`NewEncryptedConn` 在 2.1-2.3 定义，3.2/4.3 使用一致
- `easyp2p.Easy_P2P_MP` 签名以 fork 后真实代码为准（3.3 Step 1 标注先 grep 再适配）

### 已知需实施时验证的点（非占位符，是 fork 适配的固有不确定性）
1. `Easy_P2P_MP`/`Easy_P2P_LAN`/`P2PConnInfo` 精确签名（Task 3.3 Step 1 grep 确认）
2. `secure` 3 函数精确实现（Task 1.4 Step 2 比对，保证 p2punch 内部一致）
3. `misc.NewLog` 是否依赖 misc 其他文件（Task 1.3 Step 2 按编译报错补拷）
4. nattraversal session 实现（session_tcp/quic.go）移植后的 test 时序（Task 2.8/2.9 按失败调整）

这些是 fork + 移植项目的固有验证点，plan 已在每个对应 task 内给出"如何验证"的具体命令。
