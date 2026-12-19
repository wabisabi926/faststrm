package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wabisabi926/faststrm/internal/web"
	"github.com/wabisabi926/faststrm/pkg/logger"
)

const gatewayPrefix = "/app/faststrm"

type gatewayContextKey struct{}

type gatewayIdentity struct {
	UID        string
	Username   string
	IsAdmin    bool
	FromSocket bool
}

// withGatewayIdentity 记录来自 Unix Socket 网关入口的身份上下文。
// TCP 入口不会设置该 context，因此无法通过请求头伪造网关身份。
func withGatewayIdentity(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, gatewayContextKey{}, gatewayIdentity{
		UID:        strings.TrimSpace(r.Header.Get("X-Trim-Userid")),
		Username:   strings.TrimSpace(r.Header.Get("X-Trim-Username")),
		IsAdmin:    strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Trim-Isadmin")), "true"),
		FromSocket: true,
	})
}

func gatewayIdentityFromContext(ctx context.Context) (gatewayIdentity, bool) {
	if ctx == nil {
		return gatewayIdentity{}, false
	}
	v, ok := ctx.Value(gatewayContextKey{}).(gatewayIdentity)
	return v, ok
}

// gatewayHandler 仅挂在 Unix Socket 上，处理飞牛统一网关转发的 /app/faststrm/* 请求。
// 网关会保留 /app/{appname} 前缀；这里剥离前缀后复用现有 API/SPA 路由。
func gatewayHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != gatewayPrefix && !strings.HasPrefix(r.URL.Path, gatewayPrefix+"/") {
			http.NotFound(w, r)
			return
		}
		relative := strings.TrimPrefix(r.URL.Path, gatewayPrefix)
		if relative == "" {
			relative = "/"
		}
		clone := r.Clone(withGatewayIdentity(r.Context(), r))
		clone.URL.Path = relative
		clone.URL.RawPath = ""
		clone.RequestURI = relative
		if clone.URL.RawQuery != "" {
			clone.RequestURI += "?" + clone.URL.RawQuery
		}
		// SPA 按入口注入 <base href="/app/faststrm/">，保证相对静态资源落在网关前缀下。
		clone = clone.WithContext(web.WithGatewayBase(clone.Context(), gatewayPrefix+"/"))
		next.ServeHTTP(w, clone)
	})
}

// startGatewaySocket 启动只监听 Unix Socket 的统一网关入口。
// 失败只记录 warning，不影响 8090/8097 主服务。
func startGatewaySocket(socketPath string, restHandler http.Handler) (*http.Server, error) {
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
	// 仅 owner 可连接：网关以系统服务身份访问；避免本机其他用户伪造 X-Trim-* 身份。
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(socketPath)
		return nil, fmt.Errorf("chmod gateway socket: %w", err)
	}

	srv := &http.Server{
		Handler:           gatewayHandler(restHandler),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.S().Warnf("[Gateway] unix socket serve stopped: %v", err)
		}
	}()
	return srv, nil
}

func stopGatewaySocket(srv *http.Server, socketPath string) {
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if socketPath != "" {
		_ = os.Remove(socketPath)
	}
}
