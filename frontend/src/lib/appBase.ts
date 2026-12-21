// 应用运行时 base 路径：根路径入口返回 ""，飞牛统一网关入口返回 "/app/faststrm"。
// 由服务端注入的 <base href> 决定，避免同一份构建产物硬编码单一入口。

export function getAppBasePath(): string {
  if (typeof document !== "undefined") {
    const baseEl = document.querySelector("base");
    if (baseEl) {
      try {
        const pathname = new URL(baseEl.href, window.location.origin).pathname;
        const normalized = pathname.replace(/\/+$/, "");
        return normalized === "/" ? "" : normalized;
      } catch {
        // ignore and fall through
      }
    }
  }
  if (typeof window !== "undefined") {
    const path = window.location.pathname;
    if (path === "/app/faststrm" || path.startsWith("/app/faststrm/")) {
      return "/app/faststrm";
    }
  }
  return "";
}

export function withAppBase(path: string): string {
  if (!path.startsWith("/")) return path;
  const base = getAppBasePath();
  if (!base) return path;
  if (path === base || path.startsWith(base + "/")) return path;
  return base + path;
}

export function stripAppBase(pathname: string): string {
  const base = getAppBasePath();
  if (!base) return pathname;
  if (pathname === base) return "/";
  if (pathname.startsWith(base + "/")) {
    return pathname.slice(base.length) || "/";
  }
  return pathname;
}

/** 判断前缀是否为可被其他设备访问的 http(s) 地址（排除回环/未指定地址）。 */
export function isUsableHttpPrefix(raw?: string): boolean {
  const s = (raw || "").trim();
  if (!s) return false;
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return false;
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") return false;
  const host = u.hostname.toLowerCase();
  if (!host) return false;
  if (host === "localhost" || host === "0.0.0.0" || host === "::" || host === "[::]") return false;
  if (host === "127.0.0.1" || host.startsWith("127.")) return false;
  return true;
}

/** 当前页面访问 FastStrm 服务所用的基址（用于「填入当前地址」）。 */
export function getCurrentAccessOrigin(): string {
  if (typeof window === "undefined") return "";
  if (!getAppBasePath()) return window.location.origin;
  return `http://${window.location.hostname}:8090`;
}

// Emby webhook 等第三方服务回调不走飞牛统一网关（网关要求 NAS 浏览器登录态）。
// 优先级：配置的 publicBaseUrl > 可用的 strmPrefix > 网关下固定指向独立 8090 端口 > 当前 origin。
// 说明：通过飞牛 fnid 域名 / 自定义 HTTPS 域名访问网关时，window.location.hostname
// 往往不是 Emby 服务器可达的地址，此时应由用户配置 publicBaseUrl 或 strmPrefix。
export function getWebhookOrigin(publicBaseUrl?: string, strmPrefix?: string): string {
  const configured = (publicBaseUrl || "").trim().replace(/\/+$/, "");
  if (configured) return configured;
  const prefix = (strmPrefix || "").trim().replace(/\/+$/, "");
  if (isUsableHttpPrefix(prefix)) return prefix;
  if (!getAppBasePath()) return window.location.origin;
  return `http://${window.location.hostname}:8090`;
}
