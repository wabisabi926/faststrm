import { useEffect, type ReactElement } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { SettingsShell, type SettingsSection } from "./settings/SettingsShell";
import GeneralSettingsTab from "./settings/GeneralSettingsTab";
import NetworkCenterTab from "./settings/NetworkCenterTab";
import PlaybackSettingsTab from "./settings/PlaybackSettingsTab";
import MonitorSettingsPage from "./settings/MonitorSettingsPage";
import NotifySettingsTab from "./settings/NotifySettingsTab";
import SecurityMaintenanceTab from "./settings/SecurityMaintenanceTab";

const SECTION_COMPONENTS: Record<SettingsSection, () => ReactElement> = {
  general: GeneralSettingsTab,
  network: NetworkCenterTab,
  playback: PlaybackSettingsTab,
  monitor: MonitorSettingsPage,
  notify: NotifySettingsTab,
  security: SecurityMaintenanceTab,
};

export default function SettingsPage({
  section = "general",
}: {
  section?: SettingsSection;
}) {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();

  // 兼容旧链接：/settings?tab=monitor|notify|security|cleanup
  useEffect(() => {
    const tab = searchParams.get("tab");
    if (!tab) return;
    if (tab === "cleanup") {
      navigate("/cleanup", { replace: true });
    } else if (tab === "monitor") {
      navigate("/settings/monitor", { replace: true });
    } else if (tab === "notify") {
      navigate("/settings/notify", { replace: true });
    } else if (tab === "security") {
      navigate("/settings/security", { replace: true });
    }
  }, [searchParams, navigate]);

  const Content = SECTION_COMPONENTS[section] ?? GeneralSettingsTab;
  return (
    <SettingsShell active={section}>
      <Content />
    </SettingsShell>
  );
}
