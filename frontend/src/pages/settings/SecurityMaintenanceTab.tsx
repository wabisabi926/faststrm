import { useState } from "react";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { HeartPulse } from "lucide-react";
import AccountSecurityPage from "@/pages/account-security";
import {
  clampInspectIntervalHours,
  useAccountAlertsConfig,
} from "@/hooks/useAccountAlertsConfig";

function CookieInspectCard() {
  const { config, loaded, saving, error, update, save } = useAccountAlertsConfig();
  const { cookieInspect } = config;

  const saveInspect = async () => {
    const ok = await save(
      { cookieInspect: { enabled: cookieInspect.enabled, intervalHours: cookieInspect.intervalHours } },
      "巡检设置已保存"
    );
    if (ok) toast.success("巡检设置已保存");
  };

  return (
    <section className="border rounded-md p-3 sm:p-5 space-y-4">
      <div className="flex items-center gap-2">
        <HeartPulse className="h-5 w-5 text-muted-foreground" />
        <h2 className="text-base font-medium">Cookie 主动巡检</h2>
      </div>
      <p className="text-xs text-muted-foreground">
        后台按间隔检查 115 账号 Cookie 有效性；异常或恢复通知在{" "}
        <Link to="/settings/notify?tab=alerts" className="text-primary hover:underline">
          设置 → 通知 → 账号告警
        </Link>{" "}
        中配置。账号健康状态在{" "}
        <Link to="/account" className="text-primary hover:underline">
          网盘账号
        </Link>{" "}
        页查看。
      </p>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <div className="flex items-center gap-2">
          <Checkbox
            id="cookieInspectEnabled"
            checked={cookieInspect.enabled}
            disabled={!loaded || saving}
            onCheckedChange={(checked) => update({ cookieInspect: { enabled: checked === true } })}
          />
          <label htmlFor="cookieInspectEnabled" className="cursor-pointer text-sm">
            启用 Cookie 主动巡检
          </label>
        </div>
        <div className="flex items-center gap-1.5">
          <Input
            type="number"
            min="1"
            max="168"
            aria-label="巡检间隔（小时）"
            className="h-8 w-20"
            disabled={!loaded || saving || !cookieInspect.enabled}
            value={cookieInspect.intervalHours}
            onChange={(e) =>
              update({
                cookieInspect: {
                  intervalHours: clampInspectIntervalHours(parseInt(e.target.value, 10)),
                },
              })
            }
          />
          <span className="text-xs text-muted-foreground">小时</span>
        </div>
        <Button size="sm" variant="outline" onClick={() => void saveInspect()} disabled={!loaded || saving}>
          {saving ? "保存中..." : "保存巡检设置"}
        </Button>
      </div>
      {error && <p className="text-xs text-destructive">{error}</p>}
    </section>
  );
}

/** 设置 → 账号与安全：管理员账号、Cookie 巡检。 */
export default function SecurityMaintenanceTab() {
  return (
    <div className="space-y-5">
      <AccountSecurityPage embedded />
      <CookieInspectCard />
    </div>
  );
}
