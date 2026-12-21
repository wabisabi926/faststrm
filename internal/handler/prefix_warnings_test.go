package handler

import (
	"strings"
	"testing"
)

func TestCollectSettingsWarnings(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	if got := collectSettingsWarnings(nil, nil); len(got) != 0 {
		t.Fatalf("nil fields should yield no warnings, got %v", got)
	}
	if got := collectSettingsWarnings(strPtr(""), strPtr("")); len(got) != 0 {
		t.Fatalf("empty values should yield no warnings, got %v", got)
	}
	if got := collectSettingsWarnings(strPtr("http://192.168.1.10:8090"), strPtr("https://media.example.com")); len(got) != 0 {
		t.Fatalf("valid values should yield no warnings, got %v", got)
	}

	// IPv6 字面量：STRM 前缀与回调地址都提示改用 DDNS 域名
	for _, raw := range []string{"http://[240e:1234::1]:8090", "https://[2001:db8::10]:8443"} {
		got := collectSettingsWarnings(strPtr(raw), strPtr(raw))
		if len(got) != 2 {
			t.Fatalf("IPv6 literal %q should yield 2 warnings, got %v", raw, got)
		}
		for _, w := range got {
			if !strings.Contains(w, "IPv6") || !strings.Contains(w, "DDNS") {
				t.Fatalf("warning should mention IPv6 and DDNS, got %q", w)
			}
		}
	}

	// 格式错误
	got := collectSettingsWarnings(strPtr("192.168.1.10:8090"), nil)
	if len(got) != 1 || !strings.Contains(got[0], "http(s)://") {
		t.Fatalf("malformed prefix should warn about scheme, got %v", got)
	}

	// 回环 / 0.0.0.0
	for _, raw := range []string{"http://0.0.0.0:8090", "http://127.0.0.1:8090", "http://localhost:8090"} {
		got := collectSettingsWarnings(strPtr(raw), nil)
		if len(got) != 1 || !strings.Contains(got[0], "无法播放") {
			t.Fatalf("unusable prefix %q should warn, got %v", raw, got)
		}
	}
}
