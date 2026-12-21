package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wabisabi926/faststrm/pkg/logger"
)

const (
	defaultGatewayPrefix = "/app/faststrm"
	// gatewayPrefixHeader 由 UDS 网关入口注入，后端 SPA 据此注入 <base href>。
	// 与 internal/web 中的常量保持一致。
	gatewayPrefixHeader = "X-FastStrm-Gateway-Prefix"
)

// normalizeGatewayPrefix 归一网关路径前缀：必须以 / 开头、不带末尾 /；
// 仅允许 [A-Za-z0-9/_-]（防止环境变量被 shell 路径转换/注入污染时拼出非法 base）。
func normalizeGatewayPrefix(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return defaultGatewayPrefix
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" || strings.Contains(p, "//") || strings.Contains(p, "..") {
		return defaultGatewayPrefix
	}
	for _, c := range p {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '/', c == '-', c == '_':
		default:
			return defaultGatewayPrefix
		}
	}
	return p
}

// gatewaySocketPathFromEnv 读取网关 Socket 路径。
// 兼容飞牛约定名 FNNAS_GATEWAY_SOCKET 与历史名 FASTSTRM_GATEWAY_SOCKET。
func gatewaySocketPathFromEnv() string {
	for _, key := range []string{"FNNAS_GATEWAY_SOCKET", "FASTSTRM_GATEWAY_SOCKET"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// gatewayPrefixFromEnv 读取网关路径前缀；缺省 /app/faststrm。
func gatewayPrefixFromEnv() string {
	for _, key := range []string{"FNNAS_GATEWAY_PREFIX", "FASTSTRM_GATEWAY_PREFIX"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return normalizeGatewayPrefix(v)
		}
	}
	return defaultGatewayPrefix
}

// newGatewayHandler 仅挂在 Unix Socket 上，处理飞牛统一网关转发的 /app/faststrm/* 请求。
//
// 实现要点：
//   - 网关会保留 /app/{appname} 前缀；这里校验并剥离前缀后，通过本机回环反代到主 HTTP 服务，
//     复用同一套路由，且不依赖 go-zero 仅供测试的 rest.Server.ServeHTTP（其每次请求都会重绑路由）；
//   - 注入 X-FastStrm-Gateway-Prefix 头，让后端 SPA 注入对应的 <base href>；
//   - FlushInterval=-1 保证 SSE 立即刷新；X-Trim-* 身份头随请求原样透传。
func newGatewayHandler(prefix string, targetPort int) http.Handler {
	prefix = normalizeGatewayPrefix(prefix)
	target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", targetPort)}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// 保留网关原始 Host，便于后端日志/外链生成
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Set(gatewayPrefixHeader, prefix+"/")
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			logger.S().Warnf("[Gateway] 反代到主服务失败: %v", err)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"gateway upstream unavailable"}`))
		},
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
			http.NotFound(w, r)
			return
		}
		relative := strings.TrimPrefix(r.URL.Path, prefix)
		if relative == "" {
			relative = "/"
		}
		clone := r.Clone(r.Context())
		clone.URL.Path = relative
		clone.URL.RawPath = ""
		clone.RequestURI = ""
		proxy.ServeHTTP(w, clone)
	})
}

// startGatewaySocket 启动只监听 Unix Socket 的统一网关入口。
// 失败只记录 warning，不影响主服务（8090/8097）。
func startGatewaySocket(socketPath, prefix string, targetPort int) (*http.Server, error) {
	if strings.TrimSpace(socketPath) == "" {
		return nil, nil
	}
	if !filepath.IsAbs(socketPath) {
		return nil, fmt.Errorf("gateway socket path must be absolute: %q", socketPath)
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o755); err != nil {
		return nil, fmt.Errorf("create gateway socket dir: %w", err)
	}
	if info, err := os.Lstat(socketPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("refuse to remove non-socket file: %s", socketPath)
		}
		// 若已有进程在监听，不抢占路径（避免双实例互踩）。
		if conn, derr := net.DialTimeout("unix", socketPath, 300*time.Millisecond); derr == nil {
			_ = conn.Close()
			return nil, fmt.Errorf("gateway socket already in use: %s", socketPath)
		}
		if err := os.Remove(socketPath); err != nil {
			return nil, fmt.Errorf("remove stale gateway socket: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen unix %s: %w", socketPath, err)
	}
	// 官方 HelloFnos 示例为 0666：飞牛网关进程身份不受应用控制，需允许其连接。
	// 当前网关身份（X-Trim-*）仅用于登录限速分桶，不参与鉴权。
	if err := os.Chmod(socketPath, 0o666); err != nil {
		_ = ln.Close()
		_ = os.Remove(socketPath)
		return nil, fmt.Errorf("chmod gateway socket: %w", err)
	}

	srv := &http.Server{
		Handler:           newGatewayHandler(prefix, targetPort),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.S().Warnf("[Gateway] unix socket serve stopped: %v", err)
		}
	}()
	return srv, nil
}

// stopGatewaySocket 优雅停服并清理 Socket 文件；SSE 长连接导致 Shutdown 超时时强制 Close 兜底。
func stopGatewaySocket(srv *http.Server, socketPath string) {
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
		cancel()
	}
	if socketPath != "" {
		_ = os.Remove(socketPath)
	}
}
