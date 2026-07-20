// Package engine orchestrates p2punch's connection modes. Each mode calls
// into internal/easyp2p to punch a hole, then returns a session.Outcome +
// ECDHE shared key for internal/session to wrap.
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
//	lan    — same-subnet multicast (<200ms)
//	v6     — IPv6 direct (no NAT) → QUIC
//	v4-udp — IPv4 UDP hole punch (NAT-aware) → QUIC
//	v4-tcp — IPv4 TCP hole punch (birthday paradox)
var DefaultModes = []string{"lan", "v6", "v4-udp", "v4-tcp"}

// AllModes is the set of valid mode names. Note: no "v4-relay" — p2punch is
// pure P2P with no relay fallback.
var AllModes = map[string]bool{"lan": true, "v6": true, "v4-udp": true, "v4-tcp": true}

// Deps holds mode-function dependencies.
type Deps struct {
	Room        string   // PSK for MQTT signaling + ECDHE context
	Modes       []string // parsed mode chain
	STUNServers []string // custom STUN list (empty = easyp2p defaults)
	MQTTBrokers []string // custom MQTT broker list (empty = easyp2p defaults)
	ListenPort  int      // 0 = random
	Verbose     bool
}

// ModeFunc establishes a P2P connection using one strategy. Returns a
// session.Outcome (the conn to wrap into a Session) plus the ECDHE-derived
// shared key (passed to session.WithEncryptionKey for TCP AES-GCM).
type ModeFunc func(ctx context.Context, deps Deps) (*session.Outcome, *[crypto.KeyLen]byte, error)

// Registry maps mode names to implementations. Populated by mode_*.go via
// init() so dep.go has no forward-dependency on not-yet-written modes.
var Registry = map[string]ModeFunc{}

// ParseModes parses the -modes flag.
//
//	""             → DefaultModes
//	"lan"          → [lan]
//	"lan,v4-udp"   → [lan v4-udp]
//
// Errors on unknown or duplicate mode names. "v4-relay" is rejected (p2punch
// has no relay).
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
			return nil, fmt.Errorf("unknown mode %q (valid: lan, v6, v4-udp, v4-tcp)", p)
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
