package strm

import "testing"

func TestIsUnusablePrefix(t *testing.T) {
	unusable := []string{
		"",
		"   ",
		"http://0.0.0.0:8090",
		"http://127.0.0.1:8090",
		"http://127.0.1.1:8090",
		"http://localhost:8090",
		"http://LOCALHOST:8090",
		"http://[::]:8090",
		"not-a-url",
		"/api/strm",
	}
	for _, p := range unusable {
		if !IsUnusablePrefix(p) {
			t.Fatalf("IsUnusablePrefix(%q) = false, want true", p)
		}
	}

	usable := []string{
		"http://192.168.1.10:8090",
		"http://10.0.0.5:8090",
		"https://media.example.com",
		"https://media.example.com:8443/faststrm",
		"http://172.16.3.4",
		"http://[240e:1234:5678::1]:8090",
		"https://[2001:db8::10]:8443",
	}
	for _, p := range usable {
		if IsUnusablePrefix(p) {
			t.Fatalf("IsUnusablePrefix(%q) = true, want false", p)
		}
	}
}

func TestResolveStrmPrefix_PrefersFirstUsable(t *testing.T) {
	got, source := ResolveStrmPrefix([]string{
		"",
		"http://0.0.0.0:8090",
		"https://media.example.com/",
		"http://192.168.1.10:8090",
	}, 8090)
	if source != "configured" {
		t.Fatalf("source = %q, want configured", source)
	}
	if got != "https://media.example.com" {
		t.Fatalf("prefix = %q, want https://media.example.com (trailing slash trimmed)", got)
	}
}

func TestResolveStrmPrefix_ConfiguredIPv6Kept(t *testing.T) {
	got, source := ResolveStrmPrefix([]string{"http://[240e:1234::1]:8090/"}, 8090)
	if source != "configured" {
		t.Fatalf("source = %q, want configured", source)
	}
	if got != "http://[240e:1234::1]:8090" {
		t.Fatalf("prefix = %q, want bracketed IPv6 prefix", got)
	}
}

func TestResolveStrmPrefix_NeverAutoDetectsIPv6(t *testing.T) {
	// 不再自动探测公网 IPv6：未配置可用前缀时只允许 LAN IPv4 兜底或 unresolved，
	// 绝不能返回 auto_ipv6 或任何 IPv6 字面量前缀。
	got, source := ResolveStrmPrefix([]string{"http://0.0.0.0:8090"}, 8090)
	switch source {
	case "auto_lan_ip":
		if got == "" || IsUnusablePrefix(got) {
			t.Fatalf("auto LAN prefix must be usable, got %q", got)
		}
	case "unresolved":
		if got != "" {
			t.Fatalf("unresolved must return empty prefix, got %q", got)
		}
	default:
		t.Fatalf("unexpected source %q (auto IPv6 fallback must be removed)", source)
	}
	if IsIPv6LiteralURL(got) {
		t.Fatalf("resolved prefix must not be an IPv6 literal: %q", got)
	}
}

func TestIsIPv6LiteralURL(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"http://[240e:1234::1]:8090", true},
		{"https://[2001:db8::10]:8443/path", true},
		{"http://192.168.1.10:8090", false},
		{"http://nas.local:8090", false},
		{"https://media.example.com", false},
		{"", false},
		{"garbage", false},
	}
	for _, tc := range cases {
		if got := IsIPv6LiteralURL(tc.in); got != tc.want {
			t.Fatalf("IsIPv6LiteralURL(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIsVirtualInterfaceName(t *testing.T) {
	virtual := []string{"docker0", "veth1234", "br-abcdef", "virbr0", "vmnet8", "tailscale0", "wg0", "lo"}
	for _, n := range virtual {
		if !isVirtualInterfaceName(n) {
			t.Fatalf("isVirtualInterfaceName(%q) = false, want true", n)
		}
	}
	physical := []string{"eth0", "enp3s0", "wlan0", "bond0", "br0"}
	for _, n := range physical {
		if isVirtualInterfaceName(n) {
			t.Fatalf("isVirtualInterfaceName(%q) = true, want false", n)
		}
	}
}

func TestDetectLANIP(t *testing.T) {
	ip := DetectLANIP()
	if ip == "" {
		t.Skip("no LAN IPv4 address on this host")
	}
	if IsUnusablePrefix("http://" + ip + ":8090") {
		t.Fatalf("DetectLANIP returned unusable IP %q", ip)
	}
}

func TestPortFromBaseURL(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"http://0.0.0.0:9000", 9000},
		{"http://192.168.1.10:18080", 18080},
		{"https://media.example.com", defaultServicePort},
		{"", defaultServicePort},
		{"garbage", defaultServicePort},
	}
	for _, tc := range cases {
		if got := PortFromBaseURL(tc.in); got != tc.want {
			t.Fatalf("PortFromBaseURL(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
