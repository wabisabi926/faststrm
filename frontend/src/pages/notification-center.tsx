import { Navigate, useSearchParams } from "react-router-dom";

/**
 * 旧路径 /notify 兼容跳转：
 * - ?tab=emby（旧 Emby 通知页）→ 设置 → 播放与 Emby
 * - ?tab=alerts → 设置 → 通知中心 → 账号告警
 * - 其余 → 设置 → 通知（Telegram）
 */
export default function NotificationCenterPage() {
  const [searchParams] = useSearchParams();
  const tab = searchParams.get("tab");
  if (tab === "emby") return <Navigate to="/settings/playback" replace />;
  if (tab === "alerts") return <Navigate to="/settings/notify?tab=alerts" replace />;
  return <Navigate to="/settings/notify" replace />;
}
