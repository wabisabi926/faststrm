import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import axiosInstance from "@/lib/axios";
import type { Settings as SettingsType } from "@/pages/settings/types";
import { StrmCleanupCard } from "@/pages/StrmCleanupCard";

const AUTO_MODE_LABELS: Record<string, string> = {
  off: "关闭",
  mark_only: "仅标记（只写日志）",
  auto_clean: "自动清理（按阈值）",
};

export default function CleanupPage() {
  const [data, setData] = useState<SettingsType>({});
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  // 页头「刷新」不只刷策略：扫描结果统计、待确认批次、回收站一起刷。
  const [refreshToken, setRefreshToken] = useState(0);

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const response = await axiosInstance.get("/api/settings");
      setData(response.data || {});
    } catch (err) {
      console.error("加载清理策略失败:", err);
      setError("加载清理策略失败，请检查服务状态后重试。");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const refreshAll = () => {
    void load();
    setRefreshToken((n) => n + 1);
  };

  const cleanupMode = data.download?.fullSyncCleanupOrphans || "auto_clean";

  return (
    <div className="mx-auto max-w-5xl space-y-6">
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-xl sm:text-2xl font-semibold break-words">STRM 清理</h1>
          <p className="text-sm text-muted-foreground mt-1 break-words">
            扫描网盘与本地 STRM，清理失效项、补生成漏项。
          </p>
        </div>
        <Button variant="outline" size="sm" onClick={refreshAll} disabled={loading}>
          <RefreshCw className={`mr-1 h-4 w-4 ${loading ? "animate-spin" : ""}`} />
          刷新
        </Button>
      </div>

      {loading ? (
        <div className="flex items-center justify-center h-48 text-sm text-muted-foreground">
          正在加载清理策略...
        </div>
      ) : error ? (
        <div className="rounded-md border border-destructive/40 bg-destructive/5 p-4 text-sm text-destructive">
          <p>{error}</p>
          <Button variant="outline" size="sm" className="mt-3" onClick={() => void load()}>
            重试
          </Button>
        </div>
      ) : (
        <>
          <StrmCleanupCard
            refreshToken={refreshToken}
            removeStrm={data.cleanup?.removeStrm !== false}
          />
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-4 py-3 text-xs text-muted-foreground">
            <span>
              当前清理策略：自动清理「{AUTO_MODE_LABELS[cleanupMode] ?? cleanupMode}」
              {" · "}
              单次上限 {data.cleanup?.maxThreshold ?? 1000} 个 / {Math.round((data.cleanup?.maxRatio ?? 0.1) * 100)}%
              {" · "}
              二次确认「{data.cleanup?.confirmMode === "plugin_ui" ? "Web UI" : data.cleanup?.confirmMode === "telegram" ? "Telegram" : "关闭"}」
            </span>
            <Link to="/settings/security" className="shrink-0 text-primary hover:underline">
              修改清理策略 →
            </Link>
          </div>
        </>
      )}
    </div>
  );
}
