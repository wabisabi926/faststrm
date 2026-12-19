package embyproxy

import (
	"net"
	"strings"
	"testing"
)

func TestNormalizeProxyHost(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "0.0.0.0"},
		{"0.0.0.0", "0.0.0.0"},
		{" 0.0.0.0 ", "0.0.0.0"},
		{"::", "0.0.0.0"},
		{"[::]", "0.0.0.0"},
		{"127.0.0.1", "127.0.0.1"},
		{"192.168.1.10", "192.168.1.10"},
	}
	for _, c := range cases {
		if got := normalizeProxyHost(c.in); got != c.want {
			t.Errorf("normalizeProxyHost(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestListenProxyDefaultIPv4Only(t *testing.T) {
	ln, addr, err := listenProxy("0.0.0.0", 0, false)
	if err != nil {
		t.Fatalf("listenProxy allowIPv6=false: %v", err)
	}
	defer ln.Close()
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.IP.To4() == nil {
		t.Fatalf("expected IPv4 listener, got %s (%s)", addr, ln.Addr())
	}
	if !strings.HasPrefix(addr, "0.0.0.0:") {
		t.Fatalf("addr = %q, want 0.0.0.0:port", addr)
	}
}

func TestListenProxyAllowIPv6DualStack(t *testing.T) {
	ln, addr, err := listenProxy("0.0.0.0", 0, true)
	if err != nil {
		t.Skipf("IPv6 unavailable: %v", err)
	}
	defer ln.Close()
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.IP.To4() != nil {
		t.Fatalf("expected IPv6 listener, got %s (%s)", addr, ln.Addr())
	}
	if !strings.HasPrefix(addr, "[::]:") {
		t.Fatalf("addr = %q, want [::]:port", addr)
	}
}
