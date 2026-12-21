import type { ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import {
  Activity,
  BellRing,
  Network,
  PlayCircle,
  ShieldCheck,
  SlidersHorizontal,
  type LucideIcon,
} from "lucide-react";
import { PageTabs } from "@/components/page-tabs";

export type SettingsSection =
  | "general"
  | "network"
  | "playback"
  | "monitor"
  | "notify"
  | "security";

interface SettingsTabDef {
  id: SettingsSection;
  label: string;
  path: string;
  icon: LucideIcon;
  description: string;
}

export const SETTINGS_TABS: readonly SettingsTabDef[] = [
  {
    id: "general",
    label: "基础",
    path: "/settings",
    icon: SlidersHorizontal,
    description: "STRM 生成、文件类型与请求控制",
  },
  {
    id: "network",
    label: "网络中心",
    path: "/settings/network",
    icon: Network,
    description: "访问地址、IPv6 与公网访问",
  },
  {
    id: "playback",
    label: "播放与 Emby",
    path: "/settings/playback",
    icon: PlayCircle,
    description: "Emby 连接、反代、Webhook 与播放路由",
  },
  {
    id: "monitor",
    label: "生活事件监控",
    path: "/settings/monitor",
    icon: Activity,
    description: "监控开关、路径映射与状态",
  },
  {
    id: "notify",
    label: "通知",
    path: "/settings/notify",
    icon: BellRing,
    description: "Telegram 与账号告警",
  },
  {
    id: "security",
    label: "安全与维护",
    path: "/settings/security",
    icon: ShieldCheck,
    description: "管理员账号、Cookie 巡检与清理策略",
  },
];

/**
 * 设置中心外壳：分组导航在侧边栏（桌面）；窄屏侧边栏收起时用顶部页签切换。
 * 内容区只展示当前分组标题与说明，不再重复一列左侧导航。
 */
export function SettingsShell({
  active,
  children,
}: {
  active: SettingsSection;
  children: ReactNode;
}) {
  const navigate = useNavigate();
  const activeTab = SETTINGS_TABS.find((t) => t.id === active) ?? SETTINGS_TABS[0];
  return (
    <div className="mx-auto max-w-5xl space-y-4 pb-8">
      <div className="px-1">
        <h1 className="text-xl font-semibold sm:text-2xl">{activeTab.label}</h1>
        <p className="mt-1 text-sm text-muted-foreground">{activeTab.description}</p>
      </div>

      {/* 手机 / 窄屏：侧边栏收起时用顶部页签切换分组 */}
      <div className="md:hidden">
        <PageTabs
          tabs={SETTINGS_TABS.map((t) => ({ id: t.id, label: t.label, icon: t.icon }))}
          value={active}
          onChange={(id) => {
            const next = SETTINGS_TABS.find((t) => t.id === id);
            if (next) navigate(next.path);
          }}
          ariaLabel="设置分组"
        />
      </div>

      <div className="min-w-0">{children}</div>
    </div>
  );
}
