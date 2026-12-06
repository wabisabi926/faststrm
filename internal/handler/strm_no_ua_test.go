package handler

import (
	"context"
	"testing"

	"github.com/wabisabi926/faststrm/internal/service/rate"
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
		wantForced   bool
	}{
		{
			name:         "no_ua_redirect_becomes_proxy",
			rawUserAgent: "",
			in:           strm.DecisionResult{Decision: strm.DecisionRedirect, Reason: "default_redirect"},
			wantDecision: strm.DecisionProxy,
			wantReason:   "default_redirect -> no_user_agent_force_proxy",
			wantForced:   true,
		},
		{
			name:         "no_ua_proxy_stays_proxy",
			rawUserAgent: "",
			in:           strm.DecisionResult{Decision: strm.DecisionProxy, Reason: "seek_format_force_proxy"},
			wantDecision: strm.DecisionProxy,
			wantReason:   "seek_format_force_proxy",
			wantForced:   false,
		},
		{
			name:         "with_ua_redirect_stays_redirect",
			rawUserAgent: "okhttp/4.12.0",
			in:           strm.DecisionResult{Decision: strm.DecisionRedirect, Reason: "default_redirect"},
			wantDecision: strm.DecisionRedirect,
			wantReason:   "default_redirect",
			wantForced:   false,
		},
		{
			name:         "with_ua_proxy_stays_proxy",
			rawUserAgent: "ExoPlayerLib/2.19.1",
			in:           strm.DecisionResult{Decision: strm.DecisionProxy, Reason: "force_proxy_ua:Infuse"},
			wantDecision: strm.DecisionProxy,
			wantReason:   "force_proxy_ua:Infuse",
			wantForced:   false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, forced := forceProxyWithoutUserAgent(c.rawUserAgent, c.in)
			if got.Decision != c.wantDecision {
				t.Fatalf("decision = %s, want %s", got.Decision, c.wantDecision)
			}
			if got.Reason != c.wantReason {
				t.Fatalf("reason = %q, want %q", got.Reason, c.wantReason)
			}
			if forced != c.wantForced {
				t.Fatalf("forced = %v, want %v", forced, c.wantForced)
			}
		})
	}
}

// TestApplyProxyConcurrencyLimit_NoUaNotDegraded 回归「无 UA 代理在并发满时被降级回 302」：
// 降级 302 会重新踩到 CDN 403 invalid signature，因此不可降级路径必须排队而非回退。
func TestApplyProxyConcurrencyLimit_NoUaNotDegraded(t *testing.T) {
	const account = "no-ua-concurrency-test"
	limit := 1

	// 占满普通流并发计数，模拟已有 1 路代理正在播放
	proxyCountInc(account)
	defer proxyCountDec(account)

	// 可降级（普通流）：并发满 -> 退回 302
	ok, leave, reason, decision := applyProxyConcurrencyLimit(
		context.Background(), account, strm.DecisionProxy, "default_redirect", limit, false)
	if ok {
		t.Fatal("可降级请求在并发满时不应继续代理")
	}
	if decision != strm.DecisionRedirect {
		t.Fatalf("decision = %s, want redirect", decision)
	}
	if leave != nil {
		t.Fatal("降级时不应持有 bottleneck 槽位")
	}
	if reason == "" {
		t.Fatal("降级应给出原因")
	}

	// 不可降级（无 UA 强制代理）：并发满也必须继续代理，走排队等槽位
	ok, leave, _, decision = applyProxyConcurrencyLimit(
		context.Background(), account, strm.DecisionProxy, "no_user_agent_force_proxy", limit, true)
	if !ok {
		t.Fatalf("无 UA 强制代理不应降级，decision=%s", decision)
	}
	if decision == strm.DecisionRedirect {
		t.Fatal("无 UA 请求不得降级为 302")
	}
	if leave == nil {
		t.Fatal("不可降级路径必须持有一个可释放的 bottleneck 槽位")
	}
	leave()

	// 清理该账号的 bottleneck，避免影响同包其他用例
	rate.GetRegistry().Clear()
}
