package embyproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ================================================================
// Mock 基础设施
// ================================================================

// mockEmby 创建模拟 Emby 服务。playbackInfoHandler 动态注入。
func mockEmby(t *testing.T, playbackInfoHandler http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	if playbackInfoHandler != nil {
		// 用通配 handler 匹配所有 /Items/*/PlaybackInfo，支持不同 itemID
		mux.HandleFunc("/Items/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/PlaybackInfo") {
				playbackInfoHandler(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Message":"ok"}`))
		})
	}

	mux.HandleFunc("/Videos/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("emby-video-passthrough"))
	})
	mux.HandleFunc("/Audio/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/flac")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html>Emby Web</html>"))
	})

	return httptest.NewServer(mux)
}

// mockStrmSrc 模拟 115 网盘直链服务（resolveRedirectChain HEAD 目标）
func mockStrmSrc(t *testing.T, redirectTo string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	if redirectTo != "" {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", redirectTo)
			w.WriteHeader(http.StatusFound)
		})
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "12345")
			w.Header().Set("Content-Type", "video/iso")
			w.WriteHeader(http.StatusOK)
		})
	}
	return httptest.NewServer(mux)
}

func buildStrmPlaybackInfoResp(strmURL, sourceID string) []byte {
	resp := map[string]interface{}{
		"MediaSources": []interface{}{
			map[string]interface{}{
				"Id":                  sourceID,
				"Path":                strmURL,
				"IsRemote":            true,
				"Protocol":            "Http",
				"Type":                "Video",
				"SupportsDirectPlay":  false,
				"SupportsTranscoding": true,
				"TranscodingUrl":      "http://emby:8096/videos/123/master.m3u8",
			},
		},
	}
	b, _ := json.Marshal(resp)
	return b
}

func buildISOPlaybackInfoResp(strmURL string) []byte {
	resp := map[string]interface{}{
		"MediaSources": []interface{}{
			map[string]interface{}{
				"Id":                     "iso-src-001",
				"Path":                   strmURL,
				"IsRemote":               true,
				"Protocol":               "Http",
				"Type":                   "Video",
				"SupportsDirectPlay":     false,
				"SupportsTranscoding":    true,
				"TranscodingUrl":         "http://emby:8096/videos/123/master.m3u8",
				"TranscodingContainer":   "mkv",
				"TranscodingSubProtocol": "subrip",
			},
		},
	}
	b, _ := json.Marshal(resp)
	return b
}

// ================================================================
// TestPlaybackInfo — STRM 源识别 + 改写
// ================================================================

func TestPlaybackInfo_StrmSource(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/iso/test-video.iso"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	rr := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rr, req)

	var result map[string]interface{}
	json.Unmarshal(rr.Body.Bytes(), &result)
	sources, _ := result["MediaSources"].([]interface{})
	ms := sources[0].(map[string]interface{})

	if v, _ := ms["SupportsDirectPlay"].(bool); !v {
		t.Error("SupportsDirectPlay should be true")
	}
	if v, _ := ms["SupportsTranscoding"].(bool); v {
		t.Error("SupportsTranscoding should be false (STRM 一律 DirectPlay，禁止转码)")
	}
	if _, ok := ms["TranscodingUrl"]; ok {
		t.Error("TranscodingUrl should be removed so browsers cannot transcode")
	}
	dsURL, ok := ms["DirectStreamUrl"].(string)
	if !ok || !strings.Contains(dsURL, "/videos/123/stream") {
		t.Errorf("DirectStreamUrl missing/wrong: %v", ms["DirectStreamUrl"])
	}
	t.Logf("✅ STRM source → DirectStreamUrl=%s", dsURL)
}

func TestPlaybackInfo_NonStrmSource(t *testing.T) {
	body, _ := json.Marshal(map[string]interface{}{
		"MediaSources": []interface{}{
			map[string]interface{}{
				"Id":                  "local1",
				"Path":                "/mnt/media/Movie.mkv",
				"IsRemote":            false,
				"Protocol":            "File",
				"Type":                "Video",
				"SupportsDirectPlay":  true,
				"SupportsTranscoding": true,
				"TranscodingUrl":      "http://emby:8096/videos/123/master.m3u8",
			},
		},
	})

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	rr := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rr, req)

	var result map[string]interface{}
	json.Unmarshal(rr.Body.Bytes(), &result)
	sources, _ := result["MediaSources"].([]interface{})
	ms := sources[0].(map[string]interface{})

	if _, ok := ms["TranscodingUrl"]; !ok {
		t.Error("TranscodingUrl should be preserved for local files")
	}
	t.Logf("✅ Non-STRM source (local) passed through unchanged")
}

func TestPlaybackInfo_ISOSource(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/电影/杜比视界.iso"
	body := buildISOPlaybackInfoResp(strmURL)

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	rr := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rr, req)

	var result map[string]interface{}
	json.Unmarshal(rr.Body.Bytes(), &result)
	sources, _ := result["MediaSources"].([]interface{})
	ms := sources[0].(map[string]interface{})

	if v, _ := ms["SupportsDirectPlay"].(bool); !v {
		t.Error("SupportsDirectPlay should be true for ISO")
	}
	if v, _ := ms["SupportsDirectStream"].(bool); !v {
		t.Error("SupportsDirectStream should be true for ISO")
	}
	if v, _ := ms["SupportsTranscoding"].(bool); v {
		t.Error("SupportsTranscoding should be false for ISO (STRM 一律 DirectPlay)")
	}
	for _, key := range []string{"TranscodingUrl", "TranscodingContainer", "TranscodingSubProtocol"} {
		if _, ok := ms[key]; ok {
			t.Errorf("%s should be removed for ISO (禁止转码)", key)
		}
	}
	dsURL, _ := ms["DirectStreamUrl"].(string)
	if !strings.Contains(dsURL, "iso-src-001") {
		t.Errorf("DirectStreamUrl should contain iso-src-001, got: %s", dsURL)
	}
	t.Logf("✅ ISO source fully sanitized → DirectStreamUrl=%s", dsURL)
}

// ================================================================
// TestAudioDirectStreamUrl — Audio 类型走 /audio/ 路径
// ================================================================

func TestAudioDirectStreamUrl(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/歌单.flac.strm"

	body, _ := json.Marshal(map[string]interface{}{
		"MediaSources": []interface{}{
			map[string]interface{}{
				"Id":                  "audio-src",
				"Path":                strmURL,
				"IsRemote":            true,
				"Protocol":            "Http",
				"Type":                "Audio",
				"SupportsDirectPlay":  false,
				"SupportsTranscoding": true,
				"TranscodingUrl":      "http://emby:8096/audio/789/master.flac",
			},
		},
	})

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req := httptest.NewRequest("POST", emby.URL+"/Items/789/PlaybackInfo", strings.NewReader("{}"))
	rr := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}

	var result map[string]interface{}
	json.Unmarshal(rr.Body.Bytes(), &result)
	sources, _ := result["MediaSources"].([]interface{})
	if len(sources) == 0 {
		t.Fatalf("MediaSources empty! response body: %s", rr.Body.String())
	}
	ms := sources[0].(map[string]interface{})

	dsURL, _ := ms["DirectStreamUrl"].(string)
	if !strings.Contains(dsURL, "/audio/") {
		t.Errorf("Audio DirectStreamUrl should contain /audio/, got: %s", dsURL)
	}
	if strings.Contains(dsURL, "/videos/") {
		t.Errorf("Audio DirectStreamUrl should NOT contain /videos/, got: %s", dsURL)
	}
	if !strings.Contains(dsURL, "audio-src") {
		t.Errorf("should contain source ID, got: %s", dsURL)
	}
	t.Logf("✅ Audio DirectStreamUrl = %s", dsURL)
}

// ================================================================
// TestCacheThenStream — 完整 PlaybackInfo → cache → stream → 302
// ================================================================

func TestPlaybackInfo_CacheThenStream(t *testing.T) {
	strmFinal := mockStrmSrc(t, "")
	defer strmFinal.Close()
	strmEdge := mockStrmSrc(t, strmFinal.URL+"/final.iso")
	defer strmEdge.Close()
	strmRoot := mockStrmSrc(t, strmEdge.URL+"/edge.iso")
	defer strmRoot.Close()

	strmURL := strmRoot.URL + "/电影.mkv"
	expectedFinal := strmFinal.URL + "/final.iso"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	t.Run("Step1_PlaybackInfo_cached", func(t *testing.T) {
		req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d", rr.Code)
		}
		t.Logf("✅ PlaybackInfo intercepted + strm cached")
	})

	t.Run("Step2_HandleMediaStream_302ToFinalCDN", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
		rr := httptest.NewRecorder()
		proxy.HandleMediaStream(rr, req)

		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rr.Code)
		}
		loc := rr.Header().Get("Location")
		if loc != expectedFinal {
			t.Errorf("Location = %q, want %q (CDN chain not followed)", loc, expectedFinal)
		}
		t.Logf("✅ HandleMediaStream → 302 %s", loc)
	})

	t.Run("Step3_CacheHit", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
		rr := httptest.NewRecorder()
		proxy.HandleMediaStream(rr, req)
		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rr.Code)
		}
		t.Logf("✅ Second request → cache hit → 302 immediately")
	})
}

func TestPlaybackInfo_NoDoubleEncoding(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()

	strmURL := strmSrc.URL + "/media/movie?account=%E4%B8%BB%E5%8F%B7&pickcode=csv7hspymtny3dm22&file_name=%E6%9D%9C%E6%AF%94%E8%A7%86%E7%95%8C%20FEL.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req1 := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	proxy.Handler().ServeHTTP(httptest.NewRecorder(), req1)

	req2 := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?MediaSourceId=src1", nil)
	rr2 := httptest.NewRecorder()
	proxy.HandleMediaStream(rr2, req2)

	if rr2.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rr2.Code)
	}
	loc := rr2.Header().Get("Location")
	for _, bad := range []string{"%25", "%3F", "%3D"} {
		if strings.Contains(loc, bad) {
			t.Errorf("double-encoding found (%s) in Location: %s", bad, loc)
		}
	}
	t.Logf("✅ No double-encoding, Location valid")
}

// ================================================================
// TestHandler_FullFlow — Handler() 路由全链路
// ================================================================

