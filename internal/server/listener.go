package server

import (
	"fmt"
	"net"
	"strings"
)

// mainListenPlan 主 HTTP 服务监听决策结果。
type mainListenPlan struct {
	// Host 传给 go-zero rest.RestConf.Host 的值。
	Host string
	// IPv6 实际是否监听 IPv6。
	IPv6 bool
	// Source 决策来源："settings"（由 allowWebIPv6 开关决定）或 "env"（SERVER_HOST 指定了具体地址）。
	Source string
}

// resolveMainListenHost 决定主 HTTP 服务监听地址：
//   - 通配/空（""、0.0.0.0、::、[::]）：allowIPv6=false → 0.0.0.0（IPv4 only）；
//     allowIPv6=true → [::]（双栈，IPv4+IPv6 均可连）；
//   - 具体地址：原样使用（IPv6 字面量自动补方括号，避免 go-zero 的 host:port 拼接 panic）。
//
// 注意：开关只作用于通配监听；显式 SERVER_HOST 具体地址时以环境变量为准。
func resolveMainListenHost(configured string, allowIPv6 bool) mainListenPlan {
	h := strings.TrimSpace(configured)
	switch h {
	case "", "0.0.0.0", "::", "[::]":
		if allowIPv6 {
			return mainListenPlan{Host: "[::]", IPv6: true, Source: "settings"}
		}
		return mainListenPlan{Host: "0.0.0.0", IPv6: false, Source: "settings"}
	}

	trimmed := strings.Trim(h, "[]")
	if ip := net.ParseIP(trimmed); ip != nil && ip.To4() == nil {
		return mainListenPlan{Host: "[" + trimmed + "]", IPv6: true, Source: "env"}
	}
	return mainListenPlan{Host: h, IPv6: false, Source: "env"}
}

// listenMain 按监听决策创建主服务 Listener。
// 关键：Go 在 Linux/Windows 上对 net.Listen("tcp", "0.0.0.0:port") 会按通配地址
// 选择 IPv6 双栈（[::]:port）；因此 IPv4-only 必须显式使用 tcp4，
// 否则“默认仅 IPv4”无法满足审核要求（这也是 v1.5.15 被判定监听公网 IPv6 的根因）。
func listenMain(plan mainListenPlan, port int) (net.Listener, error) {
	addr := net.JoinHostPort(strings.Trim(plan.Host, "[]"), fmt.Sprintf("%d", port))
	switch {
	case plan.Source == "settings" && plan.IPv6:
		// 用户主动开启：通配双栈（IPv4 + IPv6 均可连）
		return net.Listen("tcp", addr)
	case plan.IPv6:
		// 显式指定具体 IPv6 地址
		return net.Listen("tcp6", addr)
	default:
		// 默认（以及显式 IPv4 地址）：强制 IPv4
		return net.Listen("tcp4", addr)
	}
}
