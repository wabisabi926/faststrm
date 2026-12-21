// Emby 连接配置区块：URL / API Key / 保存 / 测试连接。
// 从 emby-notify.tsx 抽出，逻辑零变更。
// 详见 v1.1.1 改进任务清单 T4。

import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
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
import { ChevronDown, RefreshCw, Server } from "lucide-react";
import axiosInstance from "@/lib/axios";
import type { EmbySettings } from "./types";

interface ProxyStatus {
  running: boolean;
  addr?: string;
  listenAddr?: string;
  allowIPv6?: boolean;
  clientAddr?: string;
  embyURL?: string;
  externalPlayerEnabled?: boolean;
  startedAt?: string;
  forceProxyFormats?: string[];
  forceProxyFormatsSource?: string;
  forceProxyUaTokens?: string[];
  disableSeekFormatProxy?: boolean;
  rangeProxy?: string;
}

export interface ConnectionSectionProps {
  settings: EmbySettings;
  loading: boolean;
  updateSetting: <K extends keyof EmbySettings>(key: K, value: EmbySettings[K]) => void;
  onTest: () => void;
}

export function ConnectionSection({
  settings,
  loading,
  updateSetting,
  onTest,
}: ConnectionSectionProps) {
  // ✅ 直接从 settings.proxyPort 派生，与后端数据实时同步
  const proxyEnabled = (settings.proxyPort ?? 0) > 0;
  // 反代端口由用户配置（如 8087），不是固定 8097；文案统一使用当前配置值
  const proxyPort = settings.proxyPort || 8097;
  const [proxyStatus, setProxyStatus] = useState<ProxyStatus | null>(null);
  const [statusLoading, setStatusLoading] = useState(false);
  const [confirmIPv6Open, setConfirmIPv6Open] = useState(false);

  const fallbackClientAddr = (() => {
    try {
      const parsed = new URL(settings.url || "");
      return `http://${parsed.hostname}:${settings.proxyPort || 8097}`;
    } catch {
      return `http://你的Emby地址:${settings.proxyPort || 8097}`;
    }
  })();
  const clientAddr = proxyStatus?.clientAddr || fallbackClientAddr;


  const refreshProxyStatus = async () => {
    setStatusLoading(true);
    try {
      const response = await axiosInstance.get("/api/emby/proxy/status");
      setProxyStatus(response.data);
    } catch {
      setProxyStatus(null);
    } finally {
      setStatusLoading(false);
    }
  };

  useEffect(() => {
    if (proxyEnabled) void refreshProxyStatus();
    else setProxyStatus(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [proxyEnabled, settings.proxyPort]);

  return (
    <section className="border rounded-md p-3 sm:p-5 space-y-5">
      <div className="flex items-center gap-2">
        <Server className="h-5 w-5" />
        <h2 className="text-base font-medium">Emby 连接配置</h2>
      </div>
      <p className="text-xs text-muted-foreground mt-1">配置 Emby 服务器连接信息</p>
      <div className="space-y-3">
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          <div className="space-y-2">
            <Label htmlFor="embyUrl">Emby URL</Label>
            <Input
              id="embyUrl"
              placeholder="http://192.168.1.100:8096"
              value={settings.url || ""}
              onChange={(e) => updateSetting("url", e.target.value)}
            />
            <p className="text-xs text-muted-foreground">
              Emby 服务器地址，包括端口号
            </p>
          </div>
          <div className="space-y-2">
            <Label htmlFor="embyApiKey">Emby API Key</Label>
            <Input
              id="embyApiKey"
              type="password"
              placeholder="xxxxxxxxxxxxxxxxxxxxxxxx"
              value={settings.apiKey || ""}
              onChange={(e) => updateSetting("apiKey", e.target.value)}
            />
            <p className="text-xs text-muted-foreground">
              在 Emby 后台「设置 → 高级设置 → API Key」获取
            </p>
          </div>
        </div>

        {/* Emby 反向代理（PlaybackInfo 拦截） */}
        <div className="border-t pt-4 space-y-3">
          <label htmlFor="proxyToggle" className="flex items-start gap-3 min-h-[36px] cursor-pointer select-none">
            <span className="flex items-center justify-center shrink-0 pt-1">
              <input
                id="proxyToggle"
                type="checkbox"
                className="h-4 w-4"
                checked={proxyEnabled}
                onChange={(e) => {
                  if (!e.target.checked) {
                    updateSetting("proxyPort", 0);
                  } else {
                    updateSetting("proxyPort", (settings.proxyPort ?? 0) > 0 ? settings.proxyPort! : 8097);
                  }
                }}
              />
            </span>
            <span className="min-w-0 flex-1">
              <span className="text-sm font-medium">Emby 反向代理</span>
              <span className="block text-xs text-muted-foreground mt-0.5">
                开启后 Emby 网页端播放 STRM 会禁转码：普通格式 302 直连网盘，ISO/BDMV 等原盘按需经 NAS 代理。
                客户端必须连反代端口；Emby for Kodi Next Gen 直接读 STRM，无需开启。
              </span>
            </span>
          </label>
          {proxyEnabled && (
            <div className="space-y-3">
              <div className="space-y-2">
                <Label htmlFor="embyProxyPort">反代监听端口</Label>
                <Input
                  id="embyProxyPort"
                  type="number"
                  placeholder="8097"
                  value={settings.proxyPort || ""}
                  onChange={(e) =>
                    updateSetting("proxyPort", parseInt(e.target.value) || 0)
                  }
                />
                <div className="rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-2 text-xs leading-relaxed space-y-1">
                  <div>
                    <span className="font-medium">客户端必须连 </span>
                    <code className="bg-amber-500/15 px-1.5 py-0.5 rounded break-all font-mono text-xs">
                      {clientAddr}
                    </code>
                  </div>
                  <div className="text-muted-foreground">
                    端口需与 Emby 本体不同（例如 8097/8087，以当前配置的 {proxyPort} 为准）；连 Emby 本体端口时，ISO/BDMV 原盘会被判转码而失败。
                  </div>
                </div>
              </div>

              <details className="group rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-2">
                <summary className="flex cursor-pointer list-none items-center gap-2">
                  <span className="text-sm font-medium">高级：IPv6 监听（高风险，默认关闭）</span>
                  <span className="hidden text-xs text-muted-foreground sm:inline">
                    {settings.proxyAllowIPv6 ? "已开启 IPv6（双栈）" : "当前仅 IPv4"}
                  </span>
                  <ChevronDown className="ml-auto h-4 w-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180" />
                </summary>
                <div className="space-y-2 pt-2">
                <label
                  htmlFor="embyProxyAllowIPv6"
                  className="flex items-start gap-3 min-h-[36px] cursor-pointer select-none"
                >
                  <span className="flex items-center justify-center shrink-0 pt-1">
                    <input
                      id="embyProxyAllowIPv6"
                      type="checkbox"
                      className="h-4 w-4"
                      checked={settings.proxyAllowIPv6 ?? false}
                      onChange={(e) => {
                        if (!e.target.checked) {
                          updateSetting("proxyAllowIPv6", false);
                          return;
                        }
                        setConfirmIPv6Open(true);
                      }}
                    />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="text-sm font-medium">
                      允许 Emby 反代监听 IPv6（高风险）
                    </span>
                    <span className="block text-xs text-muted-foreground mt-0.5">
                      默认关闭，仅 IPv4。开启后 {proxyPort} 会监听公网 IPv6；IPv6 没有 NAT，任何能路由到本机的客户端都可能访问 {proxyPort}。
                    </span>
                  </span>
                </label>
                {settings.proxyAllowIPv6 && (
                  <div className="text-xs text-amber-700 dark:text-amber-400 leading-relaxed">
                    已允许 IPv6：请确保 Emby / FastStrm 使用强密码；保存后 {proxyPort} 将立即热重启生效。
                  </div>
                )}
                <div className="text-xs text-muted-foreground leading-relaxed">
                  这里只控制 Emby 反代端口；主服务 8090 的 IPv6 开关与监听状态在{" "}
                  <Link to="/settings/network" className="underline underline-offset-2 hover:text-foreground">
                    设置 → 网络中心
                  </Link>{" "}
                  中统一管理。
                </div>
                </div>
              </details>

              <label htmlFor="externalPlayerToggle" className="flex items-start gap-3 min-h-[36px] cursor-pointer select-none">
                <span className="flex items-center justify-center shrink-0 pt-1">
                  <input
                    id="externalPlayerToggle"
                    type="checkbox"
                    className="h-4 w-4"
                    checked={settings.externalPlayerEnabled ?? false}
                    onChange={(e) => updateSetting("externalPlayerEnabled", e.target.checked)}
                  />
                </span>
                <span className="min-w-0 flex-1">
                  <span className="text-sm font-medium">外部播放器按钮</span>
                  <span className="block text-xs text-muted-foreground mt-0.5">
                    仅通过 FastStrm 反代端口访问 Emby 网页端时显示 PotPlayer / VLC / Infuse / MPV 按钮；保存后请刷新 Emby 页面
                  </span>
                </span>
              </label>

              <div className="space-y-1.5 rounded-md border bg-muted/30 px-2.5 py-2 text-xs">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <span
                    className={`h-2 w-2 shrink-0 rounded-full ${
                      proxyStatus?.running ? "bg-green-500" : "bg-red-500"
                    }`}
                  />
                  <span>
                    {proxyStatus?.running ? "反代运行中" : "反代未运行"}
                  </span>
                  {proxyStatus?.running && (
                    <span className="text-muted-foreground">
                      监听 {proxyStatus.listenAddr || proxyStatus.addr || "-"}
                      {" · "}
                      {proxyStatus.allowIPv6 ? "IPv4 + IPv6" : "IPv4 only"}
                    </span>
                  )}
                  <span className="text-muted-foreground">
                    外部播放器 {proxyStatus?.externalPlayerEnabled ? "已启用" : "未启用"}
                  </span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="ml-auto h-6 px-2 text-xs"
                    onClick={() => void refreshProxyStatus()}
                    disabled={statusLoading}
                  >
                    <RefreshCw className={`mr-1 h-3 w-3 ${statusLoading ? "animate-spin" : ""}`} />
                    刷新状态
                  </Button>
                </div>
                {proxyStatus?.running && (
                  <details className="group">
                    <summary className="flex cursor-pointer list-none items-center gap-1 text-xs text-muted-foreground">
                      <span>查看反代详情（连接地址 / 分片 / 强制代理格式）</span>
                      <ChevronDown className="h-3.5 w-3.5 transition-transform group-open:rotate-180" />
                    </summary>
                    <div className="space-y-1 pt-1">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
                    <span>
                      客户端连接{" "}
                      <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">
                        {proxyStatus.clientAddr || "无法确定，请检查 Emby URL"}
                      </code>
                    </span>
                    {proxyStatus.rangeProxy && (
                      <span>· Range 分片 {proxyStatus.rangeProxy}</span>
                    )}
                  </div>
                  <div className="text-muted-foreground">
                    {proxyStatus.disableSeekFormatProxy
                      ? "按格式代理已关闭，原盘按普通格式处理"
                      : `默认代理：${(proxyStatus.forceProxyFormats || []).join(", ") || "无"}（${
                          proxyStatus.forceProxyFormatsSource === "custom" ? "自定义" : "内置默认"
                        }）；其余格式 302`}
                    {proxyStatus.forceProxyUaTokens && proxyStatus.forceProxyUaTokens.length > 0
                      ? ` · STRM 端点强制代理客户端：${proxyStatus.forceProxyUaTokens.join(", ")}`
                      : ""}
                  </div>
                    </div>
                  </details>
                )}
              </div>
              {!proxyStatus?.running && (
                <div className="rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-2 text-xs leading-relaxed">
                  <span className="font-medium">反代未运行：ISO/BDMV 原盘会失败，普通格式不受影响。</span>
                  {!settings.url && " 请先填写 Emby URL；"}
                  请检查端口是否被占用，保存后仍失败请查看错误提示。
                </div>
              )}
            </div>
          )}
        </div>

        <div className="flex flex-col sm:flex-row flex-wrap gap-2">
          <Button variant="outline" onClick={onTest} disabled={loading} className="w-full sm:w-auto">
            <RefreshCw className="h-4 w-4 mr-2" />
            测试连接
          </Button>
        </div>
      </div>
      <AlertDialog open={confirmIPv6Open} onOpenChange={setConfirmIPv6Open}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>允许 Emby 反代监听 IPv6？</AlertDialogTitle>
            <AlertDialogDescription>
              开启后 {proxyPort} 将监听公网 IPv6。IPv6 没有 NAT，任何能路由到本机的客户端都可能访问 {proxyPort}。
              请确保 Emby / FastStrm 使用强密码。保存后 {proxyPort} 会立即热重启生效，已有连接会短暂断开。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>取消</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                updateSetting("proxyAllowIPv6", true);
                setConfirmIPv6Open(false);
              }}
            >
              我已了解风险，仍要开启
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}
