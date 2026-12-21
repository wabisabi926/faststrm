import { useEffect, useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ChevronDown, Filter } from "lucide-react";
import axiosInstance from "@/lib/axios";
import { CleanupPolicyCard } from "@/pages/strm-cleanup/CleanupPolicyCard";
import type { Settings as SettingsType } from "./types";

/** 低频/进阶配置默认折叠，标题带一行状态摘要。 */
export function CollapsibleSection({
  title,
  description,
  summary,
  defaultOpen = false,
  children,
}: {
  title: string;
  description?: string;
  summary?: string;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <section className="border rounded-md">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-start gap-3 p-3 text-left sm:p-5"
      >
        <div className="min-w-0 flex-1">
          <h2 className="text-base font-medium">{title}</h2>
          {description && (
            <p className="mt-1 text-xs text-muted-foreground">{description}</p>
          )}
          {summary && (
            <p className="mt-1 text-xs text-muted-foreground/90">当前：{summary}</p>
          )}
        </div>
        <ChevronDown
          className={`mt-0.5 h-4 w-4 shrink-0 text-muted-foreground transition-transform ${
            open ? "rotate-180" : ""
          }`}
        />
      </button>
      {open && <div className="space-y-5 border-t p-3 sm:p-5">{children}</div>}
    </section>
  );
}

// 与 internal/model/settings.go 的 DefaultSettings 保持一致（仅用于「填入默认值」与 placeholder）
export const DEFAULT_USER_AGENT =
  "Mozilla/5.0 (iPhone; CPU iPhone OS 15_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/116.0.5845.89 Mobile/15E148 Safari/604.1";
export const DEFAULT_STRM_EXTENSIONS = [
  "mp4", "mkv", "avi", "mov", "rmvb", "webm", "flv", "m3u8",
  "mp3", "flac", "wav", "aac", "ogg", "m4a", "ts", "m2ts", "iso",
];
export const DEFAULT_DOWNLOAD_EXTENSIONS = ["srt", "ass", "sub", "nfo", "jpg", "png"];

const parseExts = (raw: string) =>
  raw
    .split(/[,，;；]/)
    .map((ext) => ext.trim())
    .filter((ext) => ext.length > 0)
    .map((ext) => (ext.startsWith(".") ? ext : `.${ext}`))
    .map((ext) => ext.toLowerCase());

const parseMb = (raw: string) => {
  const mb = parseFloat(raw);
  return Number.isFinite(mb) && mb > 0 ? Math.floor(mb * 1024 * 1024) : 0;
};

/**
 * 设置 → 基础：STRM 生成（全局文件过滤 / URL 编码）、文件类型与 User-Agent、115 请求控制。
 * STRM 前缀与网络相关配置在「网络中心」；播放路由策略在「播放与 Emby」。
 */
