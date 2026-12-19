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

// Emby webhook 等第三方服务回调不走飞牛统一网关（网关要求 NAS 浏览器登录态），
// 网关 UI 下固定指向独立 8090 端口；根路径访问（含自定义反代）保持当前 origin。
export function getWebhookOrigin(): string {
  if (!getAppBasePath()) return window.location.origin;
  return `http://${window.location.hostname}:8090`;
}