func TestHandler_FullFlow(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/iso/test.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	handler := proxy.Handler()

	t.Run("PlaybackInfo_intercepted", func(t *testing.T) {
		req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d", rr.Code)
		}
		t.Logf("✅ PlaybackInfo proxied + intercepted")
	})

	t.Run("Stream_302_notEmby", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rr.Code)
		}
		t.Logf("✅ /Videos/123/stream → 302 (Emby NOT called)")
	})

	t.Run("NonMediaPath_proxyThrough", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/web/index.html", nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d", rr.Code)
		}
		if !strings.Contains(rr.Body.String(), "Emby Web") {
			t.Errorf("body should contain Emby Web, got: %s", rr.Body.String())
		}
		t.Logf("✅ /web/index.html → proxied to Emby")
	})
}

// ================================================================
// 构造函数边界
// ================================================================

func TestNew_EdgeCases(t *testing.T) {
	t.Run("invalid_url", func(t *testing.T) {
		if _, err := New("://invalid"); err == nil {
			t.Error("expected error")
		}
	})
	t.Run("missing_protocol", func(t *testing.T) {
		if _, err := New("emby.local:8096"); err == nil {
			t.Error("expected error for missing http/https scheme")
		}
	})
	t.Run("valid_http", func(t *testing.T) {
		p, err := New("http://emby.local:8096")
		if err != nil {
			t.Fatal(err)
		}
		if p.embyHost != "http://emby.local:8096" {
			t.Errorf("embyHost = %q", p.embyHost)
		}
	})
	t.Run("valid_https", func(t *testing.T) {
		p, err := New("https://emby.example.com")
		if err != nil {
			t.Fatal(err)
		}
		if p.embyHost != "https://emby.example.com" {
			t.Errorf("embyHost = %q", p.embyHost)
		}
	})
	t.Run("trailingSlashStripped", func(t *testing.T) {
		p, err := New("http://emby.local:8096/")
		if err != nil {
			t.Fatal(err)
		}
		if p.embyHost != "http://emby.local:8096" {
			t.Errorf("should strip trailing slash, got: %q", p.embyHost)
		}
	})
	t.Logf("✅ All New() edge cases passed")
}

// ================================================================
// 缓存专项
// ================================================================

func TestPlaybackURLCache_TTLExpire(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/test.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	// PlaybackInfo + Stream → 缓存写入（缓存只对有认证身份的请求生效）
	req1 := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	req1.Header.Set("X-Emby-Token", "test-token")
	proxy.Handler().ServeHTTP(httptest.NewRecorder(), req1)
	req2 := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
	req2.Header.Set("X-Emby-Token", "test-token")
	proxy.HandleMediaStream(httptest.NewRecorder(), req2)

	proxy.playbackCacheMu.Lock()
	if len(proxy.playbackURLCache) != 1 {
		t.Fatalf("cache len = %d, want 1", len(proxy.playbackURLCache))
	}
	// 把所有 entry 的 expiry 改成过去
	for k, v := range proxy.playbackURLCache {
		v.expiry = time.Now().Add(-1 * time.Second)
		proxy.playbackURLCache[k] = v
	}
	proxy.playbackCacheMu.Unlock()

	// 过期后 → 重新 resolve
	req3 := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
	rr3 := httptest.NewRecorder()
	proxy.HandleMediaStream(rr3, req3)
	if rr3.Code != http.StatusFound {
		t.Fatalf("after TTL expiry, status = %d, want 302", rr3.Code)
	}
	t.Logf("✅ TTL expiry invalidates cache → forced re-resolve")
}

func TestPlaybackURLCache_LRUEviction(t *testing.T) {
	proxy, _ := New("http://emby.local:8096")

	for i := 0; i < MaxCacheSize+1; i++ {
		proxy.cachePlaybackURL(playbackCacheKey{
			itemID:        "item" + string(rune(i)),
			mediaSourceID: "src",
			userID:        "user",
			headerHash:    "h",
		}, "http://cdn.local/x")
	}

	proxy.playbackCacheMu.Lock()
	defer proxy.playbackCacheMu.Unlock()
	if len(proxy.playbackURLCache) > MaxCacheSize {
		t.Errorf("cache %d > MaxCacheSize %d", len(proxy.playbackURLCache), MaxCacheSize)
	}
	if len(proxy.playbackCacheOrder) != len(proxy.playbackURLCache) {
		t.Errorf("order len %d != cache len %d", len(proxy.playbackCacheOrder), len(proxy.playbackURLCache))
	}
	t.Logf("✅ LRU eviction: cache=%d, order=%d", len(proxy.playbackURLCache), len(proxy.playbackCacheOrder))
}

func TestPlaybackURLCache_LRUAccessMove(t *testing.T) {
	proxy, _ := New("http://emby.local:8096")
	key1 := playbackCacheKey{itemID: "item1", mediaSourceID: "src", userID: "u", headerHash: "h"}
	key2 := playbackCacheKey{itemID: "item2", mediaSourceID: "src", userID: "u", headerHash: "h"}
	key3 := playbackCacheKey{itemID: "item3", mediaSourceID: "src", userID: "u", headerHash: "h"}

	proxy.cachePlaybackURL(key1, "http://a")
	proxy.cachePlaybackURL(key2, "http://b")
	proxy.cachePlaybackURL(key3, "http://c")

	// 访问 key1 → 移到末尾
	if got, ok := proxy.getCachedPlaybackURL(key1); !ok || got != "http://a" {
		t.Fatal("getCachedPlaybackURL failed")
	}

	proxy.playbackCacheMu.Lock()
	defer proxy.playbackCacheMu.Unlock()
	order := proxy.playbackCacheOrder
	if order[0] != key2 {
		t.Errorf("after access, order[0] should be key2, got %s", order[0].itemID)
	}
	if order[2] != key1 {
		t.Errorf("after access, order[-1] should be key1, got %s", order[2].itemID)
	}
	t.Logf("✅ LRU access moves key to end: [%s,%s,%s]", order[0].itemID, order[1].itemID, order[2].itemID)
}

// ================================================================
// 边界 MediaSources
// ================================================================

func TestProxy_EmptyMediaSources(t *testing.T) {
	body := []byte(`{"MediaSources":[],"PlaySessionId":"abc"}`)
	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req := httptest.NewRequest("POST", emby.URL+"/Items/555/PlaybackInfo", strings.NewReader("{}"))
	rr := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "abc") {
		t.Error("should pass through unchanged")
	}
	t.Logf("✅ Empty MediaSources passthrough")
}

func TestProxy_NoMediaSourcesKey(t *testing.T) {
	body := []byte(`{"PlaySessionId":"abc123"}`)
	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req := httptest.NewRequest("POST", emby.URL+"/Items/556/PlaybackInfo", strings.NewReader("{}"))
	rr := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "abc123") {
		t.Error("should pass through unchanged")
	}
	t.Logf("✅ No MediaSources key: passthrough")
}

// ================================================================
// 并发安全
// ================================================================

func TestProxy_ConcurrentRequests(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/iso/test.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	const goroutines = 10
	const iterations = 20
	var wg sync.WaitGroup
	failures := make(chan string, goroutines*iterations)

	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				itemID := "item-" + itoa(gid*1000+i)
				req1 := httptest.NewRequest("POST", emby.URL+"/Items/"+itemID+"/PlaybackInfo", strings.NewReader("{}"))
				rr1 := httptest.NewRecorder()
				proxy.Handler().ServeHTTP(rr1, req1)
				if rr1.Code != http.StatusOK {
					failures <- "PlaybackInfo status=" + itoa(rr1.Code)
				}
				req2 := httptest.NewRequest("GET", emby.URL+"/Videos/"+itemID+"/stream?Static=true&MediaSourceId=src1", nil)
				rr2 := httptest.NewRecorder()
				proxy.HandleMediaStream(rr2, req2)
				if rr2.Code != http.StatusFound {
					failures <- "Stream status=" + itoa(rr2.Code)
				}
			}
		}(g)
	}

	wg.Wait()
	close(failures)
	failCount := 0
	for f := range failures {
		failCount++
		if failCount <= 3 {
			t.Logf("  ❌ %s", f)
		}
	}
	if failCount > 0 {
		t.Errorf("%d failures out of %d", failCount, goroutines*iterations)
	} else {
		t.Logf("✅ %d goroutines × %d iter → 0 failures (race safe)", goroutines, iterations)
	}
}

// ================================================================
// Manager 热重启
// ================================================================

func findFreePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("findFreePort: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func waitServerReady(t *testing.T, url string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := http.Get(url); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("server %s not ready within %s", url, timeout)
}

