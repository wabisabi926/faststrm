package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/embyproxy"
	"github.com/wabisabi926/faststrm/internal/service/store"
)

func freeHandlerTCP4Port(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestEmbyProxySettingsLifecycle(t *testing.T) {
	dir := t.TempDir()
	ss := store.NewSettingsStore("contract_salt_32b_padding_________", dir)
	if err := ss.SaveSettings(model.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	mgr := embyproxy.NewManager()
	defer mgr.StopAll()
	deps := EmbyDeps{SettingsStore: ss, EmbyProxyManager: mgr}
	port := freeHandlerTCP4Port(t)

	post := func(body string) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/emby/settings", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		HandleEmbySettingsPOST(deps)(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s status=%d body=%s", body, rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v body=%s", err, rec.Body.String())
		}
		if pe, _ := resp["proxyError"].(string); pe != "" {
			t.Fatalf("POST %s proxyError=%s", body, pe)
		}
		return resp
	}

	base := fmt.Sprintf(`{"url":"http://127.0.0.1:9","proxyPort":%d`, port)
	post(base + `,"proxyAllowIPv6":false}`)
	if st := mgr.Status(); !st.Running || st.AllowIPv6 {
		t.Fatalf("enable failed: %+v", st)
	}

	post(`{"url":"http://127.0.0.1:9","proxyPort":0}`)
	if mgr.Status().Running {
		t.Fatal("disable failed: still running")
	}

	post(base + `}`)
	if st := mgr.Status(); !st.Running {
		t.Fatalf("re-enable failed: %+v", st)
	}

	post(base + `,"proxyAllowIPv6":true}`)
	if st := mgr.Status(); !st.Running || !st.AllowIPv6 {
		t.Fatalf("enable IPv6 failed: %+v", st)
	}

	post(base + `,"proxyAllowIPv6":false}`)
	if st := mgr.Status(); !st.Running || st.AllowIPv6 {
		t.Fatalf("disable IPv6 failed: %+v", st)
	}

	// 设置持久化：重新读取应当保留最终值
	saved, err := ss.ReadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Emby.ProxyPort != port || saved.Emby.ProxyAllowIPv6 {
		t.Fatalf("persisted settings mismatch: port=%d allowIPv6=%v", saved.Emby.ProxyPort, saved.Emby.ProxyAllowIPv6)
	}
}
