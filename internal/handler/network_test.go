package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/netinfo"
	"github.com/wabisabi926/faststrm/internal/service/store"
)

func newSettingsStoreForTest(t *testing.T) *store.SettingsStore {
	t.Helper()
	dir := t.TempDir()
	settingsStore := store.NewSettingsStore("network_salt_32b_padding___________", dir)
	if err := settingsStore.SaveSettings(model.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	return settingsStore
}

func TestSettingsNetworkAllowWebIPv6Patch(t *testing.T) {
	prev := netinfo.Get()
	defer netinfo.Set(prev)
	netinfo.Set(netinfo.Snapshot{ListenAddr: "0.0.0.0:8090", IPv6: false, Source: "settings", Port: 8090})

	settingsStore := newSettingsStoreForTest(t)
	deps := EmbyDeps{SettingsStore: settingsStore}

	if st, _ := settingsStore.ReadSettings(); st.Network.AllowWebIPv6 {
		t.Fatal("default allowWebIPv6 should be false")
	}

	// 开启：保存成功且提示需重启生效
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader([]byte(`{"network":{"allowWebIPv6":true}}`)))
	req.Header.Set("Content-Type", "application/json")
	HandleSettingsPOST(deps)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"restartRequired":true`) {
		t.Fatalf("expected restartRequired=true, body=%s", rec.Body.String())
	}
	if st, _ := settingsStore.ReadSettings(); !st.Network.AllowWebIPv6 {
		t.Fatal("allowWebIPv6 should be true after patch")
	}

	// 未提交 network 时不得覆盖已有值
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader([]byte(`{"strmPrefix":"http://nas:8090"}`)))
	HandleSettingsPOST(deps)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	if st, _ := settingsStore.ReadSettings(); !st.Network.AllowWebIPv6 {
		t.Fatal("omitted network patch should preserve allowWebIPv6=true")
	}

	// 运行态已双栈后，再保存 false 应再次提示重启
	netinfo.Set(netinfo.Snapshot{ListenAddr: "[::]:8090", IPv6: true, Source: "settings", Port: 8090})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader([]byte(`{"network":{"allowWebIPv6":false}}`)))
	HandleSettingsPOST(deps)(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restartRequired":true`) {
		t.Fatalf("disable should require restart: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestNetworkStatusEndpoint(t *testing.T) {
	prev := netinfo.Get()
	defer netinfo.Set(prev)

	settingsStore := newSettingsStoreForTest(t)
	deps := EmbyDeps{SettingsStore: settingsStore}

	netinfo.Set(netinfo.Snapshot{ListenAddr: "0.0.0.0:8090", IPv6: false, Source: "settings", Port: 8090})
	rec := httptest.NewRecorder()
	HandleNetworkStatus(deps)(rec, httptest.NewRequest(http.MethodGet, "/api/network/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"listenAddr":"0.0.0.0:8090"`, `"allowWebIPv6":false`, `"effectiveIPv6":false`, `"restartRequired":false`, `"source":"settings"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}

	// 配置开启但未重启 → restartRequired=true
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader([]byte(`{"network":{"allowWebIPv6":true}}`)))
	HandleSettingsPOST(deps)(rec, req)
	rec = httptest.NewRecorder()
	HandleNetworkStatus(deps)(rec, httptest.NewRequest(http.MethodGet, "/api/network/status", nil))
	if !strings.Contains(rec.Body.String(), `"restartRequired":true`) {
		t.Fatalf("expected restartRequired=true after enabling without restart: %s", rec.Body.String())
	}

	// 重启后实际双栈 → restartRequired=false
	netinfo.Set(netinfo.Snapshot{ListenAddr: "[::]:8090", IPv6: true, Source: "settings", Port: 8090})
	rec = httptest.NewRecorder()
	HandleNetworkStatus(deps)(rec, httptest.NewRequest(http.MethodGet, "/api/network/status", nil))
	if !strings.Contains(rec.Body.String(), `"restartRequired":false`) || !strings.Contains(rec.Body.String(), `"effectiveIPv6":true`) {
		t.Fatalf("unexpected status after restart: %s", rec.Body.String())
	}

	// SERVER_HOST 指定具体地址时开关不生效
	netinfo.Set(netinfo.Snapshot{ListenAddr: "127.0.0.1:8090", IPv6: false, Source: "env", Port: 8090})
	rec = httptest.NewRecorder()
	HandleNetworkStatus(deps)(rec, httptest.NewRequest(http.MethodGet, "/api/network/status", nil))
	if !strings.Contains(rec.Body.String(), `"source":"env"`) || !strings.Contains(rec.Body.String(), `"restartRequired":false`) {
		t.Fatalf("env source should not require restart: %s", rec.Body.String())
	}
}

func TestEmbyProxyPortConflictWithMainPort(t *testing.T) {
	prev := netinfo.Get()
	defer netinfo.Set(prev)
	netinfo.Set(netinfo.Snapshot{ListenAddr: "0.0.0.0:8090", IPv6: false, Source: "settings", Port: 8090})

	settingsStore := newSettingsStoreForTest(t)
	deps := EmbyDeps{SettingsStore: settingsStore}

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/emby/settings", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		HandleEmbySettingsPOST(deps)(rec, req)
		return rec
	}

	rec := post(`{"proxyPort":8090}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "冲突") {
		t.Fatalf("proxyPort=8090 should be rejected: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = post(`{"proxyPort":8087}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxyPort=8087 should be accepted: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if st, _ := settingsStore.ReadSettings(); st.Emby.ProxyPort != 8087 {
		t.Fatalf("proxyPort=%d, want 8087", st.Emby.ProxyPort)
	}
}

func TestLoginClientKeyGatewayAndDirect(t *testing.T) {
	mk := func(remote, uid string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
		req.RemoteAddr = remote
		if uid != "" {
			req.Header.Set("X-Trim-Userid", uid)
		}
		return req
	}

	if got := loginClientKey(mk("127.0.0.1:40000", "1000")); got != "gw:1000" {
		t.Fatalf("gateway loopback key = %q, want gw:1000", got)
	}
	if got := loginClientKey(mk("127.0.0.1:40001", "1001")); got != "gw:1001" {
		t.Fatalf("gateway loopback key = %q, want gw:1001", got)
	}
	if got := loginClientKey(mk("[::1]:40000", "1002")); got != "gw:1002" {
		t.Fatalf("gateway ipv6 loopback key = %q, want gw:1002", got)
	}
	// 局域网直连伪造 X-Trim-Userid 不得改变分桶键
	if got := loginClientKey(mk("192.168.1.50:40000", "1000")); got != "192.168.1.50" {
		t.Fatalf("direct LAN key = %q, want 192.168.1.50", got)
	}
	if got := loginClientKey(mk("127.0.0.1:40000", "")); got != "127.0.0.1" {
		t.Fatalf("local direct key = %q, want 127.0.0.1", got)
	}
}

func TestSettingsPublicBaseURLValidation(t *testing.T) {
	settingsStore := newSettingsStoreForTest(t)
	deps := EmbyDeps{SettingsStore: settingsStore}

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		HandleSettingsPOST(deps)(rec, req)
		return rec
	}

	// 合法地址：去除末尾斜杠后保存
	rec := post(`{"publicBaseUrl":"  http://192.168.1.10:8090/  "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid publicBaseUrl rejected: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if st, _ := settingsStore.ReadSettings(); st.PublicBaseURL != "http://192.168.1.10:8090" {
		t.Fatalf("publicBaseUrl=%q, want trimmed", st.PublicBaseURL)
	}

	// 未提交时保留已有值
	if rec = post(`{"strmPrefix":"http://nas:8090"}`); rec.Code != http.StatusOK {
		t.Fatalf("post without publicBaseUrl failed: %s", rec.Body.String())
	}
	if st, _ := settingsStore.ReadSettings(); st.PublicBaseURL != "http://192.168.1.10:8090" {
		t.Fatalf("omitted publicBaseUrl should be preserved, got %q", st.PublicBaseURL)
	}

	// 非法值拒绝且不覆盖旧值
	for _, bad := range []string{
		`{"publicBaseUrl":"ftp://nas:8090"}`,
		`{"publicBaseUrl":"not-a-url"}`,
		`{"publicBaseUrl":"http://"}`,
	} {
		if rec = post(bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad publicBaseUrl %s should be rejected, status=%d body=%s", bad, rec.Code, rec.Body.String())
		}
	}
	if st, _ := settingsStore.ReadSettings(); st.PublicBaseURL != "http://192.168.1.10:8090" {
		t.Fatalf("invalid patch should not overwrite publicBaseUrl, got %q", st.PublicBaseURL)
	}

	// 显式空串允许清空
	if rec = post(`{"publicBaseUrl":""}`); rec.Code != http.StatusOK {
		t.Fatalf("clear publicBaseUrl failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if st, _ := settingsStore.ReadSettings(); st.PublicBaseURL != "" {
		t.Fatalf("publicBaseUrl should be cleared, got %q", st.PublicBaseURL)
	}
}

func TestSettingsSaveReturnsIPv6Warnings(t *testing.T) {
	settingsStore := newSettingsStoreForTest(t)
	deps := EmbyDeps{SettingsStore: settingsStore}

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		HandleSettingsPOST(deps)(rec, req)
		return rec
	}

	// IPv6 字面量：允许保存，但返回非阻断 warnings
	rec := post(`{"strmPrefix":"http://[240e:1234::1]:8090","publicBaseUrl":"http://[240e:1234::1]:8090"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("IPv6 literal should still save, status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"warnings"`) || !strings.Contains(body, "DDNS") {
		t.Fatalf("expected IPv6 DDNS warning in response, got %s", body)
	}
	if st, _ := settingsStore.ReadSettings(); st.StrmPrefix != "http://[240e:1234::1]:8090" {
		t.Fatalf("strmPrefix=%q, want saved literal", st.StrmPrefix)
	}

	// 正常地址：无 warnings
	rec = post(`{"strmPrefix":"http://192.168.1.10:8090","publicBaseUrl":"https://media.example.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid values failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "DDNS") || strings.Contains(rec.Body.String(), "无法播放") {
		t.Fatalf("valid values should not warn, got %s", rec.Body.String())
	}
}
