import { useSearchParams } from "react-router-dom";
import { Send, ShieldAlert } from "lucide-react";
import { PageTabs, type PageTabItem } from "@/components/page-tabs";
import TelegramNotifyPage from "@/pages/tg-notify";
import AccountAlertsPage from "@/pages/account-alerts";

type NotifyTab = "telegram" | "alerts";

const TABS: readonly PageTabItem<NotifyTab>[] = [
  { id: "telegram", label: "Telegram", icon: Send },
  { id: "alerts", label: "账号告警", icon: ShieldAlert },
];

/** 设置 → 通知：Telegram 通知与账号告警。Emby 相关配置在「播放与 Emby」。 */
export default function NotifySettingsTab() {
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab: NotifyTab = searchParams.get("tab") === "alerts" ? "alerts" : "telegram";
  const setTab = (tab: NotifyTab) => {
    const next = new URLSearchParams(searchParams);
    next.set("tab", tab);
    setSearchParams(next, { replace: true });
  };

  return (
    <div className="space-y-4">
      <PageTabs tabs={TABS} value={activeTab} onChange={setTab} ariaLabel="通知渠道" />
      {activeTab === "telegram" && <TelegramNotifyPage embedded />}
      {activeTab === "alerts" && <AccountAlertsPage embedded />}
    </div>
  );
}
