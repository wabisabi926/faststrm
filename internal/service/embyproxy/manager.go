// Manager 管理 Emby 反代 HTTP server 的生命周期（支持热重启）。
// 用途：用户改 ProxyPort 或 Emby URL 时，POST /api/emby/settings 保存后调用
// Manager.Restart() 即可优雅停旧端口、拉起新端口，无需重启主程序。

package embyproxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wabisabi926/faststrm/internal/service/journal"
	"github.com/wabisabi926/faststrm/pkg/logger"
)

// Status 当前反代运行状态
type Status struct {
	Running               bool      `json:"running"`
	Addr                  string    `json:"addr,omitempty"`       // 配置监听地址 host:port
	ListenAddr            string    `json:"listenAddr,omitempty"` // 实际监听地址（IPv6 时为 [::]:port）
	AllowIPv6             bool      `json:"allowIPv6"`            // 是否允许反代监听 IPv6
	EmbyURL               string    `json:"embyURL,omitempty"`    // 当前代理的 Emby 源 URL
	ExternalPlayerEnabled bool      `json:"externalPlayerEnabled"`
	StartedAt             time.Time `json:"startedAt,omitempty"`
}

// Manager 管理反代 server 生命周期
type Manager struct {
	mu                 sync.Mutex
	server             *http.Server
	proxy              *Proxy
	addr               string // 当前配置监听地址 "host:port"
	listenAddr         string // 实际监听地址（IPv6 时为 "[::]:port"）
	allowIPv6          bool   // 是否允许监听 IPv6 双栈
	embyURL            string // 当前代理的 Emby 源 URL
	forceProxyUaTokens []string
	startedAt          time.Time
	internalStrm       http.HandlerFunc
	// externalPlayerEnabled 外部播放器链接注入开关，热更新（无需重启 server）
	externalPlayerEnabled bool
}

// NewManager 创建一个空的 Manager（未启动）
func NewManager() *Manager {
	return &Manager{}
}

func normalizeProxyHost(host string) string {
	h := strings.TrimSpace(host)
	switch h {
	case "", "0.0.0.0", "::", "[::]":
		return "0.0.0.0"
	default:
		return h
	}
}

// listenProxy 按 allowIPv6 选择监听协议族：
//   - 默认（false）：通配地址强制 tcp4，仅 IPv4，满足审核默认安全；
//   - 开启（true）：通配地址监听 [::]:port 双栈；具体地址仍按指定地址监听。
func listenProxy(host string, port int, allowIPv6 bool) (net.Listener, string, error) {
	h := normalizeProxyHost(host)
	portStr := strconv.Itoa(port)
	if h == "0.0.0.0" {
		if allowIPv6 {
			addr := net.JoinHostPort("::", portStr)
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return nil, "", err
			}
			return ln, ln.Addr().String(), nil
		}
		addr := net.JoinHostPort("0.0.0.0", portStr)
		ln, err := net.Listen("tcp4", addr)
		if err != nil {
			return nil, "", err
		}
		return ln, ln.Addr().String(), nil
	}
	addr := net.JoinHostPort(h, portStr)
	// 具体 IPv6 地址必须显式允许 IPv6，避免通过 SERVER_HOST 等环境变量绕过开关；
	// 具体 IPv4 / 主机名默认也强制 tcp4，保证默认不监听 IPv6。
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil && ip.To4() == nil {
		if !allowIPv6 {
			return nil, "", fmt.Errorf("IPv6 监听未开启，拒绝绑定 %s", h)
		}
		ln, err := net.Listen("tcp6", addr)
		if err != nil {
			return nil, "", err
		}
		return ln, ln.Addr().String(), nil
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, "", err
	}
	return ln, ln.Addr().String(), nil
}

// Start 在 host:port 启动反代，embyURL 为上游 Emby 源地址。
// 默认保持当前 allowIPv6（首次为 false，仅 IPv4）；需要显式开启 IPv6 请用 StartWithOptions。
// 幂等：如果已经在运行且地址 + embyURL + 协议族完全一致，直接返回 nil。
// 否则先 Stop 旧 server 再启动新的。
func (m *Manager) Start(host string, port int, embyURL string, forceProxyUaTokens ...[]string) error {
	m.mu.Lock()
	allowIPv6 := m.allowIPv6
	m.mu.Unlock()
	return m.StartWithOptions(host, port, embyURL, allowIPv6, forceProxyUaTokens...)
}

