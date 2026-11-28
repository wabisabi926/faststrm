package handler

import (
	"testing"

	"github.com/wabisabi926/faststrm/internal/service/strm"
)

// TestForceProxyWithoutUserAgent 回归「无 User-Agent 请求 302 后 CDN 403」：
// 115 签名直链与申请 UA 绑定，无 UA 请求必须改走服务端代理流；
// 已有 proxy 决策（强制 UA / 原盘 / 显式 mode）不应被改写。
func TestForceProxyWithoutUserAgent(t *testing.T) {
	cases := []struct {
		name         string
		rawUserAgent string
		in           strm.DecisionResult
		wantDecision strm.RouteDecision
		wantReason   string
	}{
		{
			name:         "no_ua_redirect_becomes_proxy",
			rawUserAgent: "",
			in:           strm.DecisionResult{Decision: strm.DecisionRedirect, Reason: "default_redirect"},
			wantDecision: strm.DecisionProxy,
			wantReason:   "default_redirect -> no_user_agent_force_proxy",
		},
		{
			name:         "no_ua_proxy_stays_proxy",
			rawUserAgent: "",
			in:           strm.DecisionResult{Decision: strm.DecisionProxy, Reason: "seek_format_force_proxy"},
			wantDecision: strm.DecisionProxy,
			wantReason:   "seek_format_force_proxy",
		},
		{
			name:         "with_ua_redirect_stays_redirect",
			rawUserAgent: "okhttp/4.12.0",
			in:           strm.DecisionResult{Decision: strm.DecisionRedirect, Reason: "default_redirect"},
			wantDecision: strm.DecisionRedirect,
			wantReason:   "default_redirect",
		},
		{
			name:         "with_ua_proxy_stays_proxy",
			rawUserAgent: "ExoPlayerLib/2.19.1",
			in:           strm.DecisionResult{Decision: strm.DecisionProxy, Reason: "force_proxy_ua:Infuse"},
			wantDecision: strm.DecisionProxy,
			wantReason:   "force_proxy_ua:Infuse",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := forceProxyWithoutUserAgent(c.rawUserAgent, c.in)
			if got.Decision != c.wantDecision {
				t.Fatalf("decision = %s, want %s", got.Decision, c.wantDecision)
			}
			if got.Reason != c.wantReason {
				t.Fatalf("reason = %q, want %q", got.Reason, c.wantReason)
			}
		})
	}
}
