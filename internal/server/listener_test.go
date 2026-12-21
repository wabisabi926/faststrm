package server

import (
	"net"
	"testing"
)

func TestResolveMainListenHost(t *testing.T) {
	cases := []struct {
		name      string
		host      string
		allowIPv6 bool
		wantHost  string
		wantIPv6  bool
		wantSrc   string
	}{
		{"empty_default_ipv4", "", false, "0.0.0.0", false, "settings"},
		{"wildcard_v4_ipv4", "0.0.0.0", false, "0.0.0.0", false, "settings"},
		{"wildcard_v6_ipv4", "::", false, "0.0.0.0", false, "settings"},
		{"wildcard_bracket_ipv4", "[::]", false, "0.0.0.0", false, "settings"},
		{"empty_switch_on", "", true, "[::]", true, "settings"},
		{"wildcard_v4_switch_on", "0.0.0.0", true, "[::]", true, "settings"},
		{"wildcard_v6_switch_on", "::", true, "[::]", true, "settings"},
		{"specific_v4_switch_ignored", "127.0.0.1", true, "127.0.0.1", false, "env"},
		{"specific_v6_gets_brackets", "::1", false, "[::1]", true, "env"},
		{"specific_v6_already_bracketed", "[::1]", true, "[::1]", true, "env"},
		{"specific_ipv4_switch_off", "192.168.1.10", false, "192.168.1.10", false, "env"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveMainListenHost(c.host, c.allowIPv6)
			if got.Host != c.wantHost || got.IPv6 != c.wantIPv6 || got.Source != c.wantSrc {
				t.Fatalf("resolveMainListenHost(%q, %v) = %+v, want host=%q ipv6=%v source=%q",
					c.host, c.allowIPv6, got, c.wantHost, c.wantIPv6, c.wantSrc)
			}
		})
	}
}

func TestNormalizeGatewayPrefix(t *testing.T) {
	cases := map[string]string{
		"":                "/app/faststrm",
		"/":               "/app/faststrm",
		"/app/faststrm":   "/app/faststrm",
		"/app/faststrm/":  "/app/faststrm",
		"app/faststrm":    "/app/faststrm",
		"  /app/custom/ ": "/app/custom",
		// 非法字符（如被 shell 路径转换污染成 C:/...）回退默认前缀
		"/C:/Users/x/app/faststrm": "/app/faststrm",
		"/app/../etc":              "/app/faststrm",
		"/app//faststrm":           "/app/faststrm",
	}
	for in, want := range cases {
		if got := normalizeGatewayPrefix(in); got != want {
			t.Errorf("normalizeGatewayPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestListenMainIPv4Only(t *testing.T) {
	ln, err := listenMain(mainListenPlan{Host: "0.0.0.0", IPv6: false, Source: "settings"}, 0)
	if err != nil {
		t.Fatalf("listenMain: %v", err)
	}
	defer ln.Close()

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("addr type = %T, want *net.TCPAddr", ln.Addr())
	}
	if tcpAddr.IP.To4() == nil {
		t.Fatalf("listener is not IPv4: %v", tcpAddr.IP)
	}
	port := tcpAddr.Port
	// IPv4 回环可连
	if c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", itoa(port))); err != nil {
		t.Fatalf("dial 127.0.0.1 failed: %v", err)
	} else {
		_ = c.Close()
	}
	// IPv6 回环不可连
	if c, err := net.Dial("tcp6", net.JoinHostPort("::1", itoa(port))); err == nil {
		_ = c.Close()
		t.Fatal("IPv4-only listener should not accept IPv6 connections")
	}
}

func TestListenMainDualStack(t *testing.T) {
	if !supportsIPv6Loopback() {
		t.Skip("IPv6 loopback not available")
	}
	ln, err := listenMain(mainListenPlan{Host: "[::]", IPv6: true, Source: "settings"}, 0)
	if err != nil {
		t.Fatalf("listenMain: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	for _, network := range []string{"tcp4", "tcp6"} {
		host := "127.0.0.1"
		if network == "tcp6" {
			host = "::1"
		}
		c, err := net.Dial(network, net.JoinHostPort(host, itoa(port)))
		if err != nil {
			t.Fatalf("dual-stack listener should accept %s: %v", network, err)
		}
		_ = c.Close()
	}
}

func supportsIPv6Loopback() bool {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
