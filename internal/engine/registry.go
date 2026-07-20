package engine

func init() {
	// Register all modes. dep.go declares the empty map; this init populates
	// it so dep.go has no forward-dependency on the mode files.
	Registry["lan"] = ModeLAN
	Registry["v6"] = ModeV6
	Registry["v4-udp"] = ModeV4UDP
	Registry["v4-tcp"] = ModeV4TCP
}
