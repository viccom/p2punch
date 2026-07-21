package engine

func init() {
	// Register all modes. dep.go declares the empty map; this init populates
	// it so dep.go has no forward-dependency on the mode files.
	Registry["lan"] = ModeLAN
	Registry["tcp-v6"] = ModeV6TCP
	Registry["quic-v6"] = ModeV6QUIC
	Registry["quic-v4"] = ModeV4QUIC
	Registry["tcp-v4"] = ModeV4TCP
}
