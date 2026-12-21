package embyproxy

import (
	"fmt"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"
)

func freeTCP4Port(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func dialCheck(addr, network string, wantOK bool) error {
	conn, err := net.DialTimeout(network, addr, 500*time.Millisecond)
	if err == nil {
		_ = conn.Close()
	}
	if wantOK && err != nil {
		return fmt.Errorf("%s %s should connect: %w", network, addr, err)
	}
	if !wantOK && err == nil {
		return fmt.Errorf("%s %s should NOT connect", network, addr)
	}
	return nil
}

func TestManagerStartWithOptionsIPv6Toggle(t *testing.T) {
	port := freeTCP4Port(t)
	mgr := NewManager()
	defer mgr.StopAll()
	embyURL := "http://127.0.0.1:9"
	portAddr := fmt.Sprintf("127.0.0.1:%d", port)
	ipv6Addr := fmt.Sprintf("[::1]:%d", port)

	// 1) 默认 IPv4-only
	if err := mgr.StartWithOptions("0.0.0.0", port, embyURL, false); err != nil {
		t.Fatalf("start IPv4-only: %v", err)
	}
	st := mgr.Status()
	if !st.Running || !strings.HasPrefix(st.ListenAddr, "0.0.0.0:") || st.AllowIPv6 {
		t.Fatalf("unexpected IPv4-only status: %+v", st)
	}
	if err := dialCheck(portAddr, "tcp4", true); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		if err := dialCheck(ipv6Addr, "tcp6", false); err != nil {
			t.Fatal(err)
		}
	}

	// 2) 热切换到 IPv6 双栈
	if err := mgr.StartWithOptions("0.0.0.0", port, embyURL, true); err != nil {
		t.Skipf("IPv6 unavailable on this host: %v", err)
	}
	st = mgr.Status()
	if !st.Running || !strings.HasPrefix(st.ListenAddr, "[::]:") || !st.AllowIPv6 {
		t.Fatalf("unexpected dual-stack status: %+v", st)
	}
	if err := dialCheck(portAddr, "tcp4", true); err != nil {
		t.Fatal(err)
	}
	if err := dialCheck(ipv6Addr, "tcp6", true); err != nil {
		t.Fatal(err)
	}

	// 3) 热切回 IPv4-only
	if err := mgr.StartWithOptions("0.0.0.0", port, embyURL, false); err != nil {
		t.Fatalf("switch back IPv4-only: %v", err)
	}
	st = mgr.Status()
	if !st.Running || !strings.HasPrefix(st.ListenAddr, "0.0.0.0:") || st.AllowIPv6 {
		t.Fatalf("unexpected status after switch back: %+v", st)
	}
	if err := dialCheck(portAddr, "tcp4", true); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		if err := dialCheck(ipv6Addr, "tcp6", false); err != nil {
			t.Fatal(err)
		}
	}

	// 4) 停服后可重新绑定同一端口
	mgr.StopAll()
	if mgr.Status().Running {
		t.Fatal("manager still running after StopAll")
	}
	if err := mgr.StartWithOptions("0.0.0.0", port, embyURL, false); err != nil {
		t.Fatalf("restart after stop: %v", err)
	}
}
