import type { ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import {
  Activity,
  BellRing,
  Network,
  PlayCircle,
  Settings as SettingsIcon,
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
 * 设置中心统一外壳：单一入口 + 分组二级导航（桌面左侧 / 手机顶部页签）。
 * 各分组页面只负责自己的内容，路由由 App.tsx 映射。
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
    <div className="mx-auto max-w-6xl space-y-4 pb-8">
      <div className="px-1">
        <h1 className="flex items-center gap-2 text-xl font-semibold sm:text-2xl">
          <SettingsIcon className="h-6 w-6" />
          设置
        </h1>
        <p className="mt-1 text-sm text-muted-foreground">
          按用途分组管理 FastStrm 配置；低频与高风险选项默认折叠。
        </p>
      </div>

      {/* 手机 / 窄屏：顶部横向页签 */}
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
        <p className="mt-2 px-1 text-xs text-muted-foreground">{activeTab.description}</p>
      </div>

      <div className="flex flex-col gap-4 md:flex-row md:items-start">
        {/* 桌面：左侧二级导航 */}
        <nav
          aria-label="设置分组"
          className="hidden w-52 shrink-0 flex-col gap-1 md:sticky md:top-4 md:flex"
        >
          {SETTINGS_TABS.map((tab) => {
            const Icon = tab.icon;
            const isActive = tab.id === active;
            return (
              <Link
                key={tab.id}
                to={tab.path}
                aria-current={isActive ? "page" : undefined}
                className={`flex items-start gap-2.5 rounded-md px-3 py-2 text-sm transition-colors ${
                  isActive
                    ? "bg-muted font-medium text-foreground"
                    : "text-muted-foreground hover:bg-muted/60 hover:text-foreground"
                }`}
              >
                <Icon className="mt-0.5 h-4 w-4 shrink-0" />
                <span className="min-w-0">
                  <span className="block">{tab.label}</span>
                  <span className="mt-0.5 block text-xs font-normal text-muted-foreground">
                    {tab.description}
                  </span>
                </span>
              </Link>
            );
          })}
        </nav>

        <div className="min-w-0 flex-1">{children}</div>
      </div>
    </div>
  );
}