func TestManager_StartAndStop(t *testing.T) {
	port := findFreePort(t)
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"MediaSources":[]}`))
	}))
	defer emby.Close()

	mgr := NewManager()
	st := mgr.Status()
	if st.Running {
		t.Error("not running before Start")
	}

	if err := mgr.Start("127.0.0.1", port, emby.URL); err != nil {
		t.Fatal(err)
	}
	waitServerReady(t, "http://127.0.0.1:"+itoa(port), 2*time.Second)

	st = mgr.Status()
	if !st.Running {
		t.Error("running after Start")
	}
	if st.Addr != "127.0.0.1:"+itoa(port) || st.EmbyURL != emby.URL {
		t.Errorf("state mismatch: %+v", st)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := mgr.Stop(ctx); err != nil {
		t.Errorf("Stop error: %v", err)
	}
	if mgr.Status().Running {
		t.Error("stopped")
	}
	t.Logf("✅ Start → Stop OK")
}

func TestManager_Restart_HotSwapPort(t *testing.T) {
	port1 := findFreePort(t)
	port2 := findFreePort(t)
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer emby.Close()

	mgr := NewManager()
	if err := mgr.Start("127.0.0.1", port1, emby.URL); err != nil {
		t.Fatal(err)
	}
	waitServerReady(t, "http://127.0.0.1:"+itoa(port1), 2*time.Second)

	if err := mgr.Restart("127.0.0.1", port2, emby.URL); err != nil {
		t.Fatal(err)
	}
	waitServerReady(t, "http://127.0.0.1:"+itoa(port2), 2*time.Second)

	// 旧端口已释放
	time.Sleep(100 * time.Millisecond)
	if l, err := net.Listen("tcp", "127.0.0.1:"+itoa(port1)); err != nil {
		t.Errorf("old port %d should be freed: %v", port1, err)
	} else {
		l.Close()
	}
	t.Logf("✅ Restart port %d → %d hot-swapped", port1, port2)
}

func TestManager_Restart_HotSwapEmbyURL(t *testing.T) {
	port := findFreePort(t)
	emby1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"MediaSources":[{"Id":"from-emby1"}]}`))
	}))
	defer emby1.Close()
	emby2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"MediaSources":[{"Id":"from-emby2"}]}`))
	}))
	defer emby2.Close()

	mgr := NewManager()
	mgr.Start("127.0.0.1", port, emby1.URL)
	waitServerReady(t, "http://127.0.0.1:"+itoa(port), 2*time.Second)

	mgr.Restart("127.0.0.1", port, emby2.URL)
	time.Sleep(200 * time.Millisecond)

	resp, err := http.Post("http://127.0.0.1:"+itoa(port)+"/Items/999/PlaybackInfo", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	sources, _ := result["MediaSources"].([]interface{})
	if len(sources) == 0 {
		t.Fatal("empty MediaSources")
	}
	ms0 := sources[0].(map[string]interface{})
	if ms0["Id"] != "from-emby2" {
		t.Errorf("wrong emby: %v", ms0["Id"])
	}
	t.Logf("✅ Restart EmbyURL → verified new backend")
}

func TestManager_IdempotentStart(t *testing.T) {
	port := findFreePort(t)
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer emby.Close()

	mgr := NewManager()
	mgr.Start("127.0.0.1", port, emby.URL)
	waitServerReady(t, "http://127.0.0.1:"+itoa(port), 2*time.Second)

	// 同地址同 URL → 幂等不报错
	if err := mgr.Start("127.0.0.1", port, emby.URL); err != nil {
		t.Errorf("idempotent Start should not error: %v", err)
	}
	t.Logf("✅ Idempotent Start OK")
}

func TestManager_MultipleRestarts(t *testing.T) {
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer emby.Close()

	mgr := NewManager()
	for i := 0; i < 5; i++ {
		port := findFreePort(t)
		if err := mgr.Start("127.0.0.1", port, emby.URL); err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		waitServerReady(t, "http://127.0.0.1:"+itoa(port), 2*time.Second)
	}
	mgr.StopAll()
	if mgr.Status().Running {
		t.Error("should be stopped")
	}
	t.Logf("✅ 5 consecutive Restarts succeeded")
}

func TestManager_StopWithDeadlineExceeded(t *testing.T) {
	port := findFreePort(t)
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer emby.Close()

	mgr := NewManager()
	mgr.Start("127.0.0.1", port, emby.URL)
	waitServerReady(t, "http://127.0.0.1:"+itoa(port), 2*time.Second)

	// 已过期 ctx → Stop 失败
	ctx, cancel := context.WithTimeout(context.Background(), -1*time.Second)
	defer cancel()
	if err := mgr.Stop(ctx); err == nil {
		t.Error("Stop with expired ctx should error")
	}
	if !mgr.Status().Running {
		t.Error("should still be running after failed Stop")
	}

	// 正常 ctx 再 Stop
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	if err := mgr.Stop(ctx2); err != nil {
		t.Errorf("retry Stop: %v", err)
	}
	t.Logf("✅ Stop handles deadline exceeded, retry succeeds")
}

func TestManager_StartPortAlreadyInUse(t *testing.T) {
	port := findFreePort(t)
	ln, err := net.Listen("tcp", "127.0.0.1:"+itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer emby.Close()

	mgr := NewManager()
	if err := mgr.Start("127.0.0.1", port, emby.URL); err == nil {
		t.Error("Start should fail on port conflict")
	}
	if mgr.Status().Running {
		t.Error("should NOT be running after failure")
	}

	freePort := findFreePort(t)
	if err := mgr.Start("127.0.0.1", freePort, emby.URL); err != nil {
		t.Errorf("retry on free port: %v", err)
	}
	mgr.StopAll()
	t.Logf("✅ Port conflict handled, subsequent Start succeeds")
}

func TestManager_StopAll_WhenNotRunning(t *testing.T) {
	mgr := NewManager()
	mgr.StopAll()
	if mgr.Status().Running {
		t.Error("should not be running")
	}
	t.Logf("✅ StopAll no-op when not running")
}

func TestManager_MultiProxyPortConfigUpdate(t *testing.T) {
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer emby.Close()

	mgr := NewManager()
	portA, portB, portC := findFreePort(t), findFreePort(t), findFreePort(t)

	mgr.Start("127.0.0.1", portA, emby.URL)
	waitServerReady(t, "http://127.0.0.1:"+itoa(portA), 2*time.Second)

	mgr.Restart("127.0.0.1", portB, emby.URL)
	waitServerReady(t, "http://127.0.0.1:"+itoa(portB), 2*time.Second)

	mgr.Restart("127.0.0.1", portC, emby.URL)
	waitServerReady(t, "http://127.0.0.1:"+itoa(portC), 2*time.Second)

	st := mgr.Status()
	if !st.Running || st.Addr != "127.0.0.1:"+itoa(portC) {
		t.Errorf("final state = %+v", st)
	}
	mgr.StopAll()
	t.Logf("✅ Multi-step ProxyPort change: %d → %d → %d", portA, portB, portC)
}

// ================================================================
// 额外边界（上一轮测试后追加）
// ================================================================

// TestPlaybackInfo_HttpPathButNotRemote 验证 STRM 识别第二分支：
// IsRemote=false 但 Path 是 http:// 开头 → 也要识别成 STRM
func TestPlaybackInfo_HttpPathButNotRemote(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/网盘视频.strm"

	body, _ := json.Marshal(map[string]interface{}{
		"MediaSources": []interface{}{
			map[string]interface{}{
				"Id":                  "src-http-path",
				"Path":                strmURL, // http:// 开头
				"IsRemote":            false,   // 但 IsRemote=false
				"Protocol":            "File",  // Protocol=File
				"Type":                "Video",
				"SupportsDirectPlay":  true,
				"SupportsTranscoding": true,
				"TranscodingUrl":      "http://emby:8096/videos/123/master.m3u8",
			},
		},
	})

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)
	req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	rr := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}

	var result map[string]interface{}
	json.Unmarshal(rr.Body.Bytes(), &result)
	sources, _ := result["MediaSources"].([]interface{})
	ms := sources[0].(map[string]interface{})

	// 第二分支应该识别成功 → DirectPlay 被强制 + DirectStreamUrl 生成，并关闭转码
	if v, _ := ms["SupportsTranscoding"].(bool); v {
		t.Error("SupportsTranscoding should be false (STRM 一律 DirectPlay)")
	}
	if _, ok := ms["TranscodingUrl"]; ok {
		t.Error("TranscodingUrl should be removed so browsers cannot transcode")
	}
	if v, _ := ms["SupportsDirectPlay"].(bool); !v {
		t.Error("SupportsDirectPlay should be forced true")
	}
	if _, ok := ms["DirectStreamUrl"]; !ok {
		t.Error("DirectStreamUrl should be set")
	}
	t.Logf("✅ IsRemote=false + http-path → STRM recognized via second branch")
}

// TestHandler_OnlyInterceptStaticStreams 验证反代只拦截 Static=true 的直链流，
// 非 Static 的 /videos/ 请求（浏览器转码等）应透传给上游 Emby。
func TestHandler_OnlyInterceptStaticStreams(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/video.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	// 先走一次 PlaybackInfo，缓存 STRM 源
	req0 := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	proxy.Handler().ServeHTTP(httptest.NewRecorder(), req0)

	t.Run("Static=true → 反代拦截并 302 到 CDN", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302 (intercepted)", rr.Code)
		}
		t.Logf("✅ Static=true stream intercepted → %s", rr.Header().Get("Location"))
	})

	t.Run("Static=true + /emby/ 前缀 → 反代拦截并 302（回归）", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/emby/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302 (intercepted with /emby prefix)", rr.Code)
		}
		t.Logf("✅ /emby/ 前缀 stream intercepted → %s", rr.Header().Get("Location"))
	})

	t.Run("Static=false → 透传给 Emby（转码路径不被劫持）", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?MediaSourceId=src1&transcoding=true", nil)
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (passthrough)", rr.Code)
		}
		if !strings.Contains(rr.Body.String(), "emby-video-passthrough") {
			t.Errorf("body should come from upstream Emby, got: %s", rr.Body.String())
		}
		t.Logf("✅ Non-Static stream passed through to Emby (status=%d)", rr.Code)
	})
}

// TestHandleMediaStream_StrmURLMiss_Passthrough 没缓存也没拿到 STRM URL → 透传到 Emby
func TestHandleMediaStream_StrmURLMiss_Passthrough(t *testing.T) {
	emby := mockEmby(t, nil) // 没有 PlaybackInfo handler，全走 catch-all
	defer emby.Close()

	proxy, _ := New(emby.URL)

	// 直接请求 stream，从未走过 PlaybackInfo → 无缓存 → 无 strm URL → 透传到 Emby
	req := httptest.NewRequest("GET", emby.URL+"/Videos/777/stream?Static=true&MediaSourceId=unknown", nil)
	rr := httptest.NewRecorder()
	proxy.HandleMediaStream(rr, req)

	// mockEmby catch-all /Videos/ 返回 200 "emby-video-passthrough"
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (passthrough to Emby)", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "emby-video-passthrough") {
		t.Errorf("body should contain emby passthrough response, got: %s", rr.Body.String())
	}
	t.Logf("✅ No cache → passthrough to Emby (status=%d)", rr.Code)
}

// TestResolveRedirectChain_HTTPError 模拟 CDN 返回 403 → 优雅降级（不 hang）
// 对齐 MP：解析不成功时回退原始 URL，保证调用方总能拿到可 302 的地址。
func TestResolveRedirectChain_HTTPError(t *testing.T) {
	// 模拟坏 CDN：HEAD 返回 403 Forbidden
	badCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("403 Forbidden — 直链过期"))
	}))
	defer badCDN.Close()

	emby := mockEmby(t, nil)
	defer emby.Close()

	proxy, _ := New(emby.URL)

	startURL := badCDN.URL + "/expired.iso"
	req, _ := http.NewRequest("GET", "/Videos/123/stream", nil)
	finalURL, status := proxy.resolveRedirectChain(context.Background(), startURL, req)

	// 关键：不能 hang；403 未发生重定向 → 回退原始 URL（对齐 MP）
	if finalURL != startURL {
		t.Fatalf("403 无重定向时应回退原始 URL %q，got %q", startURL, finalURL)
	}
	// 诊断日志需要用到上游状态码
	if status != http.StatusForbidden {
		t.Fatalf("状态码应为 403（用于诊断日志），got %d", status)
	}
	t.Logf("✅ HTTP error (403) handled gracefully, no hang/panic, finalURL=%q status=%d", finalURL, status)
}

// TestResolveRedirectChain_StrmEndpointError 回归（对齐 MP）：
// STRM 端点自身返回 5xx（如 115 Cookie 失效 → /api/strm 直接 502）时，
// resolveRedirectChain 回退原始 STRM URL（而非空串），由调用方 302 给客户端，
// 保持与 MoviePilot `_resolve_redirect` 一致的降级行为。
func TestResolveRedirectChain_StrmEndpointError(t *testing.T) {
	strm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "115 账号 Cookie 已失效，请重新登录", http.StatusBadGateway)
	}))
	defer strm.Close()

	emby := mockEmby(t, nil)
	defer emby.Close()

	proxy, _ := New(emby.URL)

	startURL := strm.URL + "/api/strm?account=a&pickcode=p"
	req, _ := http.NewRequest("GET", "/Videos/123/stream", nil)
	finalURL, status := proxy.resolveRedirectChain(context.Background(), startURL, req)
	if finalURL != startURL {
		t.Fatalf("STRM 端点 5xx 时应回退原始 URL %q，got %q", startURL, finalURL)
	}
	// 上游状态码需透出，供调用方诊断日志标注（如 502 → 疑似 115 Cookie 失效）
	if status != http.StatusBadGateway {
		t.Fatalf("状态码应为 502（用于诊断日志），got %d", status)
	}
}

// TestHandleMediaStream_StrmEndpointError 回归：
// 直链解析失败时不再 302 回退原始 STRM URL（内网地址在外网反代下连不上），
// 而是改走 proxyStreamToStrm 代理流：中转 STRM 端点并回传其响应码。
func TestHandleMediaStream_StrmEndpointError(t *testing.T) {
	strm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "115 账号 Cookie 已失效，请重新登录", http.StatusBadGateway)
	}))
	defer strm.Close()
	strmURL := strm.URL + "/api/strm?account=a&pickcode=p"

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(buildStrmPlaybackInfoResp(strmURL, "src1"))
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	// 先走 PlaybackInfo 填充 STRM 源缓存
	req1 := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	proxy.Handler().ServeHTTP(httptest.NewRecorder(), req1)

	req2 := httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil)
	rr := httptest.NewRecorder()
	proxy.HandleMediaStream(rr, req2)

	// 不再 302：改为代理流转发 STRM 端点，回传其上游状态码（此处 STRM 返回 502）
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("解析失败应走代理流回传 STRM 端点状态码 %d，got %d (body=%s)",
			http.StatusBadGateway, rr.Code, rr.Body.String())
	}
	if loc := rr.Header().Get("Location"); loc != "" {
		t.Errorf("失败分支不应设置 Location（旧逻辑 302 回退原 URL），got %q", loc)
	}
}

// TestResolveRedirectChain_SelfStrm_ReturnCDN302 回归：
// FastStrm 自身 /api/strm 端点对「带内部参数 redirect=1 的 HEAD」返回真 302 CDN 时，
// resolveRedirectChain 应能走出重定向链拿到 CDN URL（普通格式 302 直连 CDN）。
// 反向：/api/strm 端点对 redirect=1 仅返回 200（决策为 Proxy / 解析失败）时，
// 结果应规范化回原始 STRM URL，使上层 `finalURL == meta.path` 兜底判断保持成立。
func TestResolveRedirectChain_SelfStrm_ReturnCDN302(t *testing.T) {
	cdnsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "12345")
		w.Header().Set("Content-Type", "video/x-matroska")
		w.WriteHeader(http.StatusOK)
	}))
	defer cdnsrv.Close()

	// 命中：/api/strm 对 redirect=1 返回 302 CDN；否则返回 200 probe
	strmHit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("redirect") == "1" {
			w.Header().Set("Location", cdnsrv.URL+"/file.mkv")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Content-Length", "12345")
		w.WriteHeader(http.StatusOK)
	}))
	defer strmHit.Close()

	emby := mockEmby(t, nil)
	defer emby.Close()
	proxy, _ := New(emby.URL)

	req, _ := http.NewRequest("GET", "/Videos/123/stream", nil)

	// 1) redirect=1 命中 → 解析出 CDN URL（且已脱离 /api/strm）
	hitURL := strmHit.URL + "/api/strm?account=a&pickcode=p"
	finalURL, status := proxy.resolveRedirectChain(context.Background(), hitURL, req)
	if finalURL == hitURL || finalURL == "" {
		t.Fatalf("redirect=1 命中时应解析出 CDN URL，got %q", finalURL)
	}
	if !strings.Contains(finalURL, "/file.mkv") {
		t.Fatalf("应拿到 CDN 302 目标，got %q", finalURL)
	}
	if status != http.StatusOK {
		t.Fatalf("CDN HEAD 状态码应为 200，got %d", status)
	}

	// 2) 决策为 Proxy（redirect=1 仍返回 200 probe）→ 规范化回原始 URL
	strmProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "12345")
		w.WriteHeader(http.StatusOK)
	}))
	defer strmProxy.Close()
	proxyURL := strmProxy.URL + "/api/strm?account=a&pickcode=p"
	finalURL2, _ := proxy.resolveRedirectChain(context.Background(), proxyURL, req)
	if finalURL2 != proxyURL {
		t.Fatalf("未得到 CDN 302 时应规范化回原始 STRM URL %q，got %q（避免带上 redirect=1）", proxyURL, finalURL2)
	}
}

// TestHandleMediaStream_POSTMethod POST 请求 stream 也能正确拦截
func TestHandleMediaStream_POSTMethod(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/video.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	// 先走 PlaybackInfo 缓存
	req1 := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	proxy.Handler().ServeHTTP(httptest.NewRecorder(), req1)

	// Kodi 有时用 POST 请求 stream（带 headers）
	req2 := httptest.NewRequest("POST", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", strings.NewReader(""))
	req2.Header.Set("User-Agent", "Kodi/20.0")
	rr := httptest.NewRecorder()
	proxy.HandleMediaStream(rr, req2)

	if rr.Code != http.StatusFound {
		t.Fatalf("POST stream status = %d, want 302", rr.Code)
	}
	loc := rr.Header().Get("Location")
	if loc == "" {
		t.Error("Location header should not be empty")
	}
	t.Logf("✅ POST /Videos/123/stream → 302 %s", loc)
}

// ================================================================
// PlaybackInfo 强制 DirectPlay（与客户端类型无关）
// ================================================================

// TestPlaybackInfo_BrowserVsPlayer 验证反代层核心行为：
// STRM 源一律强制 DirectPlay（强播放器与浏览器行为一致），禁止转码。
func TestPlaybackInfo_BrowserVsPlayer(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/test.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	t.Run("player_forced_directplay", func(t *testing.T) {
		req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
		req.Header.Set("X-Emby-Client", "Infuse")
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		var result map[string]interface{}
		json.Unmarshal(rr.Body.Bytes(), &result)
		sources, _ := result["MediaSources"].([]interface{})
		ms := sources[0].(map[string]interface{})

		if v, _ := ms["SupportsDirectPlay"].(bool); !v {
			t.Error("player should get SupportsDirectPlay=true")
		}
		if _, ok := ms["DirectStreamUrl"]; !ok {
			t.Error("player should get DirectStreamUrl")
		}
		if v, _ := ms["SupportsTranscoding"].(bool); v {
			t.Error("player should get SupportsTranscoding=false")
		}
	})

	t.Run("browser_forced_directplay", func(t *testing.T) {
		req := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
		req.Header.Set("X-Emby-Client", "Emby Web")
		req.Header.Set("User-Agent", "Mozilla/5.0")
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		var result map[string]interface{}
		json.Unmarshal(rr.Body.Bytes(), &result)
		sources, _ := result["MediaSources"].([]interface{})
		ms := sources[0].(map[string]interface{})

		// 浏览器也应强制 DirectPlay（STRM 走转码会让 ffmpeg 拉 115 直链失败）
		if v, _ := ms["SupportsDirectPlay"].(bool); !v {
			t.Error("browser should get SupportsDirectPlay forced true")
		}
		if _, ok := ms["DirectStreamUrl"]; !ok {
			t.Error("browser should get DirectStreamUrl")
		}
		// 转码字段应被移除
		if _, ok := ms["TranscodingUrl"]; ok {
			t.Error("browser should NOT keep TranscodingUrl")
		}
	})

	t.Logf("✅ STRM 源一律强制 DirectPlay（浏览器/强播放器一致）验证通过")
}

// itoa helper（manager_test.go 已定义，这里重复避免依赖）
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// ================================================================
// 修复1：resolveFileNameFromStrmURL — seek 判断信息来源（对齐 pickOneFileName）
// ================================================================

func TestResolveFileNameFromStrmURL(t *testing.T) {
	cases := []struct {
		name    string
		strmURL string
		want    string
	}{
		{"空串", "", ""},
		{"file_name_query", "http://115/api/video?file_name=%E9%98%BF%E4%BF%AE%E7%BD%97.iso&a=1", "阿修罗.iso"},
		{"path_with_ext", "http://host/视频/我的电影.BDMV", "我的电影.BDMV"},
		{"path_with_iso", "http://host/foo/movie.iso", "movie.iso"},
		{"path_no_ext_hash", "http://host/09f8a1c2be34d556", ""},
		{"path_empty_seg", "http://host/", ""},
	}
	for _, c := range cases {
		if got := resolveFileNameFromStrmURL(c.strmURL); got != c.want {
			t.Errorf("%s: resolveFileNameFromStrmURL(%q) = %q, want %q", c.name, c.strmURL, got, c.want)
		}
	}
	t.Logf("✅ resolveFileNameFromStrmURL 矩阵通过")
}

// 修复1 验收：STRM URL 的扩展名 / Emby Container 字段都能触发 seek 判定，覆盖 ISO/TS/M2TS
func TestIsSeekRequiredFormat_StrmURL(t *testing.T) {
	strmURL := "http://host/原盘/movie.iso"
	name := resolveFileNameFromStrmURL(strmURL)
	if name != "movie.iso" {
		t.Fatalf("resolveFileNameFromStrmURL(%q) = %q, want movie.iso", strmURL, name)
	}
	if !isSeekRequiredFormat("", name) {
		t.Error("name 带 .iso 应识别为 seek 格式")
	}
	if isSeekRequiredFormat("", "") {
		t.Error("空 name 不应识别为 seek 格式")
	}

	// 文件名扩展名来源：ISO/TS/M2TS 需 seek，普通容器不需要
	byName := []struct {
		name string
		want bool
	}{
		{"movie.iso", true},
		{"movie.ts", false},   // ts 是录播格式，默认不代理
		{"movie.m2ts", false}, // m2ts 是普通 TS 流，302 可用
		{"movie.mkv", false},
	}
	for _, c := range byName {
		if got := isSeekRequiredFormat("", c.name); got != c.want {
			t.Errorf("isSeekRequiredFormat(name=%q) = %v, want %v", c.name, got, c.want)
		}
	}

	// Emby Container 字段来源：iso/ts/m2ts
	byContainer := []struct {
		container string
		want      bool
	}{
		{"iso", true},
		{"ts", false},   // ts 是录播格式，默认不代理
		{"m2ts", false}, // m2ts 是普通 TS 流，302 可用
		{"mkv", false},
	}
	for _, c := range byContainer {
		if got := isSeekRequiredFormat(c.container, ""); got != c.want {
			t.Errorf("isSeekRequiredFormat(container=%q) = %v, want %v", c.container, got, c.want)
		}
	}
	t.Logf("✅ 修复1：ISO seek 判断来源验证通过（m2ts/ts 默认不代理）")
}

// ================================================================
// 修复2：crossOrigin 拦截（mayReturnEmbyHTMLShell / injectScriptsIntoHTML / JS 修补）
// ================================================================

func TestMayReturnEmbyHTMLShell(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/", true},
		{"", true},
		{"/web", true},
		{"/web/index.html", true},
		{"/index.html", true},
		{"/some/page.htm", true},
		{"/items/123", false},
		{"/videos/123/x.mkv", false},
		{"/audio/123/x.flac", false},
		{"/emby/items", false},
		{"/sync/movies", false},
		{"/items/123/PlaybackInfo", false},
		{"/api/v1/ping", true}, // 末段无 "." 视为可能 HTML 壳
	}
	for _, c := range cases {
		if got := mayReturnEmbyHTMLShell(c.path); got != c.want {
			t.Errorf("mayReturnEmbyHTMLShell(%q) = %v, want %v", c.path, got, c.want)
		}
	}
	t.Logf("✅ mayReturnEmbyHTMLShell 矩阵通过")
}

func TestInjectScriptsIntoHTML(t *testing.T) {
	t.Run("注入到head结束前", func(t *testing.T) {
		html := "<html><head><title>x</title></head><body></body></html>"
		out := injectScriptsIntoHTML(html)
		if !strings.Contains(out, crossOriginInterceptMarker) {
			t.Fatal("应注入 marker 脚本")
		}
		if strings.Index(out, "</head>") >= 0 && !strings.Contains(out, crossOriginInterceptMarker+crossOriginInterceptMarker) {
			// marker 应在 </head> 之前
			if strings.Index(out, crossOriginInterceptMarker) > strings.Index(out, "</head>") {
				t.Error("脚本应注入在 </head> 之前")
			}
		}
	})
	t.Run("只有head开标签", func(t *testing.T) {
		html := "<html><head><title>x</title><body></body></html>"
		out := injectScriptsIntoHTML(html)
		if !strings.Contains(out, crossOriginInterceptMarker) {
			t.Fatal("应在 <head...> 之后注入")
		}
	})
	t.Run("无head返回原样", func(t *testing.T) {
		html := "<html>Emby Web</html>"
		if out := injectScriptsIntoHTML(html); out != html {
			t.Error("无 head 应返回原样")
		}
	})
	t.Run("已注入跳过", func(t *testing.T) {
		html := crossOriginInterceptMarker
		if out := injectScriptsIntoHTML(html); out != html {
			t.Error("已含 marker 应跳过")
		}
	})
	t.Logf("✅ injectScriptsIntoHTML 矩阵通过")
}

func TestPatchBasehtmlplayerJS(t *testing.T) {
	t.Run("三元表达式精确命中", func(t *testing.T) {
		src := `var v = getCrossOriginValue() || (player.IsRemote && "DirectPlay" === playMethod ? null : "anonymous");`
		out := patchBasehtmlplayerJS(src)
		if strings.Contains(out, `"anonymous"`) {
			t.Error("精确命中时应整体替换为 null，不残留 anonymous")
		}
	})
	t.Run("getCrossOriginValue兑底anonymous替换", func(t *testing.T) {
		src := `var v = "anonymous";`
		if !strings.Contains(src, "getCrossOriginValue") {
			src = `function getCrossOriginValue(){return "anonymous";}`
		}
		out := patchBasehtmlplayerJS(src)
		if strings.Contains(out, `"anonymous"`) {
			t.Error("getCrossOriginValue 分支应替换 anonymous 为 null")
		}
	})
	t.Run("无匹配原样", func(t *testing.T) {
		src := `var a=1;`
		if out := patchBasehtmlplayerJS(src); out != src {
			t.Error("无匹配应返回原样")
		}
	})
	t.Logf("✅ patchBasehtmlplayerJS 矩阵通过")
}

func TestPatchPluginJS(t *testing.T) {
	t.Run("crossOrigin赋值被清除", func(t *testing.T) {
		src := `if(a)&&(elem.crossOrigin=value);`
		out := patchPluginJS(src)
		if strings.Contains(out, "elem.crossOrigin=") && strings.Contains(src, "elem.crossOrigin=") {
			if out == src {
				t.Error("pluginCrossOriginRE 未清除 crossOrigin 赋值")
			}
		}
	})
	t.Run("字幕流crossOrigin被清除", func(t *testing.T) {
		src := `&& (elem.crossOrigin = initialSubtitleStream)`
		out := patchPluginJS(src)
		if out == src {
			t.Error("pluginCrossOriginPatternRE 未清除字幕流 crossOrigin")
		}
	})
	t.Logf("✅ patchPluginJS 矩阵通过")
}

func TestIsPatchedJSPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/emby/web/modules/htmlvideoplayer/basehtmlplayer.js", true},
		{"/web/modules/htmlvideoplayer/plugin.js", true},
		{"/emby/web/scripts/player.js", false},
		{"/basehtmlplayer.js", false},
		{"/emby/web/modules/htmlvideoplayer/plugin.min.js", false},
	}
	for _, c := range cases {
		if got := isPatchedJSPath(c.path); got != c.want {
			t.Errorf("isPatchedJSPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
	t.Logf("✅ isPatchedJSPath 矩阵通过")
}

// ================================================================
// 修复4：matchMediaRoute — MEDIA_ROUTES 通用拦截面
// ================================================================

func TestMatchMediaRoute(t *testing.T) {
	cases := []struct {
		path string
		want string
		ok   bool
	}{
		{"/videos/123/movie.mkv", "123", true},
		{"/video", "", false},
		{"/emby/videos/123/movie.mkv", "123", true},
		{"/audio/456/song.flac", "456", true},
		{"/emby/items/789/download", "789", true},
		{"/items/789/file", "789", true},
		{"/sync/jobitems/111/file", "111", true},
		{"/emby/sync/jobitems/222/file", "222", true},
		{"/videos/123/subtitles", "", false}, // nonMediaNames
		{"/videos/123/stream", "", false},    // /stream 由 isStaticDirectStream 管辖
	}
	for _, c := range cases {
		id, ok := matchMediaRoute(c.path)
		if ok != c.ok || id != c.want {
			t.Errorf("matchMediaRoute(%q) = (%q,%v), want (%q,%v)", c.path, id, ok, c.want, c.ok)
		}
	}
	t.Logf("✅ matchMediaRoute 矩阵通过")
}

// TestIsStaticDirectStream 覆盖 /emby/ 前缀与容器后缀场景：
// 客户端（Emby Web）会把改写的 DirectStreamUrl 拼成 /emby/videos/{id}/stream，
// 必须被拦截，否则请求静默透传给 Emby Server → ffmpeg 拉流 → 「无兼容的流」。
func TestIsStaticDirectStream(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/videos/123/stream?Static=true", true},
		{"/Videos/123/Stream?Static=true", true},
		{"/emby/videos/123/stream?Static=true", true},
		{"/emby/Videos/123/stream?Static=true&MediaSourceId=src1", true},
		{"/emby/audio/456/stream?Static=true", true},
		{"/emby/videos/123/stream.mkv?Static=true", true},
		{"/emby/videos/123/stream.iso?Static=true", true},  // ISO 原盘
		{"/emby/videos/123/stream.ts?Static=true", true},   // TS
		{"/emby/videos/123/stream.m2ts?Static=true", true}, // M2TS
		// 生产环境真实复现 URL（外部播放器/Web 播放器均为此形态）
		{"http://192.168.50.250:8097/emby/videos/168357/stream.mkv?Static=true&MediaSourceId=mediasource_168357&api_key=c6fb64e19ec7479db5b3dcdc15ae90bd", true},
		{"/emby/videos/123/stream?Static=false", false},
		{"/emby/videos/123/stream", false},                  // 无 Static
		{"/emby/videos/123/master.m3u8?Static=true", false}, // HLS 转码
		{"/emby/videos/123/movie.mkv?Static=true", false},   // 由 matchMediaRoute 管辖
		{"/emby/items/789/download?Static=true", false},     // 非 stream 路径
		{"/videos/123/stream/extra?Static=true", false},     // 多余层级
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", c.path, nil)
		if got := isStaticDirectStream(req.URL.Path, req); got != c.want {
			t.Errorf("isStaticDirectStream(%q) = %v, want %v", c.path, got, c.want)
		}
	}
	t.Logf("✅ isStaticDirectStream 矩阵通过")
}

func TestExtractAPIKey(t *testing.T) {
	cases := []struct {
		name string
		auth string
		tok  string
		url  string
		want string
	}{
		{"X-Emby-Token优先", "", "abc123", "http://x/", "abc123"},
		{"Authorization带引号", `MediaBrowser Token="key-123"`, "", "http://x/", "key-123"},
		{"Authorization无引号", `MediaBrowser Token=key-456`, "", "http://x/", "key-456"},
		{"查询参数X-Emby-Token", "", "", "http://x/users/u/items/1?X-Emby-Token=qry-789", "qry-789"},
		{"查询参数api_key", "", "", "http://x/emby/videos/1/stream.mkv?api_key=qk-321", "qk-321"},
		{"请求头优先于查询参数", "", "hdr-1", "http://x/items/1?X-Emby-Token=qry-2", "hdr-1"},
		{"空缺省", "", "", "http://x/", ""},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", c.url, nil)
		if c.tok != "" {
			req.Header.Set("X-Emby-Token", c.tok)
		}
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		if got := extractAPIKey(req); got != c.want {
			t.Errorf("%s: extractAPIKey = %q, want %q", c.name, got, c.want)
		}
	}
	t.Logf("✅ extractAPIKey 矩阵通过")
}

// ================================================================
// 修复2/3/4 端到端：Handler 分支（HTML 注入 / JS 修补 / MEDIA_ROUTES 拦截 / 实时兜底）
// ================================================================

// customEmby 返回带 </head> 的 HTML 壳 + htmlvideoplayer JS + 可搜索媒体
func customEmby(t *testing.T, htmlBody, baseJS, pluginJS string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "basehtmlplayer.js"):
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(baseJS))
		case strings.HasSuffix(r.URL.Path, "plugin.js"):
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(pluginJS))
		case strings.HasSuffix(r.URL.Path, "/stream"):
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("stream-video"))
		case r.URL.Path == "/Items/999/PlaybackInfo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"MediaSources":[{"Id":"ms-1","Path":"` + htmlBody + `","Container":"mkv","Name":"real.mkv"}]}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>t</title>` + `</head><body>` + htmlBody + `</body></html>`))
		}
	})
	return httptest.NewServer(mux)
}

