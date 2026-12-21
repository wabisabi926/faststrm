import { Link } from "react-router-dom";
import { Badge } from "@/components/ui/badge";
import { HeartPulse } from "lucide-react";
import { useAccountAlertsConfig } from "@/hooks/useAccountAlertsConfig";

interface AccountHealthPanelProps {
  accountNames: string[];
  statusMap: Record<string, { status: "ok" | "error" | "unknown" }>;
}

/**
 * 账号页的健康概览（只读）。
 * Cookie 巡检开关与间隔统一在「设置 → 安全与维护」维护，这里只展示摘要与入口，
 * 不再放可编辑表单，避免两处修改。
 */
export function AccountHealthPanel({ accountNames, statusMap }: AccountHealthPanelProps) {
  const { config, loaded } = useAccountAlertsConfig();
  const { cookieInspect } = config;

  const counts = accountNames.reduce(
    (acc, name) => {
      const status = statusMap[name]?.status;
      if (status === "ok") acc.ok += 1;
      else if (status === "error") acc.error += 1;
      else acc.unknown += 1;
      return acc;
    },
    { ok: 0, error: 0, unknown: 0 }
  );

  return (
    <section className="border rounded-md p-3 sm:p-4 space-y-3">
      <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-2">
          <HeartPulse className="h-4 w-4 text-muted-foreground" />
          <h2 className="text-base font-medium">账号健康与巡检</h2>
        </div>
        <div className="flex flex-wrap gap-1.5">
          <Badge variant="outline" className="text-[10px] text-green-600 dark:text-green-400">
            正常 {counts.ok}
          </Badge>
          <Badge variant="outline" className="text-[10px] text-red-600 dark:text-red-400">
            异常 {counts.error}
          </Badge>
          <Badge variant="outline" className="text-[10px] text-muted-foreground">
            未检测 {counts.unknown}
          </Badge>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
        <span>
          Cookie 主动巡检：
          {loaded
            ? cookieInspect.enabled
              ? `已开启 · 每 ${cookieInspect.intervalHours} 小时`
              : "已关闭"
            : "读取中..."}
        </span>
        <Link to="/settings/security" className="text-primary hover:underline">
          修改巡检设置 →
        </Link>
        <Link to="/settings/notify?tab=alerts" className="text-primary hover:underline">
          账号异常通知 →
        </Link>
      </div>
    </section>
  );
}
