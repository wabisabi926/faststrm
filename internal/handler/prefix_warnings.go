package handler

import (
	"net/url"
	"strings"

	"github.com/wabisabi926/faststrm/internal/service/strm"
)

const ipv6LiteralWarning = "检测到 IPv6 地址：家庭宽带 IPv6 前缀通常会随重拨/重启变化，建议改用 DDNS 域名，否则前缀变化后需重新生成全部 STRM 或重新配置回调地址"

// collectSettingsWarnings 收集保存设置时的非阻断提示（不阻止保存，只提醒用户）。
//
// 仅检查本次请求显式提交的字段，未提交的字段不重复提示。
//   - strmPrefix：格式不是 http(s):// 完整地址、回环/0.0.0.0 地址、IPv6 字面量
//   - publicBaseUrl：IPv6 字面量（格式校验已在保存前硬拦截）
func collectSettingsWarnings(strmPrefix *string, publicBaseURL *string) []string {
	warnings := make([]string, 0, 2)
	if strmPrefix != nil {
		raw := strings.TrimSpace(*strmPrefix)
		if raw != "" {
			u, err := url.Parse(raw)
			switch {
			case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
				warnings = append(warnings, "STRM 前缀需为 http(s):// 开头的完整地址（例如 http://192.168.1.10:8090），当前格式可能无法生成可用 STRM")
			case strm.IsIPv6LiteralURL(raw):
				warnings = append(warnings, "STRM 前缀"+ipv6LiteralWarning)
			case strm.IsUnusablePrefix(raw):
				warnings = append(warnings, "STRM 前缀是回环或 0.0.0.0 地址，其他设备无法播放，请填写局域网 IP、DDNS 域名或反向代理地址")
			}
		}
	}
	if publicBaseURL != nil {
		raw := strings.TrimSpace(*publicBaseURL)
		if raw != "" && strm.IsIPv6LiteralURL(raw) {
			warnings = append(warnings, "外部访问地址"+ipv6LiteralWarning)
		}
	}
	return warnings
}
