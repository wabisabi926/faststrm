package handler

import (
	"net/http"

	"github.com/zeromicro/go-zero/rest/httpx"

	"github.com/wabisabi926/faststrm/internal/service/netinfo"
)

// HandleNetworkStatus GET /api/network/status
// 返回主 HTTP 服务当前实际监听形态与 allowWebIPv6 开关状态，供设置页展示
// 「是否需重启生效」。source=env 表示 SERVER_HOST 指定了具体地址，开关不生效。
func HandleNetworkStatus(deps EmbyDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		configured := false
		if deps.SettingsStore != nil {
			if s, err := deps.SettingsStore.ReadSettings(); err == nil && s != nil {
				configured = s.Network.AllowWebIPv6
			}
		}
		snap := netinfo.Get()
		restartRequired := snap.Source == "settings" && configured != snap.IPv6
		httpx.OkJson(w, map[string]any{
			"listenAddr":      snap.ListenAddr,
			"port":            snap.Port,
			"source":          snap.Source,
			"allowWebIPv6":    configured,
			"effectiveIPv6":   snap.IPv6,
			"restartRequired": restartRequired,
		})
	}
}
