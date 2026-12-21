import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { HeartPulse } from "lucide-react";
import axiosInstance from "@/lib/axios";
import AccountSecurityPage from "@/pages/account-security";
import { CleanupPolicyCard } from "@/pages/strm-cleanup/CleanupPolicyCard";
import {
  clampInspectIntervalHours,
  useAccountAlertsConfig,
} from "@/hooks/useAccountAlertsConfig";
import type { Settings as SettingsType } from "./types";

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

function CleanupPolicyCardSection() {
  const [data, setData] = useState<SettingsType>({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const resp = await axiosInstance.get("/api/settings");
      setData(resp.data || {});
    } catch {
      toast.error("加载清理策略失败");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const save = async (): Promise<boolean> => {
    setSaving(true);
    try {
      await axiosInstance.post("/api/settings", {
        cleanup: data.cleanup,
        download: data.download,
      });
      toast.success("清理策略已保存");
      return true;
    } catch (err) {
      const axiosErr = err as { response?: { data?: { error?: string; message?: string } } };
      toast.error(axiosErr.response?.data?.error || axiosErr.response?.data?.message || "保存清理策略失败");
      return false;
    } finally {
      setSaving(false);
    }
  };

  return (
    <section className="border rounded-md p-3 sm:p-5 space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <h2 className="text-base font-medium">STRM 清理策略</h2>
          <p className="mt-1 text-xs text-muted-foreground">
            任务同步时的自动清理、保护阈值与删除动作；扫描与清理操作在{" "}
            <Link to="/cleanup" className="text-primary hover:underline">
              STRM 清理
            </Link>{" "}
            页执行。
          </p>
        </div>
      </div>
      {loading ? (
        <div className="text-sm text-muted-foreground">正在加载清理策略...</div>
      ) : (
        <CleanupPolicyCard compact data={data} setData={setData} saving={saving} onSave={save} />
      )}
    </section>
  );
}

/** 设置 → 安全与维护：管理员账号、Cookie 巡检、STRM 清理策略。 */
export default function SecurityMaintenanceTab() {
  return (
    <div className="space-y-5">
      <AccountSecurityPage embedded />
      <CookieInspectCard />
      <CleanupPolicyCardSection />
    </div>
  );
}
