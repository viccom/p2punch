package main

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// defaultRoom 返回基于本机硬件 ID 的稳定默认 room（base36 12 字符 [0-9a-z]）。
// 跨平台：Win MachineGuid / Linux /etc/machine-id / Mac IOPlatformUUID → SHA256 → base36[:12]。
//
// 注意语义：这是"本机稳定标识"，两端默认 room 不同（hash(本机硬件ID)）。
// 连接仍需手动协调 room 一致：一方把自己 room 告诉对方，对方手动输入覆盖。
// 意义：① 初次非空 ② 本机稳定（下次还是这个）③ 全局唯一（不撞 "myroom"）。
func defaultRoom() string {
	id := machineUUID()
	if id == "" {
		id, _ = os.Hostname() // 兜底（取不到硬件 ID 时）
	}
	sum := sha256.Sum256([]byte(id))
	var n big.Int
	n.SetBytes(sum[:])
	s := n.Text(36) // [0-9a-z]，32 字节约 50 字符
	if len(s) > 12 {
		s = s[:12]
	}
	for len(s) < 12 {
		s = "0" + s
	}
	return s
}

// machineUUID 跨平台取机器唯一标识。取不到返回 ""（由调用方兜底）。
func machineUUID() string {
	switch runtime.GOOS {
	case "windows":
		return windowsMachineGUID()
	case "linux":
		if b, err := os.ReadFile("/etc/machine-id"); err == nil {
			return strings.TrimSpace(string(b))
		}
	case "darwin":
		return darwinPlatformUUID()
	}
	return ""
}

func windowsMachineGUID() string {
	out, err := exec.Command("reg", "query",
		`HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid").Output()
	if err != nil {
		return ""
	}
	// 输出形如：    MachineGuid    REG_SZ    xxxxxxxx-xxxx-...
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "MachineGuid") {
			f := strings.Fields(line)
			if len(f) >= 3 {
				return f[len(f)-1]
			}
		}
	}
	return ""
}

func darwinPlatformUUID() string {
	out, err := exec.Command("ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return ""
	}
	// 输出形如：    "IOPlatformUUID" = "XXXXXXXX-..."
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "IOPlatformUUID") {
			parts := strings.Split(line, `"`)
			if len(parts) >= 4 {
				return parts[3]
			}
		}
	}
	return ""
}

// room 长度上下限。room 是 MQTT 信令 topic 派生 + PSK 来源，长度限制防多用户撞 room
// 导致串扰（同 room 第 3 端会收到前两端地址/打洞消息，破坏 1v1 配对）。
const (
	roomMinLen = 8
	roomMaxLen = 32
)

// validateRoom 校验 room：长度 8-32，字符 [a-zA-Z0-9_-]。
// 字符集排除 MQTT topic 通配符（+ #）等特殊字符。
func validateRoom(room string) error {
	if len(room) < roomMinLen {
		return fmt.Errorf("room 太短（至少 %d 字符，当前 %d）", roomMinLen, len(room))
	}
	if len(room) > roomMaxLen {
		return fmt.Errorf("room 太长（至多 %d 字符，当前 %d）", roomMaxLen, len(room))
	}
	for _, c := range room {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return fmt.Errorf("room 含非法字符 %q（仅字母数字、-、_）", c)
		}
	}
	return nil
}
