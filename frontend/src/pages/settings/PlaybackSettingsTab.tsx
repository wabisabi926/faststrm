import EmbyNotifyPage from "@/pages/emby-notify";
import StrmRouteStrategyCard from "./StrmRouteStrategyCard";

/**
 * 设置 → 播放与 Emby：Emby 连接/反向代理/Webhook/通知/刷库/删除同步 + STRM 路由策略。
 * 两块各自独立保存（Emby 保存走 /api/emby/*，路由策略走 /api/settings 的 strm 字段）。
 */
export default function PlaybackSettingsTab() {
  return (
    <div className="space-y-5">
      <EmbyNotifyPage embedded />
      <StrmRouteStrategyCard />
    </div>
  );
}
