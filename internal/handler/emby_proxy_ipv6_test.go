package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/store"
)

func TestEmbySettingsProxyAllowIPv6Patch(t *testing.T) {
	dir := t.TempDir()
	settingsStore := store.NewSettingsStore("contract_salt_32b_padding_________", dir)
	if err := settingsStore.SaveSettings(model.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	deps := EmbyDeps{SettingsStore: settingsStore}

	post := func(body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/emby/settings", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		HandleEmbySettingsPOST(deps)(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s status=%d body=%s", body, rec.Code, rec.Body.String())
		}
	}
	read := func() *model.Settings {
		t.Helper()
		st, err := settingsStore.ReadSettings()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	if st := read(); st.Emby.ProxyAllowIPv6 {
		t.Fatal("default proxyAllowIPv6 should be false")
	}
	post(`{"proxyAllowIPv6":true}`)
	if !read().Emby.ProxyAllowIPv6 {
		t.Fatal("proxyAllowIPv6 should be true after patch")
	}
	// 未提交 proxyAllowIPv6 时不得被旧前端覆盖
	post(`{"proxyPort":8097}`)
	if !read().Emby.ProxyAllowIPv6 {
		t.Fatal("omitted proxyAllowIPv6 should preserve previous value")
	}
	post(`{"proxyAllowIPv6":false}`)
	if read().Emby.ProxyAllowIPv6 {
		t.Fatal("proxyAllowIPv6 should be false after disable")
	}
}
