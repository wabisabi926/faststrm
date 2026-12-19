package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wabisabi926/faststrm/internal/web"
)

func TestGatewayHandlerStripsPrefixAndCapturesIdentity(t *testing.T) {
	var gotPath string
	var gotIdentity gatewayIdentity
	var hasIdentity bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotIdentity, hasIdentity = gatewayIdentityFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodGet, "http://nas/app/faststrm/api/tasks?limit=1", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	req.Header.Set("X-Trim-Username", "admin")
	req.Header.Set("X-Trim-Isadmin", "true")
	rec := httptest.NewRecorder()
	gatewayHandler(next).ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if gotPath != "/api/tasks" {
		t.Fatalf("stripped path = %q, want /api/tasks", gotPath)
	}
	if !hasIdentity || !gotIdentity.FromSocket || gotIdentity.UID != "1000" || gotIdentity.Username != "admin" || !gotIdentity.IsAdmin {
		t.Fatalf("gateway identity = %+v, has=%v", gotIdentity, hasIdentity)
	}
}

func TestGatewayHandlerRootMapsToIndex(t *testing.T) {
	var gotPath string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
	})
	req := httptest.NewRequest(http.MethodGet, "http://nas/app/faststrm", nil)
	gatewayHandler(next).ServeHTTP(httptest.NewRecorder(), req)
	if gotPath != "/" {
		t.Fatalf("path = %q, want /", gotPath)
	}
}

func TestGatewayHandlerRejectsNonPrefix(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	req := httptest.NewRequest(http.MethodGet, "http://nas/api/tasks", nil)
	rec := httptest.NewRecorder()
	gatewayHandler(next).ServeHTTP(rec, req)
	if called {
		t.Fatal("next handler should not be called for non-prefix path")
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGatewayHandlerInjectsGatewayBaseIntoSPA(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://nas/app/faststrm/login", nil)
	rec := httptest.NewRecorder()
	gatewayHandler(web.SPAHandler()).ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(string(body), `<base href="/app/faststrm/">`) {
		t.Fatalf("body missing gateway base tag: %s", string(body[:min(len(body), 300)]))
	}
}

func TestTCPRequestHasNoGatewayIdentity(t *testing.T) {
	// 模拟 8090 直连：不经过 gatewayHandler，不应产生可信网关身份。
	req := httptest.NewRequest(http.MethodGet, "http://nas:8090/api/tasks", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	req.Header.Set("X-Trim-Isadmin", "true")
	if _, ok := gatewayIdentityFromContext(req.Context()); ok {
		t.Fatal("direct TCP request must not have gateway identity")
	}
}

func TestStartGatewaySocketServesUnixHTTP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test skipped on Windows")
	}
	socketPath := filepath.Join(t.TempDir(), "app.sock")
	rest := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("path=" + r.URL.Path))
	})
	srv, err := startGatewaySocket(socketPath, rest)
	if err != nil {
		t.Fatalf("startGatewaySocket: %v", err)
	}
	defer stopGatewaySocket(srv, socketPath)

	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
			},
		},
	}
	resp, err := client.Get("http://unix/app/faststrm/health")
	if err != nil {
		t.Fatalf("GET via unix socket: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "path=/health" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, string(body))
	}
}

func TestStartGatewaySocketRefusesRegularFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test skipped on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "app.sock")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := startGatewaySocket(path, http.NotFoundHandler()); err == nil {
		t.Fatal("expected error when socket path is a regular file")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "keep" {
		t.Fatalf("regular file should not be removed, body=%q", string(data))
	}
}