func TestHandler_EndToEnd(t *testing.T) {
	t.Run("html_injection", func(t *testing.T) {
		emby := customEmby(t, "Emby Web Body", "//basejs", "//pluginjs")
		defer emby.Close()

		proxy, _ := New(emby.URL)
		req := httptest.NewRequest("GET", emby.URL+"/web/index.html", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		body := rr.Body.String()
		if !strings.Contains(body, crossOriginInterceptMarker) {
			t.Error("HTML 响应应注入 crossOrigin 脚本")
		}
		if !strings.Contains(body, "Emby Web Body") {
			t.Error("应保留原页面内容")
		}
		if cc := rr.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
			t.Error("注入后应禁用缓存，got Cache-Control =", cc)
		}
	})

	t.Run("basehtmlplayer_js_patch", func(t *testing.T) {
		baseJS := `var v = (player.IsRemote && "DirectPlay" === playMethod ? null : "anonymous");`
		emby := customEmby(t, "Emby Web Body", baseJS, "//pluginjs")
		defer emby.Close()

		proxy, _ := New(emby.URL)
		req := httptest.NewRequest("GET", emby.URL+"/emby/web/modules/htmlvideoplayer/basehtmlplayer.js", nil)
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		body := rr.Body.String()
		if strings.Contains(body, `"anonymous"`) {
			t.Error("basehtmlplayer.js 中 anonymous 应被替换为 null")
		}
	})

	t.Run("plugin_js_patch", func(t *testing.T) {
		pluginJS := `if(a)&&(elem.crossOrigin=value);&& (elem.crossOrigin = initialSubtitleStream)`
		emby := customEmby(t, "Emby Web Body", "//basejs", pluginJS)
		defer emby.Close()

		proxy, _ := New(emby.URL)
		req := httptest.NewRequest("GET", emby.URL+"/web/modules/htmlvideoplayer/plugin.js", nil)
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		body := rr.Body.String()
		if strings.Contains(body, "elem.crossOrigin=") {
			t.Error("plugin.js 中 crossOrigin 赋值应被清除")
		}
	})

	t.Run("media_route_intercept", func(t *testing.T) {
		emby := customEmby(t, "http://strm.internal/movie.mkv", "//basejs", "//pluginjs")
		defer emby.Close()
		_ = emby.URL

		// 用 mockStrmSrc 作为 STRM 源，确保 302 链路走通
		strmSrc := mockStrmSrc(t, "")
		defer strmSrc.Close()
		strmURL := strmSrc.URL + "/原盘/movie.iso"

		videoEmby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(buildStrmPlaybackInfoResp(strmURL, "src1"))
		})
		defer videoEmby.Close()

		proxy, _ := New(videoEmby.URL)
		// 先 POST PlaybackInfo 填充缓存
		pireq := httptest.NewRequest("POST", videoEmby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
		pirr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(pirr, pireq)

		// /videos/{id}/{name} 应走 HandleMediaStream（302 到 STRM，而非 302 到 Emby）
		req := httptest.NewRequest("GET", videoEmby.URL+"/videos/123/movie.mkv", nil)
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		// STRM URL 带 .iso，修复1 后应被 seek 代理流识别 → 返回 200 且内容来自 strmSrc
		if rr.Code != http.StatusOK {
			t.Fatalf("media route 应被流拦截，code=%d", rr.Code)
		}
	})
}

