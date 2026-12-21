import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { RefreshCw } from "lucide-react";
import axiosInstance from "@/lib/axios";
import { getAppBasePath, getCurrentAccessOrigin } from "@/lib/appBase";
import { getPublicBaseUrlWarning, getStrmPrefixWarning } from "@/lib/prefixCheck";
import { CollapsibleSection } from "./GeneralSettingsTab";
import type { Settings as SettingsType } from "./types";

interface NetworkStatus {
  listenAddr?: string;
  source?: string;
  allowWebIPv6?: boolean;
  effectiveIPv6?: boolean;
  restartRequired?: boolean;
}

interface ProxyStatus {
  running?: boolean;
  listenAddr?: string;
  addr?: string;
  allowIPv6?: boolean;
  clientAddr?: string;
}

/**
 * 设置 → 网络中心：服务状态（只读）、访问地址（STRM 前缀 / 外部访问地址）、
 * IPv6 监听（8090 主服务开关；8097 反代状态与入口）、公网访问指引。
 */
export default function NetworkCenterTab() {
  const [data, setData] = useState<SettingsType>({});
  const [initialData, setInitialData] = useState<SettingsType>({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [confirmWebIPv6Open, setConfirmWebIPv6Open] = useState(false);
  const [confirmProxyIPv6Open, setConfirmProxyIPv6Open] = useState(false);
  const [networkStatus, setNetworkStatus] = useState<NetworkStatus | null>(null);
  const [proxyStatus, setProxyStatus] = useState<ProxyStatus | null>(null);
  const [statusLoading, setStatusLoading] = useState(false);

  const loadStatus = useCallback(async () => {
    setStatusLoading(true);
    try {
      const [netResp, proxyResp] = await Promise.all([
        axiosInstance.get("/api/network/status").catch(() => null),
        axiosInstance.get("/api/emby/proxy/status").catch(() => null),
      ]);
      setNetworkStatus(netResp?.data || null);
      setProxyStatus(proxyResp?.data || null);
    } finally {
      setStatusLoading(false);
    }
  }, []);

  const loadSettings = useCallback(async () => {
    try {
      const resp = await axiosInstance.get("/api/settings");
      const settings = resp.data || {};
      setData(settings);
      setInitialData(settings);
    } catch (err) {
      console.error("加载网络设置失败:", err);
      toast.error("加载设置失败");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadSettings();
    void loadStatus();
  }, [loadSettings, loadStatus]);

  const allowWebIPv6 = data.network?.allowWebIPv6 ?? false;
  const embyProxyPort = data.emby?.proxyPort ?? 0;
  const proxyAllowIPv6 = data.emby?.proxyAllowIPv6 ?? false;
  const strmPrefixWarning = getStrmPrefixWarning(data.strmPrefix || "");
  const publicBaseUrlWarning = getPublicBaseUrlWarning(data.publicBaseUrl || "");
  const underGateway = Boolean(getAppBasePath());

  const onSave = async () => {
    setSaving(true);
    try {
      const same = (a: unknown, b: unknown) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
      const patch: Record<string, unknown> = {};
      const strmPrefix = (data.strmPrefix ?? "").trim();
      const initialPrefix = (initialData.strmPrefix ?? "").trim();
      if (!same(strmPrefix, initialPrefix)) patch.strmPrefix = strmPrefix;
      const publicBaseUrl = (data.publicBaseUrl ?? "").trim().replace(/\/+$/, "");
      const initialPublic = (initialData.publicBaseUrl ?? "").trim().replace(/\/+$/, "");
      if (!same(publicBaseUrl, initialPublic)) patch.publicBaseUrl = publicBaseUrl;
      if (allowWebIPv6 !== (initialData.network?.allowWebIPv6 ?? false)) {
        patch.network = { allowWebIPv6 };
      }
      if (Object.keys(patch).length === 0) {
        toast.info("没有需要保存的修改");
        return;
      }
      const resp = await axiosInstance.post("/api/settings", patch);
      const savedMsg = typeof resp.data?.message === "string" ? resp.data.message : "";
      if (resp.data?.restartRequired) {
        toast.warning(savedMsg || "设置已保存，重启 FastStrm 后生效");
      } else {
        toast.success(savedMsg || "保存成功");
      }
      const warnings: unknown = resp.data?.warnings;
      if (Array.isArray(warnings)) {
        for (const warning of warnings) {
          if (typeof warning === "string" && warning.trim()) {
            toast.warning(warning, { duration: 8000 });
          }
        }
      }
      // Emby 反代 IPv6 属于 /api/emby/settings，保存后热重启；失败时回滚开关
      if (proxyAllowIPv6 !== (initialData.emby?.proxyAllowIPv6 ?? false)) {
        try {
          const embyResp = await axiosInstance.post("/api/emby/settings", { proxyAllowIPv6 });
          if (embyResp.data?.success === false) throw new Error("保存失败");
        } catch (proxyErr) {
          console.error("反代 IPv6 切换失败:", proxyErr);
          toast.error("Emby 反代 IPv6 切换失败，已恢复原设置");
          setData((prev) => ({
            ...prev,
            emby: { ...prev.emby, proxyAllowIPv6: initialData.emby?.proxyAllowIPv6 ?? false },
          }));
        }
      }
      await loadSettings();
      await loadStatus();
    } catch (error: unknown) {
      const apiError = error as { response?: { data?: { message?: string; error?: string } } };
      toast.error(apiError.response?.data?.message || apiError.response?.data?.error || "保存失败");
    } finally {
      setSaving(false);
    }
  };

  if (loading) return <div className="text-sm text-muted-foreground">加载中...</div>;

  return (
    <div className="space-y-5">
      {/* 服务状态（只读） */}
      <section className="border rounded-md p-3 sm:p-5 space-y-4">
        <div className="flex items-start justify-between gap-2">
          <div>
            <h2 className="text-base font-medium">服务状态</h2>
            <p className="text-xs text-muted-foreground mt-1">
              当前实际监听形态（只读）；修改 IPv6 开关请展开下方「IPv6 监听」。
            </p>
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void loadStatus()}
            disabled={statusLoading}
          >
            <RefreshCw className={`mr-1 h-3.5 w-3.5 ${statusLoading ? "animate-spin" : ""}`} />
            刷新
          </Button>
        </div>
        <div className="grid grid-cols-1 gap-2 text-xs sm:grid-cols-2">
          <div className="rounded-md border bg-muted/30 px-3 py-2 leading-relaxed">
            <div className="font-medium text-foreground">主服务（管理台 / STRM）</div>
            <div className="mt-1 text-muted-foreground">
              监听 {networkStatus?.listenAddr || "-"}
              {" · "}
              {networkStatus?.effectiveIPv6 ? "IPv4 + IPv6（双栈）" : "IPv4 only"}
              {networkStatus?.source === "env" && " · 已由 SERVER_HOST 指定"}
            </div>
          </div>
          <div className="rounded-md border bg-muted/30 px-3 py-2 leading-relaxed">
            <div className="font-medium text-foreground">Emby 反向代理</div>
            <div className="mt-1 text-muted-foreground">
              {embyProxyPort > 0
                ? proxyStatus?.running
                  ? `运行中 · 监听 ${proxyStatus.listenAddr || proxyStatus.addr || "-"} · ${
                      proxyStatus.allowIPv6 ? "IPv4 + IPv6" : "IPv4 only"
                    }`
                  : "已配置但未运行（请到播放与 Emby 检查）"
                : "未启用"}
            </div>
          </div>
        </div>
        {underGateway && (
          <p className="text-xs text-muted-foreground leading-relaxed">
            当前通过飞牛统一网关（{getAppBasePath()}）访问管理台；Emby / Kodi / Infuse 播放仍走 8090 端口。
          </p>
        )}
      </section>

      {/* 访问地址 */}
      <section className="border rounded-md p-3 sm:p-5 space-y-5">
        <div>
          <h2 className="text-base font-medium">访问地址</h2>
          <p className="text-xs text-muted-foreground mt-1">
            两个地址用途不同：STRM 前缀用于生成播放链接，外部访问地址用于生成 Emby 回调地址。
          </p>
        </div>

        <div className="space-y-3">
          <div className="flex items-center justify-between gap-2">
            <Label htmlFor="strmPrefix">播放地址前缀（STRM 前缀）</Label>
            <button
              type="button"
              className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
              onClick={() => {
                const current = getCurrentAccessOrigin();
                if (current) setData({ ...data, strmPrefix: current });
              }}
            >
              填入当前访问地址
            </button>
          </div>
          <Input
            id="strmPrefix"
            value={data.strmPrefix || ""}
            onChange={(e) => setData({ ...data, strmPrefix: e.target.value })}
            placeholder="http://服务器IP:端口 (如 http://192.168.1.100:8090)"
          />
          <p className="text-xs text-muted-foreground">
            STRM 文件内容的前缀，如 Emby/Jellyfin 的 HTTP 访问地址。系统会自动追加 <code>/api/strm</code>，无需手动添加。
            留空时自动使用本机局域网 IP；需要公网访问时请填 DDNS 域名（不建议填会变化的 IPv6 地址）。
          </p>
          {strmPrefixWarning && (
            <p className="text-xs text-amber-600 dark:text-amber-500">{strmPrefixWarning}</p>
          )}
          <p className="text-xs text-amber-600 dark:text-amber-500">
            修改前缀后，已有 STRM 文件里的地址不会自动更新——需要重新跑一次任务（或生活事件触发重生成）才会生效。
          </p>
        </div>

      </section>

      <CollapsibleSection
        title="高级：回调地址"
        description="仅在需要通过飞牛网关或域名生成 Emby 回调地址时填写；普通用户留空即可。"
        summary={data.publicBaseUrl || "留空 · 自动使用 STRM 前缀"}
      >
        <div className="space-y-2">
          <Label htmlFor="publicBaseUrl">外部访问地址（可选）</Label>
          <Input
            id="publicBaseUrl"
            placeholder="http://192.168.1.10:8090"
            value={data.publicBaseUrl || ""}
            onChange={(e) => setData({ ...data, publicBaseUrl: e.target.value })}
          />
          <p className="text-xs text-muted-foreground">
            用于生成 Emby 回调地址。留空时自动使用 STRM 前缀（或当前访问地址）；不影响 STRM 前缀。
          </p>
          {publicBaseUrlWarning && (
            <p className="text-xs text-amber-600 dark:text-amber-500">{publicBaseUrlWarning}</p>
          )}
        </div>
      </CollapsibleSection>

      <div className="sticky bottom-0 z-10 flex items-center gap-2 border-t bg-background/95 py-3 backdrop-blur-sm">
        <Button disabled={saving} onClick={onSave} className="flex-1 sm:flex-initial">
          {saving ? "保存中..." : "保存网络设置"}
        </Button>
      </div>

      {/* IPv6 监听（高风险，默认折叠） */}
      <CollapsibleSection
        title="IPv6 监听（高风险）"
        description="默认关闭 IPv6，仅监听 IPv4。IPv6 没有 NAT，开启后对应端口会直接暴露在公网 IPv6 上；仅确有需要时主动开启。"
        summary={
          networkStatus
            ? `主服务 ${networkStatus.effectiveIPv6 ? "已开启 IPv6（双栈）" : "默认关闭（IPv4 only）"}${
                embyProxyPort > 0 ? ` · 反代 ${proxyStatus?.allowIPv6 ? "已开启 IPv6" : "IPv4 only"}` : ""
              }`
            : allowWebIPv6
              ? "主服务已允许 IPv6（重启后生效）"
              : "默认关闭（仅 IPv4）"
        }
      >
        <div className="space-y-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-2">
          <label
            htmlFor="allowWebIPv6"
            className="flex items-start gap-3 min-h-[36px] cursor-pointer select-none"
          >
            <span className="flex items-center justify-center shrink-0 pt-1">
              <input
                id="allowWebIPv6"
                type="checkbox"
                className="h-4 w-4"
                checked={allowWebIPv6}
                onChange={(e) => {
                  if (!e.target.checked) {
                    setData({ ...data, network: { ...data.network, allowWebIPv6: false } });
                    return;
                  }
                  setConfirmWebIPv6Open(true);
                }}
              />
            </span>
            <span className="min-w-0 flex-1">
              <span className="text-sm font-medium">
                允许 Web 服务监听 IPv6（8090，高风险）
              </span>
              <span className="block text-xs text-muted-foreground mt-0.5">
                默认关闭，仅 IPv4。开启后主服务 8090 将同时监听公网 IPv6，管理台与 /api/strm 均可被 IPv6 访问。
                仅当确有 IPv6 访问需要时开启；家庭宽带 IPv6 前缀会变化，建议配合 DDNS 域名或隧道使用，避免直接填写 IPv6 地址。
              </span>
            </span>
          </label>
          {networkStatus && (
            <div className="text-xs text-muted-foreground leading-relaxed">
              当前监听 {networkStatus.listenAddr || "-"}
              {" · "}
              {networkStatus.effectiveIPv6 ? "IPv4 + IPv6（双栈）" : "IPv4 only"}
              {networkStatus.source === "env" && " · 已由 SERVER_HOST 指定具体地址，此开关不生效"}
            </div>
          )}
          {networkStatus?.restartRequired && (
            <div className="text-xs text-amber-700 dark:text-amber-400 leading-relaxed">
              开关已修改：请重启 FastStrm 后生效（飞牛应用中心停止/启动，或重启容器/程序）。
            </div>
          )}
          {allowWebIPv6 && (
            <div className="text-xs text-amber-700 dark:text-amber-400 leading-relaxed">
              已允许 IPv6：请使用强管理员密码，必要时在路由器/防火墙限制来源。
            </div>
          )}
        </div>

        <div className="space-y-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-2">
          <label
            htmlFor="allowProxyIPv6"
            className="flex items-start gap-3 min-h-[36px] cursor-pointer select-none"
          >
            <span className="flex items-center justify-center shrink-0 pt-1">
              <input
                id="allowProxyIPv6"
                type="checkbox"
                className="h-4 w-4"
                disabled={embyProxyPort <= 0}
                checked={proxyAllowIPv6}
                onChange={(e) => {
                  if (!e.target.checked) {
                    setData({ ...data, emby: { ...data.emby, proxyAllowIPv6: false } });
                    return;
                  }
                  setConfirmProxyIPv6Open(true);
                }}
              />
            </span>
            <span className="min-w-0 flex-1">
              <span className="text-sm font-medium">
                允许 Emby 反代监听 IPv6（{embyProxyPort > 0 ? embyProxyPort : "未启用"}，高风险）
              </span>
              <span className="block text-xs text-muted-foreground mt-0.5">
                {embyProxyPort > 0
                  ? "默认关闭，仅 IPv4。开启后反代端口会监听公网 IPv6；保存后立即热重启生效，无需重启应用。"
                  : "请先在「播放与 Emby」启用反向代理并配置端口，再开启此开关。"}
              </span>
            </span>
          </label>
          {embyProxyPort > 0 && (
            <div className="text-xs text-muted-foreground leading-relaxed">
              当前状态：{proxyStatus?.running ? "反代运行中" : "反代未运行"} ·{" "}
              {proxyStatus?.allowIPv6 ? "IPv4 + IPv6" : "IPv4 only"}
              <Link to="/settings/playback" className="ml-2 underline underline-offset-2 hover:text-foreground">
                播放与 Emby → 反向代理
              </Link>
            </div>
          )}
        </div>

        <AlertDialog open={confirmWebIPv6Open} onOpenChange={setConfirmWebIPv6Open}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>允许 Web 服务监听 IPv6？</AlertDialogTitle>
              <AlertDialogDescription>
                开启后 FastStrm 主服务（8090）将同时监听公网 IPv6。IPv6 没有 NAT，任何能路由到本机的设备都可能访问管理台与
                /api/strm。请使用强管理员密码，必要时在路由器/防火墙限制来源。保存后需重启 FastStrm 才会生效。
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>取消</AlertDialogCancel>
              <AlertDialogAction
                onClick={() => {
                  setData({ ...data, network: { ...data.network, allowWebIPv6: true } });
                  setConfirmWebIPv6Open(false);
                }}
              >
                我已了解风险，仍要开启
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        <AlertDialog open={confirmProxyIPv6Open} onOpenChange={setConfirmProxyIPv6Open}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>允许 Emby 反代监听 IPv6？</AlertDialogTitle>
              <AlertDialogDescription>
                开启后 Emby 反代端口（{embyProxyPort}）将监听公网 IPv6。IPv6 没有 NAT，任何能路由到本机的客户端都可能访问该端口。
                请确保 Emby / FastStrm 使用强密码。保存后立即热重启生效，已有连接会短暂断开。
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>取消</AlertDialogCancel>
              <AlertDialogAction
                onClick={() => {
                  setData({ ...data, emby: { ...data.emby, proxyAllowIPv6: true } });
                  setConfirmProxyIPv6Open(false);
                }}
              >
                我已了解风险，仍要开启
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </CollapsibleSection>

      {/* 公网访问指引：只保留一句提示 + 文档链接 */}
      <div className="rounded-md border bg-muted/30 px-3 py-2 text-xs leading-relaxed text-muted-foreground">
        需要从公网访问时，建议使用 DDNS 域名或反向代理 / 隧道；家庭宽带 IPv6 前缀会变化，不建议把 IPv6 地址写进 STRM 前缀。
        详细方案见{" "}
        <a
          href="https://github.com/wabisabi926/faststrm/wiki"
          target="_blank"
          rel="noreferrer"
          className="text-primary hover:underline"
        >
          项目文档
        </a>
        。
      </div>
    </div>
  );
}
