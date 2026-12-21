import { useCallback, useRef } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import TelegramNotifyPage from "@/pages/tg-notify";
import AccountAlertsPage from "@/pages/account-alerts";
import { EmbyNotifyTogglesTab } from "./EmbyNotifyTogglesTab";

/** 设置 → 通知中心：Telegram、Emby 事件通知与账号告警同页平铺，统一一个保存按钮。 */
export default function NotifySettingsTab() {
  const savers = useRef<Array<() => Promise<void>>>([]);
  const registerTelegram = useCallback((fn: () => Promise<void>) => { savers.current[0] = fn; }, []);
  const registerEmby = useCallback((fn: () => Promise<void>) => { savers.current[1] = fn; }, []);
  const registerAlerts = useCallback((fn: () => Promise<void>) => { savers.current[2] = fn; }, []);

  const onSave = async () => {
    try {
      for (const save of savers.current) {
        if (save) await save();
      }
    } catch {
      toast.error("部分通知设置保存失败，请检查后重试");
    }
  };

  return (
    <div className="space-y-5">
      <TelegramNotifyPage embedded hideSave onRegisterSave={registerTelegram} />
      <EmbyNotifyTogglesTab onRegisterSave={registerEmby} />
      <AccountAlertsPage embedded hideSave onRegisterSave={registerAlerts} />
      <div className="sticky bottom-0 z-10 flex items-center gap-2 border-t bg-background/95 py-3 backdrop-blur-sm">
        <Button onClick={() => void onSave()} className="flex-1 sm:flex-initial">
          保存通知设置
        </Button>
      </div>
    </div>
  );
}