// ================================================================
// ISO 播放链路端到端验证（修复1）：ISO 必须走 seek 代理流（200/206）
// 而非 302，且 Range 请求透传到 STRM 端点、内容正确
// ================================================================

// isoStrmSrc 模拟 115 ISO STRM 端点：返回固定流数据，并支持 Range（206）
func isoStrmSrc(t *testing.T, content []byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/iso")
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(content)
			return
		}
		// 解析 bytes=start- 或 bytes=start-end
		if !strings.HasPrefix(rng, "bytes=") {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		spec := strings.TrimPrefix(rng, "bytes=")
		parts := strings.SplitN(spec, "-", 2)
		start, err := strconv.Atoi(parts[0])
		if err != nil || start < 0 || start >= len(content) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		end := len(content) - 1
		if len(parts) == 2 && parts[1] != "" {
			if e, eerr := strconv.Atoi(parts[1]); eerr == nil && e < len(content) {
				end = e
			}
		}
		if start > end {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		chunk := content[start : end+1]
		w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(content)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(chunk)
	})
	return httptest.NewServer(mux)
}

func TestISOPlayback_EndToEnd(t *testing.T) {
	content := []byte("ISO-BASE-STREAM-DATA-0123456789ABCDEF")
	isoSrc := isoStrmSrc(t, content)
	defer isoSrc.Close()

	// STRM 源 URL 带 .iso 扩展名（115 ISO 保存名）
	strmURL := isoSrc.URL + "/原盘/阿凡达双碟.iso"
	body := buildStrmPlaybackInfoResp(strmURL, "iso-src-1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	// 1. POST PlaybackInfo → 缓存 STRM 源元数据（meta.name 由修复1 从 STRM URL 解析出 .iso）
	piReq := httptest.NewRequest("POST", emby.URL+"/Items/888/PlaybackInfo", strings.NewReader("{}"))
	piRR := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(piRR, piReq)
	if piRR.Code != http.StatusOK {
		t.Fatalf("PlaybackInfo 应 200，got %d", piRR.Code)
	}

	// 2. 无 Range 完整请求：ISO 走 seek 代理流 → 200 + 内容来自 STRM 端点（而非 302）
	t.Run("no_range_proxy_stream", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/videos/888/movie.iso", nil)
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("ISO 应走 seek 代理流返回 200，got %d (若是 302 说明修复1 未生效)", rr.Code)
		}
		if rr.Body.String() != string(content) {
			t.Errorf("ISO 代理流内容应等于 STRM 源内容，got %q", rr.Body.String())
		}
	})

	// 3. 带 Range 的 seek 请求：ISO 应透传 Range 给 STRM 端点 → 206 + 局部内容
	t.Run("range_seek_proxy_stream", func(t *testing.T) {
		req := httptest.NewRequest("GET", emby.URL+"/videos/888/movie.iso", nil)
		req.Header.Set("Range", "bytes=5-14")
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, req)

		if rr.Code != http.StatusPartialContent {
			t.Fatalf("Range 请求应返回 206，got %d", rr.Code)
		}
		want := string(content[5:15])
		if got := rr.Body.String(); got != want {
			t.Errorf("206 内容应等于 STRM 局部数据 %q，got %q", want, got)
		}
		if cr := rr.Header().Get("Content-Range"); cr == "" {
			t.Error("206 响应应透传 Content-Range")
		}
	})

	// 4. 对比：.mkv（非 seek 格式）仍走 302 重定向链
	t.Run("mkv_stays_302", func(t *testing.T) {
		strmMkv := isoSrc.URL + "/电影/普通.mkv"
		mkvBody := buildStrmPlaybackInfoResp(strmMkv, "mkv-src-1")
		embyMkv := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mkvBody)
		})
		defer embyMkv.Close()

		proxyMkv, _ := New(embyMkv.URL)
		piReq := httptest.NewRequest("POST", embyMkv.URL+"/Items/999/PlaybackInfo", strings.NewReader("{}"))
		piRR := httptest.NewRecorder()
		proxyMkv.Handler().ServeHTTP(piRR, piReq)

		req := httptest.NewRequest("GET", embyMkv.URL+"/videos/999/movie.mkv", nil)
		rr := httptest.NewRecorder()
		proxyMkv.Handler().ServeHTTP(rr, req)

		if rr.Code != http.StatusFound {
			t.Fatalf("mkv 应走 302 重定向，got %d", rr.Code)
		}
		// Location 头对中文路径会做 percent 编码，这里解码后比较
		loc := rr.Header().Get("Location")
		if unescaped, uerr := url.QueryUnescape(loc); uerr == nil {
			loc = unescaped
		}
		if loc != strmMkv {
			t.Errorf("302 Location 应等于 STRM 源 %q，got %q", strmMkv, loc)
		}
	})

	// 5. 生产真实形态回归：/emby 前缀 + 裸 /stream（无扩展名）+ Static=true
	// Emby Web / 原生播放器用的是 forceDirectPlay 注入的 DirectStreamUrl：
	// /videos/{id}/stream?Static=true（不带扩展名），客户端 API 基址含 /emby，会拼成
	// /emby/videos/{id}/stream。修复前该路径既不匹配 isStaticDirectStream（缺 /emby 支持），
	// 又被 matchMediaRoute 主动跳过（裸 /stream 后缀），于是被静默透传给 Emby Server，
	// 由其 ffmpeg 拉流失败，表现为 8097 端口「无法兼容的流」。
	// 注意：必须用裸 /stream；带扩展名（如 /stream.iso）会被 matchMediaRoute 命中，无法复现。
	t.Run("emby_prefix_bare_stream_route", func(t *testing.T) {
		// 只验证镜像格式：m2ts/ts 已从默认强制代理列表移除（普通流，302 可用）
		for _, ext := range []string{"iso"} {
			ext := ext
			t.Run(ext, func(t *testing.T) {
				src := isoSrc.URL + "/原盘/阿凡达." + ext
				sid := "src-" + ext
				eb := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write(buildStrmPlaybackInfoResp(src, sid))
				})
				defer eb.Close()

				px, _ := New(eb.URL)

				piReq := httptest.NewRequest("POST", eb.URL+"/Items/777/PlaybackInfo", strings.NewReader("{}"))
				piRR := httptest.NewRecorder()
				px.Handler().ServeHTTP(piRR, piReq)
				if piRR.Code != http.StatusOK {
					t.Fatalf("PlaybackInfo 应 200，got %d", piRR.Code)
				}

				streamURL := eb.URL + "/emby/videos/777/stream?Static=true&MediaSourceId=" + sid
				req := httptest.NewRequest("GET", streamURL, nil)
				rr := httptest.NewRecorder()
				px.Handler().ServeHTTP(rr, req)

				if rr.Code != http.StatusOK {
					t.Fatalf("[%s] /emby 裸 stream 应走 seek 代理流 200（修复前会透传 Emby 而失败），got %d", ext, rr.Code)
				}
				if rr.Body.String() != string(content) {
					t.Errorf("[%s] 代理流内容应等于 STRM 源（修复前透传 Emby 会拿到 PlaybackInfo JSON），got %q", ext, rr.Body.String())
				}
			})
		}
	})

	t.Logf("✅ ISO 播放链路端到端验证通过：ISO 走 seek 代理流(200/206)且 Range 透传，mkv 仍走 302")
}

