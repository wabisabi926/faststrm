package strm

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// 默认服务端口（与 config 中的默认监听端口保持一致）
const defaultServicePort = 8090

// IsUnusablePrefix 判断 STRM 前缀是否无法被其他设备使用。
//
// 命中以下任一情况返回 true：
//   - 空串
//   - 无法解析为 URL，或缺少 host
//   - host 为 0.0.0.0 / :: / 127.0.0.1 / 127.x.x.x / localhost
//
// 为什么需要这个判断：默认配置 SERVER_HOST=0.0.0.0 且 strmPrefix 为空时，
// 兜底 baseURL 会拼成 http://0.0.0.0:8090，写进 STRM 后除本机外都无法播放。
// 这类前缀必须在生成前就拦下来，而不是等用户播放失败再排查。
func IsUnusablePrefix(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return true
	}
	return isLoopbackHost(u.Hostname())
}

// isLoopbackHost 判断 host 是否为回环/未指定地址
func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "", "0.0.0.0", "::", "[::]", "localhost":
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
}

// isVirtualInterfaceName 判断是否为容器/虚拟机/隧道等虚拟网卡名。
// 这些网卡的地址（如 docker0 的 172.17.0.1）不能代表局域网访问地址。
func isVirtualInterfaceName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	for _, prefix := range []string{
		"docker", "veth", "br-", "virbr", "vmnet", "vboxnet",
		"tun", "tap", "utun", "tailscale", "wg", "zt", "lo",
	} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

func isUsableLANIPv4(ip net.IP) bool {
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() && !ip4.IsUnspecified()
}

// defaultRouteIPv4 通过一次不发送数据的 UDP "连接" 让内核选出默认路由出口 IPv4。
// 无默认路由（如离线环境）时返回空串。
func defaultRouteIPv4() string {
	conn, err := net.DialTimeout("udp4", "223.5.5.5:53", 300*time.Millisecond)
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || !isUsableLANIPv4(addr.IP) {
		return ""
	}
	return addr.IP.To4().String()
}

// DetectLANIP 返回本机首个可用的非回环 IPv4 地址；无可用网卡时返回空串。
//
// 用于在用户未配置 strmPrefix 时给出一个「至少局域网内可播」的兜底地址，
// 避免直接写入 0.0.0.0。优先采用默认路由出口地址，其次遍历物理网卡并跳过
// docker/veth/虚拟机等虚拟网卡，避免多网卡 NAS 上选到容器网桥地址。
func DetectLANIP() string {
	if ip := defaultRouteIPv4(); ip != "" {
		return ip
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			if isVirtualInterfaceName(iface.Name) {
				continue
			}
			addrs, aerr := iface.Addrs()
			if aerr != nil {
				continue
			}
			for _, a := range addrs {
				ipnet, ok := a.(*net.IPNet)
				if !ok || !isUsableLANIPv4(ipnet.IP) {
					continue
				}
				return ipnet.IP.To4().String()
			}
		}
	}
	// 兜底：接口枚举失败时退回原始扫描
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || !isUsableLANIPv4(ipnet.IP) {
			continue
		}
		return ipnet.IP.To4().String()
	}
	return ""
}

// ResolveStrmPrefix 按优先级从候选列表里挑选可用的 STRM 前缀。
//
// 参数：
//   - candidates：按优先级排列的候选前缀（任务级 > 全局配置 > 请求 Host > baseURL）
//   - port：兜底使用内网 IP 时的端口；<=0 时使用 8090
//
// 返回值：
//   - prefix：可用前缀（已去除末尾 /）；无法解析时为空串
//   - source：命中来源，用于日志与排障
//     "configured" 命中候选；"auto_lan_ip" 使用本机内网 IP 兜底；"unresolved" 全部失败
//
// 注意：
//   - 本函数不会返回回环/0.0.0.0 前缀，宁可返回空让上层报错，
//     也不生成一个「看似成功、实则播不了」的 STRM。
//   - 不再自动探测公网 IPv6 写入前缀：国内家庭宽带 IPv6 前缀会随重拨/重启变化，
//     写入后很快失效；需要 IPv6 访问时请显式填写 DDNS 域名或固定地址。
func ResolveStrmPrefix(candidates []string, port int) (prefix string, source string) {
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if IsUnusablePrefix(c) {
			continue
		}
		return strings.TrimRight(c, "/"), "configured"
	}
	if ip := DetectLANIP(); ip != "" {
		if port <= 0 {
			port = defaultServicePort
		}
		return fmt.Sprintf("http://%s:%d", ip, port), "auto_lan_ip"
	}
	return "", "unresolved"
}

// PortFromBaseURL 从 baseURL 中提取端口，失败时返回默认端口。
// 供「baseURL 不可用但需要沿用其端口做内网兜底」的场景使用。
func PortFromBaseURL(baseURL string) int {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return defaultServicePort
	}
	if p := u.Port(); p != "" {
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return defaultServicePort
}

// IsIPv6LiteralURL 判断 URL 的 host 是否为 IPv6 字面量（如 http://[240e::1]:8090）。
// 用于保存设置时提示用户：IPv6 字面量在动态前缀环境下会失效，建议改用域名。
func IsIPv6LiteralURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.To4() == nil
}
