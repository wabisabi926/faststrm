package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/embyproxy"
	"github.com/wabisabi926/faststrm/internal/service/store"
)

// freeHandlerTCP4Port 预留一个 0.0.0.0 通配空闲端口（与 manager 监听地址一致）。
// 注意：释放后到真正绑定之间存在 TOCTOU 窗口，并发测试可能抢占同一端口，
// 调用方需要对 "address already in use" 做重试（见 TestEmbyProxySettingsLifecycle）。
func freeHandlerTCP4Port(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestEmbyProxySettingsLifecycle(t *testing.T) {
	// go test ./... 会并行运行多个包的测试，空闲端口可能在重启用之间被其他包抢占；
	// 这里仅在端口冲突时换端口重试，其他错误直接失败。
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		err := runEmbyProxySettingsLifecycle(t)
		if err == nil {
			return
		}
		if !strings.Contains(err.Error(), "address already in use") {
			t.Fatal(err)
		}
		lastErr = err
	}
	t.Fatalf("emby proxy lifecycle failed after retries: %v", lastErr)
}

func runEmbyProxySettingsLifecycle(t *testing.T) error {
	t.Helper()
	dir := t.TempDir()
	ss := store.NewSettingsStore("contract_salt_32b_padding_________", dir)
	if err := ss.SaveSettings(model.DefaultSettings()); err != nil {
		return err
	}
	mgr := embyproxy.NewManager()
	defer mgr.StopAll()
	deps := EmbyDeps{SettingsStore: ss, EmbyProxyManager: mgr}
	port := freeHandlerTCP4Port(t)

	post := func(body string) (map[string]any, error) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/emby/settings", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		HandleEmbySettingsPOST(deps)(rec, req)
		if rec.Code != http.StatusOK {
			return nil, fmt.Errorf("POST %s status=%d body=%s", body, rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			return nil, fmt.Errorf("decode response: %v body=%s", err, rec.Body.String())
		}
		if pe, _ := resp["proxyError"].(string); pe != "" {
			return resp, fmt.Errorf("POST %s proxyError=%s", body, pe)
		}
		return resp, nil
	}

	base := fmt.Sprintf(`{"url":"http://127.0.0.1:9","proxyPort":%d`, port)
	if _, err := post(base + `,"proxyAllowIPv6":false}`); err != nil {
		return err
	}
	if st := mgr.Status(); !st.Running || st.AllowIPv6 {
		return fmt.Errorf("enable failed: %+v", st)
	}

	if _, err := post(`{"url":"http://127.0.0.1:9","proxyPort":0}`); err != nil {
		return err
	}
	if mgr.Status().Running {
		return fmt.Errorf("disable failed: still running")
	}

	if _, err := post(base + `}`); err != nil {
		return err
	}
	if st := mgr.Status(); !st.Running {
		return fmt.Errorf("re-enable failed: %+v", st)
	}

	if _, err := post(base + `,"proxyAllowIPv6":true}`); err != nil {
		return err
	}
	if st := mgr.Status(); !st.Running || !st.AllowIPv6 {
		return fmt.Errorf("enable IPv6 failed: %+v", st)
	}

	if _, err := post(base + `,"proxyAllowIPv6":false}`); err != nil {
		return err
	}
	if st := mgr.Status(); !st.Running || st.AllowIPv6 {
		return fmt.Errorf("disable IPv6 failed: %+v", st)
	}

	// 设置持久化：重新读取应当保留最终值
	saved, err := ss.ReadSettings()
	if err != nil {
		return err
	}
	if saved.Emby.ProxyPort != port || saved.Emby.ProxyAllowIPv6 {
		return fmt.Errorf("persisted settings mismatch: port=%d allowIPv6=%v", saved.Emby.ProxyPort, saved.Emby.ProxyAllowIPv6)
	}
	return nil
}
