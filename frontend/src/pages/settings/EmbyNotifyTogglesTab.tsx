import { useCallback, useEffect, useState } from "react";
import axiosInstance from "@/lib/axios";
import { NotifySettingsSection } from "@/pages/emby-notify/NotifySettingsSection";
import { DEFAULT_NOTIFY_SETTINGS, type EmbySettings } from "@/pages/emby-notify/types";

const NOTIFY_KEYS = [
  "notifyMediaAdded",
  "notifyMediaRemoved",
  "notifyPlayback",
  "playbackShowProgress",
  "playbackShowOverview",
] as const;

/**
 * 通知中心 → Emby 事件通知开关。
 * 字段属于 Emby 配置，但用户心智是“通知”，因此放在通知中心；
 * 保存时只 patch 这 5 个字段，不覆盖播放页维护的连接/反代/Webhook 配置。
 */
export function EmbyNotifyTogglesTab({
  onRegisterSave,
}: {
  onRegisterSave: (fn: () => Promise<void>) => void;
}) {
  const [settings, setSettings] = useState<EmbySettings>(DEFAULT_NOTIFY_SETTINGS);
  const [initial, setInitial] = useState<EmbySettings>(DEFAULT_NOTIFY_SETTINGS);

  const reload = useCallback(async () => {
    try {
      const resp = await axiosInstance.get("/api/emby/settings");
      const loaded = { ...DEFAULT_NOTIFY_SETTINGS, ...(resp.data || {}) };
      setSettings(loaded);
      setInitial(loaded);
    } catch {
      // 加载失败时保留默认，不影响其他通知渠道
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  const updateSetting = useCallback(<K extends keyof EmbySettings>(key: K, value: EmbySettings[K]) => {
    setSettings((prev) => ({ ...prev, [key]: value }));
  }, []);

  const save = useCallback(async () => {
    const patch: Record<string, unknown> = {};
    for (const key of NOTIFY_KEYS) {
      if (settings[key] !== initial[key]) patch[key] = settings[key];
    }
    if (Object.keys(patch).length === 0) return;
    try {
      await axiosInstance.post("/api/emby/settings", patch);
      await reload();
    } catch {
      // 由通知中心统一保存流程提示（此处不重复 toast）
      throw new Error("Emby 通知设置保存失败");
    }
  }, [settings, initial, reload]);

  useEffect(() => {
    onRegisterSave(save);
  }, [onRegisterSave, save]);

  return <NotifySettingsSection settings={settings} updateSetting={updateSetting} />;
}
