package session

import (
	"context"
	"errors"
	"sync"

	"p2punch/internal/crypto"
	"p2punch/internal/tunnel"
)

// Session is the unified application-layer API over an established P2P
// connection. Three transports implement this interface:
//
//   - QUIC: full capability (text, file, speedtest, tcp+udp tunnels)
//   - TCP:  full capability except udp tunnels
//   - UDP:  text messaging only; other ops return ErrUnsupported
//
// Calling any method after Close returns ErrSessionClosed.
type Session interface {
	// Transport returns the underlying transport name: "quic" | "tcp" | "udp".
	Transport() string

	// ---- Messaging ----
	SendText(text string) error
	OnMessage(cb func(text string))

	// ---- File transfer ----
	// UDP transport returns ErrUnsupported.
	SendFile(path string) (FileTransferResult, error)
	OnFileReceived(cb func(r FileTransferResult))

	// ---- Speedtest ----
	// UDP transport returns ErrUnsupported.
	RunSpeedtest(sizeMB int) (SpeedtestResult, error)
	OnSpeedtestReceived(cb func(r SpeedtestResult))

	// ---- Tunnels ----
	// UDP transport returns ErrUnsupported for all tunnel ops.
	// TCP transport returns ErrUnsupported when Params.Protocol == "udp".
	// CreateTunnel starts the local listener internally once the peer
	// acknowledges; the returned TunnelInfo.ID is the handle for CloseTunnel.
	CreateTunnel(p tunnel.Params) (TunnelInfo, error)
	CloseTunnel(id uint32) error
	ListTunnels() []TunnelInfo

	// ---- Lifecycle ----
	// Run blocks until ctx is cancelled, Close is called, or the underlying
	// connection breaks. Implementations spawn internal goroutines (reader,
	// heartbeat ticker, stream/frame accept) and join them before returning.
	Run(ctx context.Context) error
	// Close is idempotent. It signals Run to return and closes the underlying
	// connection. Close does NOT block waiting for internal goroutines to
	// exit — callers that need to wait should select on Done() after Close.
	Close() error
	// Done returns a channel that is closed when the session fully terminates
	// (after Run returns and all internal goroutines have joined).
	// Callers MUST call Run before waiting on Done.
	Done() <-chan struct{}
}

// Errors returned by Session methods.
var (
	ErrUnsupported   = errors.New("engine: operation not supported on this transport")
	ErrSessionClosed = errors.New("engine: session closed")
)

// TunnelInfo is the transport-agnostic summary of an active tunnel.
// It is a value type (no locks) safe to copy across goroutines.
type TunnelInfo struct {
	ID         uint32
	Label      string
	Protocol   string
	LocalPort  int
	TargetHost string
	TargetPort int
	BytesIn    uint64
	BytesOut   uint64
}

// ---- Options ----

// Option configures a Session.
type Option func(*sessionOpts)

type sessionOpts struct {
	cb  callbacks
	key *[crypto.KeyLen]byte // nil = no encryption
}

// callbacks holds optional RX-side hooks. Implementations invoke them
// synchronously from the reader goroutine; callers must keep them fast
// (no blocking on session locks, no re-entry into Session methods).
type callbacks struct {
	mu              sync.RWMutex
	onMessage       func(string)
	onFileReceived  func(FileTransferResult)
	onSpeedtestRecv func(SpeedtestResult)
}

func (c *callbacks) fireMessage(text string) {
	c.mu.RLock()
	cb := c.onMessage
	c.mu.RUnlock()
	if cb != nil {
		cb(text)
	}
}

func (c *callbacks) fireFile(r FileTransferResult) {
	c.mu.RLock()
	cb := c.onFileReceived
	c.mu.RUnlock()
	if cb != nil {
		cb(r)
	}
}

func (c *callbacks) fireSpeedtest(r SpeedtestResult) {
	c.mu.RLock()
	cb := c.onSpeedtestRecv
	c.mu.RUnlock()
	if cb != nil {
		cb(r)
	}
}

// WithOnMessage registers a callback invoked when a text message arrives.
func WithOnMessage(cb func(string)) Option {
	return func(o *sessionOpts) { o.cb.onMessage = cb }
}

// WithOnFileReceived registers a callback invoked after a file is fully received.
func WithOnFileReceived(cb func(FileTransferResult)) Option {
	return func(o *sessionOpts) { o.cb.onFileReceived = cb }
}

// WithOnSpeedtestReceived registers a callback invoked after an incoming
// speedtest completes.
func WithOnSpeedtestReceived(cb func(SpeedtestResult)) Option {
	return func(o *sessionOpts) { o.cb.onSpeedtestRecv = cb }
}

// WithEncryptionKey sets the AES-256-GCM key for P2P data channel encryption.
// Pass nil to disable (the default).
func WithEncryptionKey(key *[crypto.KeyLen]byte) Option {
	return func(o *sessionOpts) { o.key = key }
}

// NewSession creates a Session for the given Outcome.
//
// The ctx is used for any blocking setup the implementation must do
// synchronously before returning (e.g. QUIC opens its main control
// stream here). Once NewSession returns, the Session is fully usable
// — SendText / CreateTunnel etc. can be called immediately, in
// advance of Run.
//
// Returns ErrUnsupported if Outcome.Transport is not one of
// "quic" / "tcp" / "udp".
func NewSession(ctx context.Context, out *Outcome, opts ...Option) (Session, error) {
	o := &sessionOpts{}
	for _, opt := range opts {
		opt(o)
	}
	switch out.Transport {
	case "quic":
		return newQUICSession(ctx, out, o)
	case "tcp":
		return newTCPSession(out, o)
	}
	return nil, ErrUnsupported
}