export default function GeneralSettingsTab() {
  const [data, setData] = useState<SettingsType>({});
  const [initialData, setInitialData] = useState<SettingsType>({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);

  const [strmExtensionsInput, setStrmExtensionsInput] = useState("");
  const [downloadExtensionsInput, setDownloadExtensionsInput] = useState("");
  const [globalMinFileSizeMb, setGlobalMinFileSizeMb] = useState("");
  const [globalBlacklistInput, setGlobalBlacklistInput] = useState("");

  useEffect(() => {
    let cancelled = false;
    axiosInstance
      .get("/api/settings")
      .then((resp) => {
        if (cancelled) return;
        const settings = resp.data || {};
        setData(settings);
        setInitialData(settings);
        setStrmExtensionsInput((settings.strmExtensions || []).join(", "));
        setDownloadExtensionsInput((settings.downloadExtensions || []).join(", "));
        const loadedGlobalMin =
          typeof settings.download?.minFileSize === "number" ? settings.download.minFileSize : 0;
        setGlobalMinFileSizeMb(loadedGlobalMin > 0 ? (loadedGlobalMin / (1024 * 1024)).toString() : "");
        setGlobalBlacklistInput((settings.download?.strmGenerateBlacklist || []).join(", "));
      })
      .catch((err) => {
        console.error("加载设置失败:", err);
        toast.error("加载设置失败");
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const buildSaveData = () => {
    const strmExtensions = parseExts(strmExtensionsInput);
    const downloadExtensions = parseExts(downloadExtensionsInput);
    const minFileSize = parseMb(globalMinFileSizeMb);
    const globalBlacklist = globalBlacklistInput
      .split(",")
      .map((keyword) => keyword.trim())
      .filter((keyword) => keyword.length > 0);
    const userAgent = data["user-agent"] ?? "";
    const enablePathEncoding = data.enablePathEncoding !== false;

    const same = (a: unknown, b: unknown) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
    const patch: Record<string, unknown> = {};

    if (!same(userAgent, initialData["user-agent"] ?? "")) patch["user-agent"] = userAgent;
    if (!same(strmExtensions, initialData.strmExtensions ?? [])) patch.strmExtensions = strmExtensions;
    if (!same(downloadExtensions, initialData.downloadExtensions ?? [])) patch.downloadExtensions = downloadExtensions;
    if (enablePathEncoding !== (initialData.enablePathEncoding !== false)) {
      patch.enablePathEncoding = enablePathEncoding;
    }

    const downloadPatch: Record<string, unknown> = {};
    if (!same(data.download?.downloadMaxConcurrent, initialData.download?.downloadMaxConcurrent)) {
      downloadPatch.downloadMaxConcurrent = data.download?.downloadMaxConcurrent;
    }
    if (minFileSize !== (initialData.download?.minFileSize ?? 0)) {
      downloadPatch.minFileSize = minFileSize;
    }
    if (!same(globalBlacklist, initialData.download?.strmGenerateBlacklist ?? [])) {
      downloadPatch.strmGenerateBlacklist = globalBlacklist;
    }
    if (!same(data.download?.fullSyncCleanupOrphans, initialData.download?.fullSyncCleanupOrphans)) {
      downloadPatch.fullSyncCleanupOrphans = data.download?.fullSyncCleanupOrphans;
    }
    if (Object.keys(downloadPatch).length > 0) patch.download = downloadPatch;

    if (!same(data.rateLimit, initialData.rateLimit)) patch.rateLimit = data.rateLimit;
    if (!same(data.cleanup, initialData.cleanup)) patch.cleanup = data.cleanup;

    return patch;
  };

  const onSave = async () => {
    setSaving(true);
    try {
      const patch = buildSaveData();
      if (Object.keys(patch).length === 0) {
        toast.info("没有需要保存的修改");
        return;
      }
      const resp = await axiosInstance.post("/api/settings", patch);
      try {
        const fresh = await axiosInstance.get("/api/settings");
        setData(fresh.data || {});
        setInitialData(fresh.data || {});
      } catch {
        // 刷新基线失败时保留旧基线
      }
      const savedMsg = typeof resp.data?.message === "string" ? resp.data.message : "";
      toast.success(savedMsg || "保存成功");
    } catch (error: unknown) {
      const apiError = error as { response?: { data?: { message?: string; error?: string } } };
      toast.error(apiError.response?.data?.message || apiError.response?.data?.error || "保存失败");
    } finally {
      setSaving(false);
    }
  };

  if (loading) return <div className="text-sm text-muted-foreground">加载中...</div>;

  const pathEncodingEnabled = data.enablePathEncoding !== false;
  const strmPrefix = (data.strmPrefix || "").trim();

  return (
    <div className="space-y-5">
      {/* STRM 生成设置 */}
      <section className="border rounded-md p-3 sm:p-5 space-y-5">
        <div>
          <h2 className="text-base font-medium">STRM 生成设置（全局默认）</h2>
          <p className="text-xs text-muted-foreground mt-1">
            适用于所有账号的生活事件监控和全量扫描，任务级可单独覆盖
          </p>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/30 px-3 py-2 text-xs">
          <span className="min-w-0 break-all">
            播放地址前缀（STRM 前缀）：
            <code className="font-mono">{strmPrefix || "未设置（自动使用内网 IP）"}</code>
          </span>
          <Link to="/settings/network" className="shrink-0 text-primary hover:underline">
            去网络中心修改 →
          </Link>
        </div>

        {/* 全局文件过滤 */}
        <div className="space-y-4">
          <div className="flex items-center gap-2">
            <Filter className="w-4 h-4 text-muted-foreground" />
            <h3 className="text-sm font-medium">全局文件过滤</h3>
          </div>
          <p className="text-xs text-muted-foreground">
            满足以下条件的文件不会生成 STRM，对所有账号的生活事件监控和全量扫描生效，任务级可单独覆盖。
          </p>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-5">
            <div className="space-y-3">
              <Label>最小文件大小（MB）</Label>
              <Input
                type="number"
                min="0"
                value={globalMinFileSizeMb}
                onChange={(e) => setGlobalMinFileSizeMb(e.target.value)}
                placeholder="0（不过滤）"
              />
              <p className="text-xs text-muted-foreground">
                小于该大小的视频不生成 STRM；留空或 0 表示不过滤（可用于跳过预告、花絮等小文件）。
              </p>
            </div>
            <div className="space-y-3">
              <Label>文件名黑名单关键词</Label>
              <Input
                value={globalBlacklistInput}
                onChange={(e) => setGlobalBlacklistInput(e.target.value)}
                placeholder="trailer, 预告, sample"
              />
              <p className="text-xs text-muted-foreground">
                逗号分隔，文件名包含任一关键词即跳过（大小写不敏感）。
              </p>
            </div>
          </div>
        </div>

      </section>

      {/* 文件类型与 UA（低频，折叠） */}
      <CollapsibleSection
        title="高级：文件类型与 URL 编码"
        description="保持默认即可；仅在需要特殊格式、自定义 UA 或排查 URL 解析问题时修改。"
        summary={`视频 ${strmExtensionsInput.trim() ? strmExtensionsInput.split(/[,，;；]/).filter((x) => x.trim()).length : 17} 项 · 元数据 ${downloadExtensionsInput.trim() ? downloadExtensionsInput.split(/[,，;；]/).filter((x) => x.trim()).length : 6} 项 · URL 编码${pathEncodingEnabled ? "开" : "关"}`}
      >
        <div className="flex items-start gap-2 border-b pb-4">
          <Checkbox
            id="enable-path-encoding"
            checked={pathEncodingEnabled}
            onCheckedChange={(checked) =>
              setData({ ...data, enablePathEncoding: checked === true })
            }
            className="mt-0.5"
          />
          <div className="space-y-1">
            <label htmlFor="enable-path-encoding" className="text-sm cursor-pointer">
              对 URL 中的账号、文件名等参数做编码（推荐开启）
            </label>
            <p className="text-xs text-muted-foreground">
              关闭后参数原样写入 URL：文件名含 # / &amp; / ? / 空格 等字符时会破坏 URL 解析，仅在确有需要时关闭。
            </p>
          </div>
        </div>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-5">
          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <Label>User-Agent</Label>
              <button
                type="button"
                className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
                onClick={() => setData({ ...data, ["user-agent"]: DEFAULT_USER_AGENT })}
              >
                填入默认值
              </button>
            </div>
            <Input
              value={data["user-agent"] || ""}
              onChange={(e) => setData({ ...data, ["user-agent"]: e.target.value })}
              placeholder="留空使用内置默认 UA"
            />
            <p className="text-xs text-muted-foreground">
              访问 115 API 和后台任务时使用的兜底 UA；播放时优先使用播放器自己的 UA。
              <span className="font-medium">留空使用内置默认 UA</span>，不会写回配置；需要显式配置时点「填入默认值」。
            </p>
          </div>
          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <Label>STRM 文件扩展名</Label>
              <button
                type="button"
                className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
                onClick={() => setStrmExtensionsInput(DEFAULT_STRM_EXTENSIONS.join(", "))}
              >
                填入默认值
              </button>
            </div>
            <Input
              value={strmExtensionsInput}
              onChange={(e) => setStrmExtensionsInput(e.target.value)}
              placeholder={DEFAULT_STRM_EXTENSIONS.join(", ")}
            />
            <p className="text-xs text-muted-foreground">
              逗号分隔，自动添加点号前缀；BDMV/STREAM 目录内的视频流不生成 STRM。
              <span className="font-medium">留空使用内置默认 17 项</span>，不会写回配置；需要显式配置时点「填入默认值」。
            </p>
          </div>
          <div className="space-y-3 md:col-span-2">
            <div className="flex items-center justify-between">
              <Label>附带下载的元数据扩展名</Label>
              <button
                type="button"
                className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
                onClick={() => setDownloadExtensionsInput(DEFAULT_DOWNLOAD_EXTENSIONS.join(", "))}
              >
                填入默认值
              </button>
            </div>
            <Input
              value={downloadExtensionsInput}
              onChange={(e) => setDownloadExtensionsInput(e.target.value)}
              placeholder={DEFAULT_DOWNLOAD_EXTENSIONS.join(", ")}
            />
            <p className="text-xs text-muted-foreground">
              逗号分隔，自动添加点号前缀。<span className="font-medium">留空 = 不下载任何附带文件</span>；
              需要时点「填入默认值」（srt, ass, sub, nfo, jpg, png）。
            </p>
          </div>
        </div>
      </CollapsibleSection>

      {/* 115 请求控制：QPM 分桶 + 并发 */}
      <CollapsibleSection
        title="115 请求控制"
        description="按「账号 × 用途」分桶限流，避免扫描与播放互相抢占配额。保存后立即生效。"
        summary={`扫描 ${data.rateLimit?.api115Qpm ?? 60}/分 · 播放 ${data.rateLimit?.playbackQpm ?? 120}/分 · 轮询 ${data.rateLimit?.lifeQpm ?? 60}/分`}
      >
        <div className="space-y-5">
          <div className="space-y-3">
            <h3 className="text-sm font-medium">每账号配额（每分钟）</h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div className="space-y-2">
                <Label>扫描与元数据</Label>
                <Input
                  type="number"
                  min="1"
                  value={data.rateLimit?.api115Qpm ?? 60}
                  onChange={(e) =>
                    setData({
                      ...data,
                      rateLimit: { ...(data.rateLimit || {}), api115Qpm: Math.max(1, parseInt(e.target.value) || 60) },
                    })
                  }
                />
                <p className="text-xs text-muted-foreground">列目录、元数据读取，默认 60</p>
              </div>
              <div className="space-y-2">
                <Label>播放取直链</Label>
                <Input
                  type="number"
                  min="1"
                  value={data.rateLimit?.playbackQpm ?? 120}
                  onChange={(e) =>
                    setData({
                      ...data,
                      rateLimit: { ...(data.rateLimit || {}), playbackQpm: Math.max(1, parseInt(e.target.value) || 120) },
                    })
                  }
                />
                <p className="text-xs text-muted-foreground">起播与 seek 取链，默认 120</p>
              </div>
              <div className="space-y-2">
                <Label>生活事件轮询</Label>
                <Input
                  type="number"
                  min="1"
                  value={data.rateLimit?.lifeQpm ?? 60}
                  onChange={(e) =>
                    setData({
                      ...data,
                      rateLimit: { ...(data.rateLimit || {}), lifeQpm: Math.max(1, parseInt(e.target.value) || 60) },
                    })
                  }
                />
                <p className="text-xs text-muted-foreground">
                  与监控页「轮询间隔」联动：10s 间隔约 6 次/分，默认 60 足够
                </p>
              </div>
            </div>
          </div>
          <div className="space-y-3 border-t pt-4">
            <h3 className="text-sm font-medium">全局与并发</h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div className="space-y-2">
                <Label>全局兜底上限（每分钟）</Label>
                <Input
                  type="number"
                  min="1"
                  value={data.rateLimit?.globalCapQpm ?? 300}
                  onChange={(e) =>
                    setData({
                      ...data,
                      rateLimit: { ...(data.rateLimit || {}), globalCapQpm: Math.max(1, parseInt(e.target.value) || 300) },
                    })
                  }
                />
                <p className="text-xs text-muted-foreground">多账号叠加时的风控保护，默认 300</p>
              </div>
              <div className="space-y-2">
                <Label>文件下载并发</Label>
                <Input
                  type="number"
                  min="1"
                  max="50"
                  value={data.download?.downloadMaxConcurrent || 2}
                  onChange={(e) =>
                    setData({
                      ...data,
                      download: {
                        ...(data.download || {}),
                        downloadMaxConcurrent: parseInt(e.target.value) || 2,
                      },
                    })
                  }
                />
                <p className="text-xs text-muted-foreground">同时下载元数据/关联文件的并发上限，默认 2</p>
              </div>
            </div>
          </div>
        </div>
      </CollapsibleSection>

      {/* 媒体库维护：STRM 清理策略（属于全量对账，不属于生活事件） */}
      <section className="border rounded-md p-3 sm:p-5 space-y-4">
        <div>
          <h2 className="text-base font-medium">媒体库维护：STRM 清理策略</h2>
          <p className="mt-1 text-xs text-muted-foreground">
            全量同步任务与手动扫描共用此策略；扫描与清理操作在{" "}
            <Link to="/cleanup" className="text-primary hover:underline">STRM 清理</Link>{" "}
            页执行。
          </p>
        </div>
        <CleanupPolicyCard
          compact
          hideSave
          data={data}
          setData={setData}
          saving={saving}
          onSave={async () => {
            await onSave();
            return true;
          }}
        />
      </section>

      <div className="sticky bottom-0 z-10 flex items-center gap-2 border-t bg-background/95 py-3 backdrop-blur-sm">
        <Button disabled={saving} onClick={onSave} className="flex-1 sm:flex-initial">
          {saving ? "保存中..." : "保存设置"}
        </Button>
      </div>
    </div>
  );
}
