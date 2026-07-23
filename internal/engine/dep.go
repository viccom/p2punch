// Package engine orchestrates p2punch's connection modes. Each mode calls
// into internal/easyp2p to punch a hole, then secure-upgrades the conn and
// returns a session.Outcome (StreamMux) + ECDHE shared key for session to wrap.
package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"p2punch/internal/crypto"
	"p2punch/internal/session"
)

// Time constants (mirrored from session for mode-level timeouts).
const (
	HeartbeatFreq = 10 * time.Second
	ReadTimeout   = 35 * time.Second
	RetryDelay    = 15 * time.Second
)

// DefaultModes is the try-order when -modes is omitted:
//
//	lan → tcp-v6 → udp-v6 → udp-v4
//
// tcp-v4 不在默认链：国内成功率 <10%，且其 TCP SYN 随机端口爆破（600×3）易触发
// 运营商/路由器端口扫描检测致本地网络瘫痪。需要时可手选（AllModes 仍含 tcp-v4）。
//
// 所有 mode 打洞后统一经 secureUpgrade（DTLS+KCP for UDP / TLS for TCP）+ yamux。
var DefaultModes = []string{"lan", "tcp-v6", "udp-v6", "udp-v4"}

// AllModes is the set of valid mode names. v4-relay 手选（不在 DefaultModes）：
// 纯 P2P 优先，relay 仅在直连/打洞全失败时由用户显式启用（需 -relay 配置 relaysrv 地址）。
var AllModes = map[string]bool{
	"lan": true, "tcp-v6": true, "udp-v6": true, "udp-v4": true, "tcp-v4": true,
	"v4-relay": true,
}

// Deps holds mode-function dependencies.
type Deps struct {
	Room        string   // PSK for MQTT signaling + ECDHE context
	Modes       []string // parsed mode chain
	STUNServers []string // custom STUN list (empty = easyp2p defaults)
	MQTTBrokers []string // custom MQTT broker list (empty = easyp2p defaults)
	RelayServer string   // v4-relay mode 用：relaysrv TCP 地址（host:port）；空=不启用，ModeV4Relay 返 err
	ListenPort  int      // 0 = random
	Verbose     bool
	OnModeLog   func(string) // 可选：mode/secure 进度日志按行转发（桌面 UI modeLog 事件）；nil = 丢弃
}

// ModeFunc establishes a P2P connection using one strategy. Returns a
// session.Outcome (含 secureUpgrade 产出的 StreamMux) plus the ECDHE-derived
// shared key（作 secure PSK 来源）。
type ModeFunc func(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error)

// Registry maps mode names to implementations. Populated by mode_*.go via
// init() so dep.go has no forward-dependency on not-yet-written modes.
var Registry = map[string]ModeFunc{}

// ParseModes parses the -modes flag.
//
//	""             → DefaultModes
//	"lan"          → [lan]
//	"lan,udp-v4"   → [lan udp-v4]
//	"v4-relay"     → [v4-relay]（手选；不在 DefaultModes，需配 -relay）
//
// Errors on unknown or duplicate mode names. v4-relay 手选（不在 DefaultModes）。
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
		if p == "" {
			continue
		}
		if !AllModes[p] {
			return nil, fmt.Errorf("unknown mode %q (valid: lan, tcp-v6, udp-v6, udp-v4, tcp-v4, v4-relay)", p)
		}
		if seen[p] {
			return nil, fmt.Errorf("duplicate mode %q", p)
		}
		seen[p] = true
		modes = append(modes, p)
	}
	if len(modes) == 0 {
		return DefaultModes, nil
	}
	return modes, nil
}
