package server

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// shouldUseIPv4Listener 对默认通配监听强制走 tcp4。
// 这样即使外部环境变量/运行库行为变化，也不会意外绑定 [::]:PORT。
func shouldUseIPv4Listener(host string) bool {
	h := strings.TrimSpace(host)
	return h == "" || h == "0.0.0.0"
}

func newIPv4HTTPServer(host string, port int, handler http.Handler) (*http.Server, net.Listener, error) {
	if strings.TrimSpace(host) == "" {
		host = "0.0.0.0"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("listen tcp4 %s: %w", addr, err)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv, ln, nil
}