// StartWithOptions 启动反代并显式指定是否允许 IPv6 双栈。
func (m *Manager) StartWithOptions(host string, port int, embyURL string, allowIPv6 bool, forceProxyUaTokens ...[]string) error {
	var uaTokens []string
	if len(forceProxyUaTokens) > 0 {
		uaTokens = forceProxyUaTokens[0]
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	host = normalizeProxyHost(host)
	wantAddr := net.JoinHostPort(host, strconv.Itoa(port))

	// 幂等：同地址 + 同 embyURL + 同 IPv6 策略直接返回
	if m.server != nil && m.addr == wantAddr && m.embyURL == embyURL && m.allowIPv6 == allowIPv6 {
		logger.S().Infof("[EmbyProxy] 已在运行 %s → %s，跳过启动", wantAddr, embyURL)
		return nil
	}

	// 如果旧 server 还在跑，先优雅停掉
	if m.server != nil {
		logger.S().Infof("[EmbyProxy] 旧实例 %s → %s 正在停服...", m.addr, m.embyURL)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = m.server.Shutdown(ctx)
		cancel()
		m.server = nil
		m.proxy = nil
		m.addr = ""
		m.listenAddr = ""
		m.embyURL = ""
		m.forceProxyUaTokens = nil
		m.allowIPv6 = false
		m.startedAt = time.Time{}
	}

	// 创建新 Proxy
	proxy, err := New(embyURL, uaTokens)
	if err != nil {
		return fmt.Errorf("embyproxy.New(%q): %w", embyURL, err)
	}
	proxy.SetProxyPort(port)
	proxy.SetExternalPlayers(m.externalPlayerEnabled)
	proxy.SetInternalStrmHandler(m.internalStrm)

	// 直接绑定 listener：默认通配地址强制 tcp4，避免 Go 将 0.0.0.0 解析成双栈 [::]。
	ln, listenAddr, err := listenProxy(host, port, allowIPv6)
	if err != nil {
		journal.Warn("proxy", "反代端口不可用", map[string]any{"addr": wantAddr, "allowIPv6": allowIPv6, "error": err.Error()})
		return fmt.Errorf("bind %s: %w", wantAddr, err)
	}

	srv := &http.Server{
		Addr:         wantAddr,
		Handler:      proxy.Handler(),
		ReadTimeout:  120 * time.Second,
		WriteTimeout: 120 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	m.server = srv
	m.proxy = proxy
	m.addr = wantAddr
	m.listenAddr = listenAddr
	m.allowIPv6 = allowIPv6
	m.embyURL = embyURL
	m.forceProxyUaTokens = uaTokens
	m.startedAt = time.Now()
	journal.Info("proxy", "Emby 反代已启动", map[string]any{"addr": wantAddr, "listenAddr": listenAddr, "allowIPv6": allowIPv6, "embyURL": embyURL})

	go func() {
		logger.S().Infof("[EmbyProxy] 启动中: %s → %s (allowIPv6=%v)", listenAddr, embyURL, allowIPv6)
		logger.S().Infof("[EmbyProxy] 反代策略：STRM 源一律强制 DirectPlay（含浏览器，禁止转码；STRM 端点代理 UA: %v）", uaTokens)
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.S().Warnf("[EmbyProxy] 监听 %s 出错: %v", listenAddr, err)
		}
		logger.S().Infof("[EmbyProxy] 已停止: %s", listenAddr)
	}()

	return nil
}

// Stop 优雅停服。ctx 控制超时（建议 ≤ 5s）。未运行时返回 nil。
// 如果 ctx 已过期/取消，直接返回 error 而不调用 Shutdown（避免 listener 被关掉但内部状态未清理）。
func (m *Manager) Stop(ctx context.Context) error {
	// ctx 已过期或取消 → 直接返回，不做任何事
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("Stop aborted: context %w", err)
	}

	m.mu.Lock()
	srv := m.server
	m.mu.Unlock()

	if srv == nil {
		return nil
	}

	logger.S().Infof("[EmbyProxy] 正在优雅停服 %s...", m.addr)
	shutdownErr := srv.Shutdown(ctx)

	// 无论 Shutdown 是否报错，都要把内部状态清干净
	// （Shutdown 即使超时也已经关了 listener，只是等待空闲连接超时）
	m.mu.Lock()
	m.server = nil
	m.proxy = nil
	m.addr = ""
	m.listenAddr = ""
	m.allowIPv6 = false
	m.embyURL = ""
	m.forceProxyUaTokens = nil
	m.startedAt = time.Time{}
	m.mu.Unlock()
	journal.Info("proxy", "Emby 反代已停止", nil)

	if shutdownErr != nil {
		return fmt.Errorf("embyproxy.Shutdown: %w", shutdownErr)
	}
	return nil
}

// Restart 等价于 Start。在旧实例上换地址/embyURL 时会自动先 Stop 再 Start。
func (m *Manager) Restart(host string, port int, embyURL string, forceProxyUaTokens ...[]string) error {
	return m.Start(host, port, embyURL, forceProxyUaTokens...)
}

// RestartWithOptions 等价于 StartWithOptions，用于设置页热切换 IPv6。
func (m *Manager) RestartWithOptions(host string, port int, embyURL string, allowIPv6 bool, forceProxyUaTokens ...[]string) error {
	return m.StartWithOptions(host, port, embyURL, allowIPv6, forceProxyUaTokens...)
}

// SetInternalStrmHandler 注入进程内 /api/strm Handler；热更新时同步到当前 Proxy。
func (m *Manager) SetInternalStrmHandler(h http.HandlerFunc) {
	m.mu.Lock()
	m.internalStrm = h
	proxy := m.proxy
	m.mu.Unlock()
	if proxy != nil {
		proxy.SetInternalStrmHandler(h)
	}
}

// SetExternalPlayers 热更新外部播放器开关：proxy 在跑则就地更新（原子），
// 未跑则仅记录，待下次 Start 生效。
func (m *Manager) SetExternalPlayers(enabled bool) {
	m.mu.Lock()
	m.externalPlayerEnabled = enabled
	proxy := m.proxy
	m.mu.Unlock()
	if proxy != nil {
		proxy.SetExternalPlayers(enabled)
	}
}

// StopAll 方便全局关闭时调用（context.Background 超时 5s）
func (m *Manager) StopAll() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = m.Stop(ctx)
}

// Status 返回当前运行状态（线程安全）
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Status{
		Running:               m.server != nil,
		Addr:                  m.addr,
		ListenAddr:            m.listenAddr,
		AllowIPv6:             m.allowIPv6,
		EmbyURL:               m.embyURL,
		ExternalPlayerEnabled: m.externalPlayerEnabled,
		StartedAt:             m.startedAt,
	}
}
