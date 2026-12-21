// Package netinfo 保存主 HTTP 服务启动时确定的实际监听信息，
// 供设置接口/状态接口展示「当前生效的监听形态」与「开关是否需重启生效」。
package netinfo

import "sync"

// Snapshot 主服务监听快照。
type Snapshot struct {
	// ListenAddr 实际监听地址（如 0.0.0.0:8090 或 [::]:8090）。
	ListenAddr string
	// IPv6 主服务是否启用了 IPv6 监听（通配双栈或显式 IPv6 地址）。
	IPv6 bool
	// Source 监听来源："settings"（由 allowWebIPv6 开关决定）或 "env"（SERVER_HOST 指定了具体地址）。
	Source string
	// Port 主服务端口。
	Port int
}

var (
	mu  sync.RWMutex
	cur Snapshot
)

// Set 记录主服务实际监听信息（仅在 server.Run 启动阶段调用）。
func Set(s Snapshot) {
	mu.Lock()
	cur = s
	mu.Unlock()
}

// Get 返回当前监听快照。
func Get() Snapshot {
	mu.RLock()
	defer mu.RUnlock()
	return cur
}