// ================================================================
// 上游告警收敛：客户端取消过滤 + 重复抑制
// ================================================================

// isClientGone 只应把「客户端主动断开」判为真，真实上游故障不受影响
func TestIsClientGone(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"canceled", context.Canceled, true},
		{"wrapped_canceled", fmt.Errorf("proxy: %w", context.Canceled), true},
		{"net_closed", net.ErrClosed, true},
		{"deadline", context.DeadlineExceeded, false},
		{"dial_refused", errors.New("dial tcp 192.168.50.250:8096: connect: connection refused"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := isClientGone(c.err); got != c.want {
			t.Errorf("isClientGone(%s) = %v, want %v", c.name, got, c.want)
		}
	}
	t.Logf("✅ 客户端取消过滤：canceled/net.ErrClosed 判真，上游故障/超时不受影响")
}

// warnThrottle 窗口内抑制同类告警、跨窗口恢复并报告抑制条数
func TestWarnThrottle(t *testing.T) {
	// nil 抑制器：始终放行（防御性，避免调用方未初始化时静默丢日志）
	var nilThrottle *warnThrottle
	if emit, _ := nilThrottle.allow("k"); !emit {
		t.Error("nil 抑制器应始终放行")
	}

	th := newWarnThrottle(time.Minute)
	if emit, dropped := th.allow("a"); !emit || dropped != 0 {
		t.Errorf("首次应放行且无抑制，got emit=%v dropped=%d", emit, dropped)
	}
	for i := 0; i < 3; i++ {
		if emit, _ := th.allow("a"); emit {
			t.Error("窗口内重复告警应被抑制")
		}
	}
	if emit, _ := th.allow("b"); !emit {
		t.Error("不同 key 不应被相互抑制")
	}

	// 把 a 的最近放行时间拨到窗口之外 → 再次放行并报告累计的 3 条
	th.mu.Lock()
	th.seen["a"].last = time.Now().Add(-2 * time.Minute)
	th.mu.Unlock()
	if emit, dropped := th.allow("a"); !emit || dropped != 3 {
		t.Errorf("跨窗口应放行且报告抑制 3 条，got emit=%v dropped=%d", emit, dropped)
	}

	// window<=0：不抑制
	th0 := newWarnThrottle(0)
	th0.allow("x")
	if emit, _ := th0.allow("x"); !emit {
		t.Error("window=0 时不应抑制")
	}

	// key 数超上限时重置，避免无界增长
	thc := newWarnThrottle(time.Minute)
	for i := 0; i < upstreamWarnMaxKeys+5; i++ {
		thc.allow("k" + strconv.Itoa(i))
	}
	thc.mu.Lock()
	n := len(thc.seen)
	thc.mu.Unlock()
	if n > upstreamWarnMaxKeys {
		t.Errorf("key 数应受上限约束，got %d", n)
	}
	t.Logf("✅ 上游告警抑制：窗口内去重、跨窗口报告抑制条数、key 数受上限约束")
}

