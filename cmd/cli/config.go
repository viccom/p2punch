package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ConnectOpts 是 REST 调 Connect 时的参数（对应 engine.Deps）。
// STUN / MQTTBrokers 字段语义：「用户偏好服务器」，运行时与 easyp2p 默认列表合并去重——
// 自定义项前置作为优先尝试节点，默认列表当兜底。空 = 仅用默认。
type ConnectOpts struct {
	Room        string `json:"room"`
	Modes       string `json:"modes"`       // 逗号分隔，空 = 默认链 lan,tcp-v6,udp-v6,udp-v4,tcp-v4
	STUN        string `json:"stun"`        // 逗号分隔用户偏好 STUN；空 = 仅用 easyp2p 默认
	MQTTBrokers string `json:"mqttBrokers"` // 逗号分隔用户偏好 broker；空 = 仅用默认
	RelayServer string `json:"relayServer"` // v4-relay mode 用：relaysrv TCP 地址（host:port）；空=不启用
	ListenPort  int    `json:"listenPort"`
}

// Config 是持久化配置（保存最后用的连接参数 + 隧道配置）。
type Config struct {
	Room          string         `json:"room"`
	Modes         string         `json:"modes"`
	STUN          string         `json:"stun"`
	MQTTBrokers   string         `json:"mqttBrokers"`
	RelayServer   string         `json:"relayServer"`
	ListenPort    int            `json:"listenPort"`
	ReceiveDir    string         `json:"receiveDir"` // 文件接收目录；空=CWD（保持原行为）
	TunnelConfigs []TunnelConfig `json:"tunnelConfigs"`
}

// TunnelConfig 是用户配置的端口映射（持久化 + 重连自动重建）。
type TunnelConfig struct {
	Protocol   string `json:"protocol"` // tcp | udp（传输层）
	LocalPort  int    `json:"localPort"`
	TargetHost string `json:"targetHost"`
	TargetPort int    `json:"targetPort"`
	AppProto   string `json:"appProto"` // 应用层：http|https|ssh|rdp|""（盒子侧一般无桌面，仅持久化/建隧道）
	User       string `json:"user"`     // ssh/rdp 用户名（可选）
}

// UnmarshalJSON 兼容旧字段名 sshUser（泛化为 User 前的配置），迁移到 User，不丢已存数据。
func (t *TunnelConfig) UnmarshalJSON(data []byte) error {
	type alias TunnelConfig // 新类型，避免 json.Unmarshal 递归调本方法
	raw := struct {
		*alias
		SSHUser string `json:"sshUser"` // legacy
	}{alias: (*alias)(t)}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if t.User == "" && raw.SSHUser != "" {
		t.User = raw.SSHUser
	}
	return nil
}

// TunnelConfigView 是 TunnelConfig + 运行时状态（ID/流量/是否建立），供前端展示。
type TunnelConfigView struct {
	Protocol   string `json:"protocol"`
	LocalPort  int    `json:"localPort"`
	TargetHost string `json:"targetHost"`
	TargetPort int    `json:"targetPort"`
	AppProto   string `json:"appProto"`
	User       string `json:"user"`
	ID         uint32 `json:"id"` // 运行时隧道 ID；0=未建立（未连接或建立失败）
	BytesIn    uint64 `json:"bytesIn"`
	BytesOut   uint64 `json:"bytesOut"`
	Active     bool   `json:"active"`
}

// Status 是前端轮询/事件拿到的连接状态快照。
type Status struct {
	State     string `json:"state"`     // disconnected | connecting | connected
	Transport string `json:"transport"` // secure | ""（统一 secure 后端：DTLS+KCP/TLS + yamux）
	Mode      string `json:"mode"`      // 当前尝试/已建立的 mode
	Local     string `json:"local"`
	Remote    string `json:"remote"`
}

// LoadConfig 读取持久化配置；无文件/解析失败返回零值（room 填硬件 ID 默认，不报错）。
// 每次按需调 defaultRoom()（lazy）：文件存在且 Room 非空时零硬件 ID IO，避开每次 CRUD
// 触发 exec reg / 文件读 / sha256 的不必要开销。对齐桌面 LoadConfig 的 lazy 写法。
func LoadConfig(path string) Config {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{Room: defaultRoom()} // 无配置文件（首次启动）→ 硬件ID派生默认 room
	}
	var c Config
	if json.Unmarshal(b, &c) != nil {
		return Config{Room: defaultRoom()}
	}
	if c.Room == "" {
		c.Room = defaultRoom() // 配置存在但 room 空 → 默认（仅此路径调 exec reg query）
	}
	return c
}

// SaveConfig 原子写入持久化配置（临时文件 + rename，防崩溃半写损坏配置、重启静默丢全部隧道）。
// 写前确保父目录存在（defaultConfigPath 不建目录，首次保存需此兜底）。
func SaveConfig(path string, c Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ConnectOpts 把 Config 的连接字段投影为 REST Connect 参数（AutoConnect 直接用）。
// tunnelConfigs 不在此处——它是配置项，不是连接参数；重连自愈在 tryConnect 内自取。
func (c Config) ConnectOpts() ConnectOpts {
	return ConnectOpts{
		Room:        c.Room,
		Modes:       c.Modes,
		STUN:        c.STUN,
		MQTTBrokers: c.MQTTBrokers,
		RelayServer: c.RelayServer,
		ListenPort:  c.ListenPort,
	}
}
