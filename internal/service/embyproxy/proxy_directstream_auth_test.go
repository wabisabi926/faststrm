package embyproxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPlaybackInfo_InjectsAPIKeyIntoDirectStreamURL 回归「浏览器点播放报 NoCompatibleStream」：
// Emby Web 的 <video> 请求无法附加 X-Emby-Token，DirectStreamUrl 必须自带 api_key；
// 否则媒体流请求是匿名的（不读播放缓存、兜底 PlaybackInfo 也被 Emby 401），
// 最终透传 401 → 播放器报 medianotsupported / NoCompatibleStream。
func TestPlaybackInfo_InjectsAPIKeyIntoDirectStreamURL(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/movie.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Emby-Token")
		if token == "" {
			token = r.URL.Query().Get("X-Emby-Token")
		}
		// 与真实 Emby 一致：无凭据的 PlaybackInfo 直接 401
		if token != "tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	p, err := New(emby.URL)
	if err != nil {
		t.Fatal(err)
	}

	// PlaybackInfo（浏览器带 X-Emby-Token）→ DirectStreamUrl 必须携带 api_key
	piReq := httptest.NewRequest(http.MethodPost, emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	piReq.Header.Set("X-Emby-Token", "tok-1")
	piRR := httptest.NewRecorder()
	p.Handler().ServeHTTP(piRR, piReq)
	if piRR.Code != http.StatusOK {
		t.Fatalf("PlaybackInfo = %d, body=%s", piRR.Code, piRR.Body.String())
	}

	var data map[string]interface{}
	if err := json.Unmarshal(piRR.Body.Bytes(), &data); err != nil {
		t.Fatalf("unmarshal PlaybackInfo: %v", err)
	}
	sources, _ := data["MediaSources"].([]interface{})
	if len(sources) == 0 {
		t.Fatal("MediaSources empty")
	}
	ms, _ := sources[0].(map[string]interface{})
	dsURL, _ := ms["DirectStreamUrl"].(string)
	if !strings.Contains(dsURL, "api_key=tok-1") {
		t.Fatalf("DirectStreamUrl 缺 api_key（浏览器 <video> 无法附加请求头）: %q", dsURL)
	}

	// 用注入的 URL 模拟浏览器 <video>：不带任何 Emby 请求头，也应能 302
	streamReq := httptest.NewRequest(http.MethodGet, dsURL, nil)
	streamRR := httptest.NewRecorder()
	p.Handler().ServeHTTP(streamRR, streamReq)
	if streamRR.Code != http.StatusFound {
		t.Fatalf("带 api_key 的直链流应 302，got %d body=%s", streamRR.Code, streamRR.Body.String())
	}

	// 反向：去掉 api_key 后不能拿到 302（匿名请求不得复用缓存）
	anonURL := strings.SplitN(dsURL, "&api_key=", 2)[0]
	anonReq := httptest.NewRequest(http.MethodGet, anonURL, nil)
	anonRR := httptest.NewRecorder()
	p.Handler().ServeHTTP(anonRR, anonReq)
	if anonRR.Code == http.StatusFound {
		t.Fatalf("匿名直链流不应 302，Location=%q", anonRR.Header().Get("Location"))
	}
}