// ================================================================
// 上游请求/响应头收敛（A1/A2/A3）
// ================================================================

func TestStripConditionalRequestHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT")
	h.Set("If-None-Match", `"v1"`)
	h.Set("If-Range", `"v1"`)
	h.Set("Authorization", "Bearer x")

	stripConditionalRequestHeaders(h)

	for _, k := range []string{"If-Modified-Since", "If-None-Match", "If-Range"} {
		if got := h.Get(k); got != "" {
			t.Errorf("%s 应被剥离，got %q", k, got)
		}
	}
	if h.Get("Authorization") == "" {
		t.Error("无关请求头不应被误删")
	}
	t.Logf("✅ 条件请求头剥离：命中项删除、其他头保留")
}

func TestStripBodyValidators(t *testing.T) {
	h := http.Header{}
	h.Set("Content-MD5", "Q2hlY2sgSW50ZWdyaXR5IQ==")
	h.Set("ETag", `"v1"`)
	h.Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
	h.Set("Content-Type", "text/html")

	stripBodyValidators(h)

	for _, k := range []string{"Content-MD5", "ETag", "Last-Modified"} {
		if got := h.Get(k); got != "" {
			t.Errorf("%s 应被剥离，got %q", k, got)
		}
	}
	if h.Get("Content-Type") == "" {
		t.Error("无关响应头不应被误删")
	}
	t.Logf("✅ 正文校验头剥离：Content-MD5/ETag/Last-Modified 删除、其他头保留")
}

func TestNewUpstreamTransport_NoEnvProxy(t *testing.T) {
	tr := newUpstreamTransport()
	if tr == nil {
		t.Fatal("transport 不应为 nil")
	}
	if tr.Proxy != nil {
		t.Error("上游 transport 必须显式关闭环境变量代理（Proxy=nil）")
	}
	if !tr.ForceAttemptHTTP2 {
		t.Error("应保留 DefaultTransport 默认（ForceAttemptHTTP2=true）")
	}
	if newUpstreamTransport() == tr {
		t.Error("每次应返回独立 transport，避免 client 间共享可变状态")
	}
	t.Logf("✅ 上游 transport：直连（Proxy=nil）、保留默认、实例独立")
}

func TestServePatchedJS_StripsValidatorsAndConditionalHeaders(t *testing.T) {
	var gotIfNoneMatch, gotIfModifiedSince string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIfNoneMatch = r.Header.Get("If-None-Match")
		gotIfModifiedSince = r.Header.Get("If-Modified-Since")
		w.Header().Set("Content-Type", "application/javascript")
		w.Header().Set("ETag", `"js-v1"`)
		w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
		w.Header().Set("Content-MD5", "Q2hlY2sgSW50ZWdyaXR5IQ==")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`var a = foo.IsRemote && "DirectPlay" === foo ? null : "anonymous";`))
	}))
	defer upstream.Close()

	p, err := New(upstream.URL)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://proxy.web/web/modules/htmlvideoplayer/basehtmlplayer.js", nil)
	req.Header.Set("If-None-Match", `"js-v1"`)
	req.Header.Set("If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT")
	rr := httptest.NewRecorder()
	p.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if gotIfNoneMatch != "" || gotIfModifiedSince != "" {
		t.Errorf("转发时应剥离条件请求头，upstream 仍收到 If-None-Match=%q If-Modified-Since=%q",
			gotIfNoneMatch, gotIfModifiedSince)
	}
	for _, k := range []string{"ETag", "Last-Modified", "Content-MD5"} {
		if v := rr.Header().Get(k); v != "" {
			t.Errorf("JS 正文改写后应剥离校验头 %s，got %q", k, v)
		}
	}
	if strings.Contains(rr.Body.String(), `"anonymous"`) {
		t.Errorf("JS 应被修补（去掉 anonymous），got: %s", rr.Body.String())
	}
	t.Logf("✅ servePatchedJS：条件头不进上游、校验头不出响应、正文已修补")
}

func TestServeHTMLInjected_StripsBodyValidators(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", `"html-v1"`)
		w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
		w.Header().Set("Content-MD5", "Q2hlY2sgSW50ZWdyaXR5IQ==")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html><head></head><body>Emby</body></html>"))
	}))
	defer upstream.Close()

	p, err := New(upstream.URL)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://proxy.web/web/index.html", nil)
	rr := httptest.NewRecorder()
	p.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), crossOriginInterceptMarker) {
		t.Fatalf("应注入 crossOrigin 脚本，got: %s", rr.Body.String())
	}
	for _, k := range []string{"ETag", "Last-Modified", "Content-MD5"} {
		if v := rr.Header().Get(k); v != "" {
			t.Errorf("HTML 正文改写后应剥离校验头 %s，got %q", k, v)
		}
	}
	t.Logf("✅ serveHTMLInjected：注入生效且校验头（含 Content-MD5）已剥离")
}

// ================================================================
// 反代优化 O1/O2：媒体 302 缓存有效期提示 + 全局 Referrer-Policy
// ================================================================

// mediaRedirectCacheControl：带签名 t 参数时按剩余有效期封顶，无法解析签名则不缓存
func TestMediaRedirectCacheControl(t *testing.T) {
	longFuture := time.Now().Add(10 * time.Minute).Unix()
	past := time.Now().Add(-1 * time.Minute).Unix()

	cases := []struct {
		name string
		url  string
		want string
	}{
		{"无t参数→no-store", "https://cdn.115.com/x.mkv", "no-store"},
		{"t非法→no-store", "https://cdn.115.com/x.mkv?t=abc", "no-store"},
		{"t已过期→no-store", fmt.Sprintf("https://cdn.115.com/x.mkv?t=%d", past), "no-store"},
		{"URL解析失败→no-store", "http://[::1", "no-store"},
		{"t远期→封顶playbackURLCacheTTL", fmt.Sprintf("https://cdn.115.com/x.mkv?t=%d", longFuture), "private, max-age=90"},
	}
	for _, c := range cases {
		if got := mediaRedirectCacheControl(c.url); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	// t 剩余约 30s（< 90s）→ max-age 取剩余时长
	got := mediaRedirectCacheControl(fmt.Sprintf("https://cdn.115.com/x.mkv?t=%d", time.Now().Add(30*time.Second).Unix()))
	var n int
	if _, err := fmt.Sscanf(got, "private, max-age=%d", &n); err != nil {
		t.Fatalf("t 有效时应为 private, max-age=N，got %q (%v)", got, err)
	}
	if n < 27 || n > 30 {
		t.Errorf("max-age 应≈30（剩余签名有效期），got %d", n)
	}
	t.Logf("✅ mediaRedirectCacheControl 矩阵通过（有效t→private, max-age=剩余；其余→no-store）")
}

// 媒体 302（缓存命中 + 解析后）都应下发 Cache-Control
func TestHandleMediaStream_302SetsCacheControl(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/video.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	piReq := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
	proxy.Handler().ServeHTTP(httptest.NewRecorder(), piReq)

	// 首次：解析重定向链后 302
	rr := httptest.NewRecorder()
	proxy.HandleMediaStream(rr, httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil))
	if rr.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rr.Code)
	}
	// mockStrmSrc 直链无签名 t 参数 → no-store（避免缓存短时直链）
	if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("无签名 t 参数的直链 302 应 no-store，got %q", cc)
	}

	// 第二次：缓存命中 302，同样应带 Cache-Control
	rr2 := httptest.NewRecorder()
	proxy.HandleMediaStream(rr2, httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil))
	if rr2.Code != http.StatusFound {
		t.Fatalf("cache hit status = %d, want 302", rr2.Code)
	}
	if cc := rr2.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("缓存命中的 302 也应带 Cache-Control，got %q", cc)
	}
	t.Logf("✅ 媒体 302 均下发 Cache-Control（解析后 + 缓存命中）")
}

