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

// Emby webhook 等第三方服务回调不走飞牛统一网关（网关要求 NAS 浏览器登录态）。
// 优先级：配置的 publicBaseUrl > 网关下固定指向独立 8090 端口 > 当前 origin。
// 说明：通过飞牛 fnid 域名 / 自定义 HTTPS 域名访问网关时，window.location.hostname
// 往往不是 Emby 服务器可达的地址，此时应由用户配置 publicBaseUrl。
export function getWebhookOrigin(publicBaseUrl?: string): string {
  const configured = (publicBaseUrl || "").trim().replace(/\/+$/, "");
  if (configured) return configured;
  if (!getAppBasePath()) return window.location.origin;
  return `http://${window.location.hostname}:8090`;
}
