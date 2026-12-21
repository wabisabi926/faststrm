package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wabisabi926/faststrm/internal/web"
)

func upstreamPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}
	port := 0
	if _, err := fmt.Sscanf(u.Port(), "%d", &port); err != nil || port <= 0 {
		t.Fatalf("unexpected upstream port: %q", u.Port())
	}
	return port
}

func TestGatewayHandlerStripsPrefixAndForwardsHeaders(t *testing.T) {
	var gotPath, gotQuery, gotPrefix, gotUID, gotAdmin, gotHost string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotPrefix = r.Header.Get(gatewayPrefixHeader)
		gotUID = r.Header.Get("X-Trim-Userid")
		gotAdmin = r.Header.Get("X-Trim-Isadmin")
		gotHost = r.Host
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()

	h := newGatewayHandler("/app/faststrm", upstreamPort(t, upstream))
	req := httptest.NewRequest(http.MethodGet, "http://nas.example/app/faststrm/api/tasks?limit=1", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	req.Header.Set("X-Trim-Isadmin", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if gotPath != "/api/tasks" || gotQuery != "limit=1" {
		t.Fatalf("upstream got path=%q query=%q", gotPath, gotQuery)
	}
	if gotPrefix != "/app/faststrm/" {
		t.Fatalf("gateway prefix header = %q", gotPrefix)
	}
	if gotUID != "1000" || gotAdmin != "true" {
		t.Fatalf("X-Trim headers not forwarded: uid=%q admin=%q", gotUID, gotAdmin)
	}
	if gotHost != "nas.example" {
		t.Fatalf("Host = %q, want original nas.example", gotHost)
	}
}

func TestGatewayHandlerRootMapsToRoot(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
	}))
	defer upstream.Close()

	h := newGatewayHandler("/app/faststrm", upstreamPort(t, upstream))
	req := httptest.NewRequest(http.MethodGet, "http://nas.example/app/faststrm", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if gotPath != "/" {
		t.Fatalf("path = %q, want /", gotPath)
	}
}

func TestGatewayHandlerRejectsNonPrefix(t *testing.T) {
	var called int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&called, 1)
	}))
	defer upstream.Close()

	h := newGatewayHandler("/app/faststrm", upstreamPort(t, upstream))
	for _, p := range []string{"/api/tasks", "/app/faststrmfoo/api/tasks", "/app/other"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://nas.example"+p, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("path %q status = %d, want 404", p, rec.Code)
		}
	}
	if atomic.LoadInt32(&called) != 0 {
		t.Fatal("upstream should not be called for non-prefix paths")
	}
}

func TestGatewayHandlerInjectsGatewayBaseIntoSPA(t *testing.T) {
	upstream := httptest.NewServer(web.SPAHandler())
	defer upstream.Close()

	h := newGatewayHandler("/app/faststrm", upstreamPort(t, upstream))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://nas.example/app/faststrm/login", nil)
	h.ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(string(body), `<base href="/app/faststrm/">`) {
		t.Fatalf("body missing gateway base tag: %s", string(body[:min(len(body), 300)]))
	}

	// 直连根路径（不经过网关）注入根 base
	rec2 := httptest.NewRecorder()
	web.SPAHandler()(rec2, httptest.NewRequest(http.MethodGet, "http://nas.example/login", nil))
	if !strings.Contains(rec2.Body.String(), `<base href="/">`) {
		t.Fatalf("direct root missing root base")
	}
}

func TestGatewayHandlerConcurrentRequests(t *testing.T) {
	var hits int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&hits, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	h := newGatewayHandler("/app/faststrm", upstreamPort(t, upstream))
	const workers, perWorker = 20, 10
	var wg sync.WaitGroup
	errs := make(chan string, workers*perWorker)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "http://nas.example/app/faststrm/api/health", nil)
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					errs <- fmt.Sprintf("status=%d", rec.Code)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	if got := atomic.LoadInt64(&hits); got != workers*perWorker {
		t.Fatalf("hits = %d, want %d", got, workers*perWorker)
	}
}

func TestStartGatewaySocketServesUnixHTTP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test skipped on Windows")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("path=" + r.URL.Path))
	}))
	defer upstream.Close()

	socketPath := filepath.Join(t.TempDir(), "app.sock")
	srv, err := startGatewaySocket(socketPath, "/app/faststrm", upstreamPort(t, upstream))
	if err != nil {
		t.Fatalf("startGatewaySocket: %v", err)
	}
	defer stopGatewaySocket(srv, socketPath)

	info, err := os.Stat(socketPath)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if info.Mode().Perm() != 0o666 {
		t.Fatalf("socket mode = %o, want 666", info.Mode().Perm())
	}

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
	if _, err := startGatewaySocket(path, "/app/faststrm", 1); err == nil {
		t.Fatal("expected error when socket path is a regular file")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "keep" {
		t.Fatalf("regular file should not be removed, body=%q", string(data))
	}
}

func TestStartGatewaySocketRefusesActiveSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test skipped on Windows")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer upstream.Close()

	path := filepath.Join(t.TempDir(), "app.sock")
	srv, err := startGatewaySocket(path, "/app/faststrm", upstreamPort(t, upstream))
	if err != nil {
		t.Fatalf("first startGatewaySocket: %v", err)
	}
	defer stopGatewaySocket(srv, path)

	if _, err := startGatewaySocket(path, "/app/faststrm", upstreamPort(t, upstream)); err == nil {
		t.Fatal("expected error when socket is already served by another instance")
	}
}
