// 设置页前缀/回调地址的本地提示（与服务端 prefix_warnings.go 文案保持一致）。
// 仅做非阻断提示，不阻止保存。

const IPV6_WARNING =
  "检测到 IPv6 地址：家庭宽带 IPv6 前缀通常会随重拨/重启变化，建议改用 DDNS 域名，否则前缀变化后需重新生成全部 STRM 或重新配置回调地址";

function parseHttpUrl(raw: string): URL | null {
  try {
    const u = new URL(raw);
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    if (!u.hostname) return null;
    return u;
  } catch {
    return null;
  }
}

export function isIPv6LiteralHost(hostname: string): boolean {
  const h = hostname.trim().toLowerCase().replace(/^\[|\]$/g, "");
  if (!h || !h.includes(":")) return false;
  // 简单校验：只含十六进制、冒号、点号（IPv4 映射），且至少两个冒号
  if (!/^[0-9a-f:.]+$/.test(h)) return false;
  return (h.match(/:/g) || []).length >= 2;
}

/** STRM 前缀提示：格式错误 / 回环地址 / IPv6 字面量。 */
export function getStrmPrefixWarning(raw: string): string | null {
  const s = raw.trim();
  if (!s) return null;
  const u = parseHttpUrl(s);
  if (!u) {
    return "需为 http(s):// 开头的完整地址（例如 http://192.168.1.10:8090），当前格式可能无法生成可用 STRM";
  }
  const host = u.hostname.toLowerCase();
  if (isIPv6LiteralHost(host)) {
    return `STRM 前缀${IPV6_WARNING}`;
  }
  if (host === "localhost" || host === "0.0.0.0" || host === "::" || host === "[::]" || host === "127.0.0.1" || host.startsWith("127.")) {
    return "当前是回环或 0.0.0.0 地址，其他设备无法播放，请填写局域网 IP、DDNS 域名或反向代理地址";
  }
  return null;
}

/** 外部访问地址（publicBaseUrl）提示：仅 IPv6 字面量（格式由后端硬校验）。 */
export function getPublicBaseUrlWarning(raw: string): string | null {
  const s = raw.trim();
  if (!s) return null;
  const u = parseHttpUrl(s);
  if (!u) return null;
  if (isIPv6LiteralHost(u.hostname)) {
    return `外部访问地址${IPV6_WARNING}`;
  }
  return null;
}