// 全局 Referrer-Policy: no-referrer（302 与 HTML 透传分支均生效）
func TestHandler_SetsReferrerPolicy(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/video.mkv"
	body := buildStrmPlaybackInfoResp(strmURL, "src1")

	emby := mockEmby(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	defer emby.Close()

	proxy, _ := New(emby.URL)

	t.Run("media_302", func(t *testing.T) {
		piReq := httptest.NewRequest("POST", emby.URL+"/Items/123/PlaybackInfo", strings.NewReader("{}"))
		proxy.Handler().ServeHTTP(httptest.NewRecorder(), piReq)

		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, httptest.NewRequest("GET", emby.URL+"/Videos/123/stream?Static=true&MediaSourceId=src1", nil))
		if rr.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rr.Code)
		}
		if got := rr.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("302 响应应带 Referrer-Policy: no-referrer，got %q", got)
		}
	})

	t.Run("html_passthrough", func(t *testing.T) {
		rr := httptest.NewRecorder()
		proxy.Handler().ServeHTTP(rr, httptest.NewRequest("GET", emby.URL+"/web/index.html", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr.Code)
		}
		if got := rr.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("HTML 透传响应应带 Referrer-Policy: no-referrer，got %q", got)
		}
	})
	t.Logf("✅ 全局 Referrer-Policy: no-referrer（302 与 HTML 分支均生效）")
}

func TestRedactURLForLog(t *testing.T) {
	got := redactURLForLog("https://cdn.115.com/path/movie.iso?t=123&sig=secret#frag")
	if got != "https://cdn.115.com/path/movie.iso" {
		t.Fatalf("redacted = %q", got)
	}
	if redactURLForLog("not-a-url") != "<invalid-url>" {
		t.Fatal("invalid URL should be redacted")
	}
}

// TestForceDirectPlay_ApiKeyInjection 覆盖 issue #3 的 DirectlyStreamUrl 令牌注入：
// 浏览器 <video> 不能带 X-Emby-Token 头，媒体 URL 必须自带 api_key。
func TestForceDirectPlay_ApiKeyInjection(t *testing.T) {
	cases := []struct {
		name        string
		target      string
		headerToken string
		authHeader  string
		sourceID    string
		mediaType   string
		origURL     string
		want        string
	}{
		{
			name:        "X-Emby-Token header",
			target:      "/Items/123/PlaybackInfo",
			headerToken: "tok+en",
			sourceID:    "src1",
			mediaType:   "Video",
			want:        "/videos/123/stream?Static=true&MediaSourceId=src1&api_key=tok%2Ben",
		},
		{
			name:      "api_key query",
			target:    "/Items/123/PlaybackInfo?api_key=tok%2Ben",
			sourceID:  "src1",
			mediaType: "Video",
			want:      "/videos/123/stream?Static=true&MediaSourceId=src1&api_key=tok%2Ben",
		},
		{
			name:       "Authorization MediaBrowser Token",
			target:     "/Items/123/PlaybackInfo",
			authHeader: `MediaBrowser Token="tok+en"`,
			sourceID:   "src1",
			mediaType:  "Video",
			want:       "/videos/123/stream?Static=true&MediaSourceId=src1&api_key=tok%2Ben",
		},
		{
			name:        "request token wins over original URL",
			target:      "/Items/123/PlaybackInfo",
			headerToken: "req-token",
			sourceID:    "src1",
			mediaType:   "Video",
			origURL:     "/videos/123/stream?api_key=orig-token",
			want:        "/videos/123/stream?Static=true&MediaSourceId=src1&api_key=req-token",
		},
		{
			name:      "fallback original api_key without leaking host",
			target:    "/Items/123/PlaybackInfo",
			sourceID:  "src1",
			mediaType: "Video",
			origURL:   "http://emby.internal:8096/videos/123/stream?Static=true&MediaSourceId=src1&api_key=orig%2Btoken",
			want:      "/videos/123/stream?Static=true&MediaSourceId=src1&api_key=orig%2Btoken",
		},
		{
			name:      "fallback original X-Emby-Token",
			target:    "/Items/123/PlaybackInfo",
			sourceID:  "src1",
			mediaType: "Video",
			origURL:   "/videos/123/stream?X-Emby-Token=orig-token",
			want:      "/videos/123/stream?Static=true&MediaSourceId=src1&api_key=orig-token",
		},
		{
			name:      "no token must not append empty api_key",
			target:    "/Items/123/PlaybackInfo",
			sourceID:  "src1",
			mediaType: "Video",
			want:      "/videos/123/stream?Static=true&MediaSourceId=src1",
		},
		{
			name:        "audio path with escaped source id",
			target:      "/Items/123/PlaybackInfo",
			headerToken: "tok+en",
			sourceID:    "src+1",
			mediaType:   "Audio",
			want:        "/audio/123/stream?Static=true&MediaSourceId=src%2B1&api_key=tok%2Ben",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.target, nil)
			if tc.headerToken != "" {
				req.Header.Set("X-Emby-Token", tc.headerToken)
			}
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}

			ms := map[string]interface{}{
				"Id":   tc.sourceID,
				"Type": tc.mediaType,
			}
			if tc.origURL != "" {
				ms["DirectStreamUrl"] = tc.origURL
			}
			data := map[string]interface{}{"MediaSources": []interface{}{ms}}

			(&Proxy{}).forceDirectPlay(data, req)

			sources := data["MediaSources"].([]interface{})
			got, _ := sources[0].(map[string]interface{})["DirectStreamUrl"].(string)
			if got != tc.want {
				t.Errorf("DirectStreamUrl = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPlaybackInfo_StrmSource_ApiKeyEndToEnd 复现 issue #3 的真实链路：
// PlaybackInfo 下发的 DirectStreamUrl 只有 URL 参数凭据，浏览器据此拉流。
func TestPlaybackInfo_StrmSource_ApiKeyEndToEnd(t *testing.T) {
	strmSrc := mockStrmSrc(t, "")
	defer strmSrc.Close()
	strmURL := strmSrc.URL + "/movie.mkv"

	mux := http.NewServeMux()
	mux.HandleFunc("/Items/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/PlaybackInfo") {
			w.WriteHeader(http.StatusOK)
			return
		}
		token := r.Header.Get("X-Emby-Token")
		if token == "" {
			token = r.URL.Query().Get("X-Emby-Token")
		}
		if token != "token-a" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		// 模拟 Emby 原生 PlaybackInfo：DirectStreamUrl 自带 api_key。
		var data map[string]interface{}
		if err := json.Unmarshal(buildStrmPlaybackInfoResp(strmURL, "src1"), &data); err != nil {
			t.Errorf("unmarshal playback info: %v", err)
			return
		}
		ms := data["MediaSources"].([]interface{})[0].(map[string]interface{})
		ms["DirectStreamUrl"] = "/videos/123/stream?Static=true&MediaSourceId=src1&api_key=token-a"
		out, _ := json.Marshal(data)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	})
	// DirectStreamUrl 使用小写 /videos/，ServeMux 大小写敏感，这里必须同形。
	mux.HandleFunc("/videos/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "token-a" && r.Header.Get("X-Emby-Token") != "token-a" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Location", strmURL)
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	emby := httptest.NewServer(mux)
	defer emby.Close()

	proxy, err := New(emby.URL)
	if err != nil {
		t.Fatal(err)
	}

	piReq := httptest.NewRequest(http.MethodPost, emby.URL+"/Items/123/PlaybackInfo", nil)
	piReq.Header.Set("X-Emby-Token", "token-a")
	piRR := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(piRR, piReq)
	if piRR.Code != http.StatusOK {
		t.Fatalf("PlaybackInfo = %d, body=%s", piRR.Code, piRR.Body.String())
	}
	if got := piRR.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("STRM PlaybackInfo 应带 Cache-Control: no-store，got %q", got)
	}

	var pi map[string]interface{}
	if err := json.Unmarshal(piRR.Body.Bytes(), &pi); err != nil {
		t.Fatal(err)
	}
	directURL, _ := pi["MediaSources"].([]interface{})[0].(map[string]interface{})["DirectStreamUrl"].(string)
	if !strings.Contains(directURL, "api_key=token-a") {
		t.Fatalf("DirectStreamUrl 缺少 api_key: %q", directURL)
	}

	// 浏览器形态：请求不带任何令牌头，认证只靠 URL 里的 api_key。
	streamReq := httptest.NewRequest(http.MethodGet, emby.URL+directURL, nil)
	streamRR := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(streamRR, streamReq)
	if streamRR.Code != http.StatusFound {
		t.Fatalf("带 api_key 的媒体请求 = %d, want 302, body=%s", streamRR.Code, streamRR.Body.String())
	}
	if got := streamRR.Header().Get("Location"); got != strmURL {
		t.Errorf("302 Location = %q, want %q", got, strmURL)
	}

	// 旧行为对照：不带 api_key 时上游应 401，且不能复用 token-a 的缓存。
	anonReq := httptest.NewRequest(http.MethodGet, emby.URL+"/videos/123/stream?Static=true&MediaSourceId=src1", nil)
	anonRR := httptest.NewRecorder()
	proxy.Handler().ServeHTTP(anonRR, anonReq)
	if anonRR.Code != http.StatusUnauthorized {
		t.Fatalf("匿名媒体请求 = %d, want 401（不应复用 token-a 缓存），body=%s", anonRR.Code, anonRR.Body.String())
	}
}
