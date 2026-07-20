package main

import (
	"errors"
	"fmt"
	"strconv"
)

// launchKind 描述 OpenTunnel 如何执行一次启动（决定走浏览器还是 exec、是否需要新控制台窗口）。
type launchKind string

const (
	launchBrowser launchKind = "browser" // 用系统默认浏览器打开 url（全平台）
	launchSSH     launchKind = "ssh"     // 新控制台窗口起 ssh 客户端（Windows）
	launchRDP     launchKind = "rdp"     // 起 mstsc（Windows GUI）
)

// launchSpec 描述一次启动动作；OpenTunnel 据此选择 BrowserOpenURL 或 exec。
type launchSpec struct {
	kind launchKind
	url  string   // kind=browser
	name string   // kind=ssh 可执行文件名
	args []string // kind=ssh 参数
	host string   // kind=rdp: 127.0.0.1:port
	user string   // kind=rdp: 用户名（空→mstsc /v:，非空→生成临时 .rdp）
}

// buildLaunchSpec 按 AppProto + 本地端口 + 可选用户名（ssh/rdp 通用）构造启动参数。
// 纯函数（不执行任何系统调用），便于单测。空 appProto 返回 error。
func buildLaunchSpec(appProto string, localPort int, user string) (launchSpec, error) {
	host := "127.0.0.1:" + strconv.Itoa(localPort)
	switch appProto {
	case "http":
		return launchSpec{kind: launchBrowser, url: "http://" + host}, nil
	case "https":
		return launchSpec{kind: launchBrowser, url: "https://" + host}, nil
	case "ssh":
		target := "127.0.0.1"
		if user != "" {
			target = user + "@127.0.0.1"
		}
		// 追加 ssh-rsa 到可接受算法：OpenSSH 8.8+ 默认禁用 ssh-rsa(SHA-1)，但 NAT 后面
		// 常是老设备/路由器只提供 ssh-rsa，不加会 "no matching host key type found"。
		// "+" 为追加（现代算法仍优先），不降级现代服务器。
		return launchSpec{kind: launchSSH, name: "ssh", args: []string{
			"-o", "HostKeyAlgorithms=+ssh-rsa",
			"-o", "PubkeyAcceptedAlgorithms=+ssh-rsa",
			"-p", strconv.Itoa(localPort), target,
		}}, nil
	case "rdp":
		return launchSpec{kind: launchRDP, host: host, user: user}, nil
	case "":
		return launchSpec{}, errors.New("未配置应用协议")
	default:
		return launchSpec{}, fmt.Errorf("不支持的应用协议: %q", appProto)
	}
}
