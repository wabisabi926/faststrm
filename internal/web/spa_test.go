package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSPAHandlerRootInjectsRootBase(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	SPAHandler()(rec, req)
	if !strings.Contains(rec.Body.String(), `<base href="/">`) {
		t.Fatalf("body missing root base: %s", rec.Body.String())
	}
}

func TestSPAHandlerGatewayInjectsGatewayBase(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.Header.Set(gatewayPrefixHeader, "/app/faststrm/")
	SPAHandler()(rec, req)
	if !strings.Contains(rec.Body.String(), `<base href="/app/faststrm/">`) {
		t.Fatalf("body missing gateway base: %s", rec.Body.String())
	}
}

func TestSPAHandlerIgnoresInvalidGatewayBaseHeader(t *testing.T) {
	for _, bad := range []string{
		"/app/faststrm",
		"app/faststrm/",
		"/app/../etc/",
		`/app/x"><script>alert(1)</script>/`,
		"/app//faststrm/",
		"/app/faststrm/x y/",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.Header.Set(gatewayPrefixHeader, bad)
		SPAHandler()(rec, req)
		if !strings.Contains(rec.Body.String(), `<base href="/">`) {
			t.Fatalf("bad header %q should fall back to root base", bad)
		}
		if strings.Contains(rec.Body.String(), "script>alert") {
			t.Fatalf("bad header %q injected into html", bad)
		}
	}
}

func TestSPAHandlerUnknownAPIReturnsJSON404(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/not-exists", nil)
	SPAHandler()(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "API route not found") {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
}

func TestSPAHandlerLegacyFsGetReturnsGone(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/fs/get?account=a&pickcode=b", nil)
	SPAHandler()(rec, req)
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "LEGACY_ENDPOINT_REMOVED") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestSPAHandlerFallsBackToIndex(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/library", nil)
	SPAHandler()(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<div id=\"root\">") {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
}
