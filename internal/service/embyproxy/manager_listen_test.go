package embyproxy

import "testing"

func TestProxyListenHost(t *testing.T) {
	cases := []struct {
		in      string
		host    string
		network string
	}{
		{"", "0.0.0.0", "tcp4"},
		{"0.0.0.0", "0.0.0.0", "tcp4"},
		{" 0.0.0.0 ", "0.0.0.0", "tcp4"},
		{"127.0.0.1", "127.0.0.1", "tcp"},
		{"192.168.1.10", "192.168.1.10", "tcp"},
	}
	for _, c := range cases {
		host, network := proxyListenHost(c.in)
		if host != c.host || network != c.network {
			t.Errorf("proxyListenHost(%q) = (%q,%q), want (%q,%q)", c.in, host, network, c.host, c.network)
		}
	}
}
