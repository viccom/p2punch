package main

import (
	"testing"
)

// TestConfigConnectOpts: Config.ConnectOpts 把持久化字段映射为 REST Connect 用的
// ConnectOpts（Room/Modes/STUN/MQTTBrokers/ListenPort）。其他字段（tunnelConfigs）
// 不属于连接参数，故意不映射。
func TestConfigConnectOpts(t *testing.T) {
	c := Config{
		Room:        "myroom123",
		Modes:       "lan,udp-v4",
		STUN:        "stun:1.1.1.1:3478,stun:2.2.2.2:3478",
		MQTTBrokers: "tcp://broker.hivemq.com:1883",
		ListenPort:  51820,
		TunnelConfigs: []TunnelConfig{
			{Protocol: "tcp", LocalPort: 8080, TargetHost: "x", TargetPort: 80},
		},
	}
	got := c.ConnectOpts()
	want := ConnectOpts{
		Room:        "myroom123",
		Modes:       "lan,udp-v4",
		STUN:        "stun:1.1.1.1:3478,stun:2.2.2.2:3478",
		MQTTBrokers: "tcp://broker.hivemq.com:1883",
		ListenPort:  51820,
	}
	if got != want {
		t.Errorf("ConnectOpts = %+v, want %+v", got, want)
	}
}

// TestConfigConnectOptsZero: 零值 Config → 零值 ConnectOpts（不应有隐式默认）。
// AutoConnect 调 ParseModes("") 会自己填 DefaultModes；此处只验证映射本身不掺水。
func TestConfigConnectOptsZero(t *testing.T) {
	got := (Config{}).ConnectOpts()
	if got != (ConnectOpts{}) {
		t.Errorf("zero Config ConnectOpts = %+v, want zero", got)
	}
}