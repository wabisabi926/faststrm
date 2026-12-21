import { useEffect, useState, type ReactNode } from "react";
import { toast } from "sonner";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ChevronDown, Filter } from "lucide-react";
import axiosInstance from "@/lib/axios";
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

      <details className="group rounded-md border">
        <summary className="flex cursor-pointer list-none items-center gap-2 p-3 text-sm font-medium sm:p-5">
          展开高级选项（URL 编码 / 扩展名 / UA / 限流 / 清理策略）
          <ChevronDown className="ml-auto h-4 w-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180" />
        </summary>
        <div className="space-y-5 border-t p-3 sm:p-5">
          <div className="flex items-start gap-2">
            <Checkbox
              id="enable-path-encoding"
              checked={pathEncodingEnabled}
              onCheckedChange={(checked) => setData({ ...data, enablePathEncoding: checked === true })}
              className="mt-0.5"
            />
            <div className="space-y-1">
              <label htmlFor="enable-path-encoding" className="text-sm cursor-pointer">URL 参数编码（推荐开启）</label>
              <p className="text-xs text-muted-foreground">关闭后文件名含 # / &amp; / ? / 空格时会破坏 URL 解析，仅在确有需要时关闭。</p>
            </div>
          </div>

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <Label>STRM 扩展名</Label>
                <button type="button" className="text-xs text-muted-foreground underline hover:text-foreground" onClick={() => setStrmExtensionsInput(DEFAULT_STRM_EXTENSIONS.join(", "))}>填入默认值</button>
              </div>
              <Input value={strmExtensionsInput} onChange={(e) => setStrmExtensionsInput(e.target.value)} placeholder={DEFAULT_STRM_EXTENSIONS.join(", ")} />
            </div>
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <Label>元数据扩展名</Label>
                <button type="button" className="text-xs text-muted-foreground underline hover:text-foreground" onClick={() => setDownloadExtensionsInput(DEFAULT_DOWNLOAD_EXTENSIONS.join(", "))}>填入默认值</button>
              </div>
              <Input value={downloadExtensionsInput} onChange={(e) => setDownloadExtensionsInput(e.target.value)} placeholder={DEFAULT_DOWNLOAD_EXTENSIONS.join(", ")} />
            </div>
            <div className="space-y-2 sm:col-span-2">
              <div className="flex items-center justify-between">
                <Label>User-Agent</Label>
                <button type="button" className="text-xs text-muted-foreground underline hover:text-foreground" onClick={() => setData({ ...data, ["user-agent"]: DEFAULT_USER_AGENT })}>填入默认值</button>
              </div>
              <Input value={data["user-agent"] || ""} onChange={(e) => setData({ ...data, ["user-agent"]: e.target.value })} placeholder="留空使用内置默认" />
            </div>
          </div>

          <div className="space-y-2 border-t pt-4">
            <h3 className="text-sm font-medium">115 请求控制（每分钟）</h3>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              {([
                ["api115Qpm", "扫描", 60],
                ["playbackQpm", "播放", 120],
                ["lifeQpm", "轮询", 60],
                ["globalCapQpm", "全局兜底", 300],
              ] as const).map(([key, label, def]) => (
                <div className="space-y-1.5" key={key}>
                  <Label>{label}</Label>
                  <Input type="number" min="1" value={data.rateLimit?.[key] ?? def}
                    onChange={(e) => setData({ ...data, rateLimit: { ...(data.rateLimit || {}), [key]: Math.max(1, parseInt(e.target.value) || def) } })} />
                </div>
              ))}
            </div>
          </div>

          <div className="space-y-2 border-t pt-4">
            <h3 className="text-sm font-medium">STRM 清理策略</h3>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>自动清理模式</Label>
                <select className="flex h-9 w-full rounded-md border border-input bg-transparent px-3 py-1 text-sm" value={data.download?.fullSyncCleanupOrphans || "auto_clean"}
                  onChange={(e) => setData({ ...data, download: { ...(data.download || {}), fullSyncCleanupOrphans: e.target.value } })}>
                  <option value="off">关闭</option><option value="mark_only">仅标记</option><option value="auto_clean">自动清理</option>
                </select>
              </div>
              <div className="space-y-1.5">
                <Label>二次确认模式</Label>
                <select className="flex h-9 w-full rounded-md border border-input bg-transparent px-3 py-1 text-sm" value={data.cleanup?.confirmMode || "none"}
                  onChange={(e) => setData({ ...data, cleanup: { ...(data.cleanup || {}), confirmMode: e.target.value as "none" | "plugin_ui" | "telegram" } })}>
                  <option value="none">关闭</option><option value="plugin_ui">Web UI</option><option value="telegram">Telegram</option>
                </select>
              </div>
              {([
                ["maxThreshold", "删除绝对上限", 1000],
                ["maxDirs", "涉及目录上限", 20],
                ["stableThreshold", "稳定阈值", 5],
              ] as const).map(([key, label, def]) => (
                <div className="space-y-1.5" key={key}>
                  <Label>{label}</Label>
                  <Input type="number" min="1" value={data.cleanup?.[key] ?? def}
                    onChange={(e) => setData({ ...data, cleanup: { ...(data.cleanup || {}), [key]: Math.max(1, parseInt(e.target.value) || def) } })} />
                </div>
              ))}
              <div className="space-y-1.5">
                <Label>比例上限（%）</Label>
                <Input type="number" min="1" max="100" value={Math.round((data.cleanup?.maxRatio ?? 0.1) * 100)}
                  onChange={(e) => setData({ ...data, cleanup: { ...(data.cleanup || {}), maxRatio: Math.min(100, Math.max(1, parseInt(e.target.value) || 10)) / 100 } })} />
              </div>
            </div>
          </div>
        </div>
      </details>

      <div className="sticky bottom-0 z-10 flex items-center gap-2 border-t bg-background/95 py-3 backdrop-blur-sm">
        <Button disabled={saving} onClick={onSave} className="flex-1 sm:flex-initial">
          {saving ? "保存中..." : "保存设置"}
        </Button>
      </div>
    </div>
  );
}
