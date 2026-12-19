package server

import (
	"net"
	"net/http"
	"testing"
)

func TestShouldUseIPv4Listener(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"", true},
		{"0.0.0.0", true},
		{" 0.0.0.0 ", true},
		{"127.0.0.1", false},
		{"::", false},
		{"[::]", false},
	}
	for _, c := range cases {
		if got := shouldUseIPv4Listener(c.host); got != c.want {
			t.Errorf("shouldUseIPv4Listener(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

func TestNewIPv4HTTPServerBindsIPv4Only(t *testing.T) {
	srv, ln, err := newIPv4HTTPServer("0.0.0.0", 0, http.NotFoundHandler())
	if err != nil {
		t.Fatalf("newIPv4HTTPServer: %v", err)
	}
	defer func() {
		_ = srv.Close()
		_ = ln.Close()
	}()

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("addr type = %T, want *net.TCPAddr", ln.Addr())
	}
	if tcpAddr.IP.To4() == nil {
		t.Fatalf("listener is not IPv4: %v", tcpAddr.IP)
	}
}
