import { useEffect, useState } from "react";
import { toast } from "sonner";
import axiosInstance from "@/lib/axios";
import type { AxiosError } from "axios";
import { DirectoryTreeDialog } from "@/pages/task/components/DirectoryTreeDialog";
import { LocalDirectoryTreeDialog } from "@/pages/task/components/LocalDirectoryTreeDialog";
import { MonitorSettingsTab } from "./MonitorSettingsTab";
import { CookieInspectCard } from "./CookieInspectCard";
import {
  DEFAULT_MONITOR_CONFIG,
  type PathMapping,
  type MonitorState,
  type VerifyResult,
  type DisplayMonitorState,
} from "./types";

/**
 * 设置 → 监控与巡检：Cookie 巡检 + 生活事件监控。
 * 逻辑从原 settings.tsx 拆出，字段与接口保持不变。
 */
export default function MonitorSettingsPage() {
  const [loading, setLoading] = useState(true);
  const [accounts, setAccounts] = useState<string[]>([]);
  const [monitorStates, setMonitorStates] = useState<MonitorState[]>([]);
  const [verifying, setVerifying] = useState(false);
  const [verifyResult, setVerifyResult] = useState<VerifyResult>(null);

  // Life monitor form state
  const [monitorEnabled, setMonitorEnabled] = useState(false);
  const [selectedAccounts, setSelectedAccounts] = useState<string[]>([]);
  const [pollInterval, setPollInterval] = useState(10);
  const [pathMappings, setPathMappings] = useState<PathMapping[]>([]);
  const [newMappingAccount, setNewMappingAccount] = useState<string>("__all__");
  const [removeEmptyDirs, setRemoveEmptyDirs] = useState(true);
  const [notifyOnlyOnError, setNotifyOnlyOnError] = useState(false);
  const [eventTypes, setEventTypes] = useState({
    create: true,
    remove: true,
    rename: true,
    move: true,
  });
  const [minFileSizeMb, setMinFileSizeMb] = useState("");
  const [firstPullMode, setFirstPullMode] = useState<"latest" | "all" | "last">("latest");
  const [moveMediaMode, setMoveMediaMode] = useState<"recreate" | "local_move">("local_move");
  const [moveOutRemoveLocalStrm, setMoveOutRemoveLocalStrm] = useState(true);
  const [mediaMountPaths, setMediaMountPaths] = useState("");

  const [newCloudPath, setNewCloudPath] = useState("");
  const [newLocalPath, setNewLocalPath] = useState("");

  const [cloudPickerOpen, setCloudPickerOpen] = useState(false);
  const [localPickerOpen, setLocalPickerOpen] = useState(false);
  const [pickerTargetRow, setPickerTargetRow] = useState(-1);
  const [pickerAccount, setPickerAccount] = useState("");

  const displayMonitorStates: DisplayMonitorState = (() => {
    const byAccount = new Map<string, MonitorState>();
    for (const s of monitorStates) byAccount.set(s.account, s);
    const result: DisplayMonitorState = [];
    const seen = new Set<string>();
    for (const acc of selectedAccounts) {
      seen.add(acc);
      const saved = byAccount.get(acc);
      if (saved) {
        result.push(saved);
      } else {
        result.push({
          account: acc,
          running: false,
          status: "待保存配置",
          eventsProcessed: 0,
          pending: true,
        });
      }
    }
    for (const s of monitorStates) {
      if (!seen.has(s.account)) {
        result.push(s);
      }
    }
    return result;
  })();

  const refreshMonitorStates = async () => {
    try {
      const monitorResp = await axiosInstance.get("/api/lifeMonitor");
      const rawStates = monitorResp.data?.states || [];
      setMonitorStates(
        rawStates.map((s: Record<string, unknown>) => ({
          account: String(s.account || ""),
          running: Boolean(s.running),
          status: String(s.status || s.error || ""),
          eventsProcessed: Number(s.eventsProcessed ?? s.eventCount ?? 0),
          lastError: String(s.lastError || s.error || ""),
        }))
      );
    } catch (e) {
      console.error("Failed to refresh monitor states:", e);
    }
  };

  useEffect(() => {
    const loadData = async () => {
      try {
        const settingsResp = await axiosInstance.get("/api/settings");
        const settings = settingsResp.data || {};
        const monitor = settings.lifeMonitor || DEFAULT_MONITOR_CONFIG;
        setMonitorEnabled(monitor.enabled);
        setSelectedAccounts(monitor.accounts || []);
        setPollInterval(monitor.pollInterval || 10);
        setPathMappings(monitor.pathMappings || []);
        setRemoveEmptyDirs(monitor.removeEmptyDirs ?? true);
        setNotifyOnlyOnError(monitor.notifyOnlyOnError ?? false);
        setEventTypes(monitor.eventTypes || DEFAULT_MONITOR_CONFIG.eventTypes);
        const loadedMinSize = typeof monitor.minFileSize === "number" ? monitor.minFileSize : 0;
        setMinFileSizeMb(loadedMinSize > 0 ? (loadedMinSize / (1024 * 1024)).toString() : "");
        setFirstPullMode(monitor.firstPullMode || "latest");
        setMoveMediaMode(monitor.moveMediaMode || "local_move");
        setMoveOutRemoveLocalStrm(monitor.moveOutRemoveLocalStrm ?? true);
        setMediaMountPaths((monitor.mediaMountPath || []).join("\n"));

        const accountsResp = await axiosInstance.get("/api/account");
        setAccounts(
          (accountsResp.data || [])
            .filter((a: { accountType?: string }) => a.accountType === "115")
            .map((a: { name: string }) => a.name)
        );
        await refreshMonitorStates();
      } catch (err) {
        console.error("加载设置失败:", err);
        toast.error("加载设置失败");
      } finally {
        setLoading(false);
      }
    };
    void loadData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const parseMb = (raw: string) => {
    const mb = parseFloat(raw);
    return Number.isFinite(mb) && mb > 0 ? Math.floor(mb * 1024 * 1024) : 0;
  };

  const parseLines = (raw: string) =>
    Array.from(
      new Set(
        raw
          .split(/\r?\n/)
          .map((line) => line.trim())
          .filter((line) => line.length > 0)
      )
    );

  const buildMonitorUpdates = (
    overrides: Partial<{
      enabled: boolean;
      accounts: string[];
      pathMappings: PathMapping[];
    }> = {}
  ) => ({
    enabled: monitorEnabled,
    accounts: selectedAccounts,
    pollInterval,
    pathMappings: pathMappings.map((mapping) => ({ ...mapping, mappingType: mapping.mappingType ?? "media" })),
    removeEmptyDirs,
    notifyOnlyOnError,
    eventTypes,
    minFileSize: parseMb(minFileSizeMb),
    firstPullMode,
    moveMediaMode,
    moveOutRemoveLocalStrm,
    mediaMountPath: parseLines(mediaMountPaths),
    ...overrides,
  });

  const toggleAccount = (accountName: string) => {
    setSelectedAccounts((prev) =>
      prev.includes(accountName) ? prev.filter((a) => a !== accountName) : [...prev, accountName]
    );
  };

  const addPathMapping = () => {
    if (!newCloudPath.trim() || !newLocalPath.trim()) {
      toast.error("请填写完整的路径映射");
      return;
    }
    setPathMappings((prev) => [
      ...prev,
      {
        account: newMappingAccount !== "__all__" ? newMappingAccount : undefined,
        cloudPath: newCloudPath.trim(),
        localPath: newLocalPath.trim(),
      },
    ]);
    setNewCloudPath("");
    setNewLocalPath("");
  };

  const removePathMapping = (index: number) => {
    setPathMappings((prev) => prev.filter((_, i) => i !== index));
  };

  const openCloudPicker = (rowIndex: number, account?: string) => {
    setPickerTargetRow(rowIndex);
    setPickerAccount(account || accounts[0] || "");
    setCloudPickerOpen(true);
  };

  const openLocalPicker = (rowIndex: number) => {
    setPickerTargetRow(rowIndex);
    setLocalPickerOpen(true);
  };

  const openNewCloudPicker = () => {
    setPickerTargetRow(-1);
    setPickerAccount(newMappingAccount !== "__all__" ? newMappingAccount : accounts[0] || "");
    setCloudPickerOpen(true);
  };

  const openNewLocalPicker = () => {
    setPickerTargetRow(-1);
    setLocalPickerOpen(true);
  };

  const handleCloudPathSelected = (path: string) => {
    if (pickerTargetRow >= 0) {
      const updated = [...pathMappings];
      updated[pickerTargetRow] = { ...updated[pickerTargetRow], cloudPath: path };
      setPathMappings(updated);
    } else {
      setNewCloudPath(path);
    }
    setCloudPickerOpen(false);
  };

  const handleLocalPathSelected = (path: string) => {
    if (pickerTargetRow >= 0) {
      const updated = [...pathMappings];
      updated[pickerTargetRow] = { ...updated[pickerTargetRow], localPath: path };
      setPathMappings(updated);
    } else {
      setNewLocalPath(path);
    }
    setLocalPickerOpen(false);
  };

  const handleVerify = async () => {
    if (selectedAccounts.length === 0) {
      toast.error("请先选择账号");
      return;
    }
    setVerifying(true);
    setVerifyResult(null);
    try {
      const perAccount: { account: string; success: boolean; message: string; details?: Record<string, unknown> }[] = [];
      for (const account of selectedAccounts) {
        try {
          const resp = await axiosInstance.post("/api/lifeMonitor", {
            action: "verify",
            account,
          });
          perAccount.push({ account, ...resp.data });
        } catch (apiErr: unknown) {
          const msg = apiErr instanceof Error ? apiErr.message : "请求失败";
          perAccount.push({ account, success: false, message: msg });
        }
      }
      const allSuccess = perAccount.every((r) => r.success);
      const successCount = perAccount.filter((r) => r.success).length;
      setVerifyResult({
        success: allSuccess,
        message: allSuccess
          ? `所有 ${perAccount.length} 个账号验证通过`
          : `${successCount}/${perAccount.length} 个账号通过`,
        perAccount,
      });
      if (allSuccess) {
        toast.success("账号验证通过，生活事件已开启");
      } else {
        toast.error(`${perAccount.length - successCount} 个账号验证失败`);
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : "验证失败";
      toast.error(msg);
      setVerifyResult({ success: false, message: msg, perAccount: [] });
    } finally {
      setVerifying(false);
    }
  };

  const handleStartMonitor = async () => {
    try {
      const resp = await axiosInstance.post("/api/lifeMonitor", {
        action: "updateConfig",
        updates: buildMonitorUpdates(),
      });
      toast.success(resp.data?.message || "监控已更新");
      await refreshMonitorStates();
    } catch (error: unknown) {
      const apiError = error as { response?: { data?: { error?: string; message?: string } } };
      toast.error(apiError.response?.data?.error || apiError.response?.data?.message || "启动监控失败");
      await refreshMonitorStates();
    }
  };

  const handleStopMonitor = async (account: string) => {
    try {
      await axiosInstance.post("/api/lifeMonitor", { action: "stop", account });
      toast.success(`监控已停止: ${account}`);
      await refreshMonitorStates();
    } catch {
      toast.error("停止监控失败");
      await refreshMonitorStates();
    }
  };

  const handleRemoveFromMonitor = async (account: string) => {
    try {
      const nextSelected = selectedAccounts.filter((a) => a !== account);
      const nextMappings = pathMappings.filter((mapping) => mapping.account !== account);
      await axiosInstance.post("/api/lifeMonitor", {
        action: "updateConfig",
        updates: buildMonitorUpdates({ accounts: nextSelected, pathMappings: nextMappings }),
      });
      setSelectedAccounts(nextSelected);
      setPathMappings(nextMappings);
      toast.success(`已从监控列表移除「${account}」`);
      await refreshMonitorStates();
    } catch (error: unknown) {
      let msg = `从监控列表移除「${account}」失败`;
      if (error && typeof error === "object" && "response" in error) {
        const apiError = error as { response?: { data?: { message?: string; error?: string } } };
        msg = apiError.response?.data?.message || apiError.response?.data?.error || msg;
      }
      toast.error(msg);
      await refreshMonitorStates();
    }
  };

  const handleStartAccount = async (account: string) => {
    try {
      const resp = await axiosInstance.post("/api/lifeMonitor", { action: "start", account });
      toast.success(resp.data?.message || `监控已启动: ${account}`);
      await refreshMonitorStates();
    } catch (err) {
      const axiosErr = err as AxiosError<{ error?: string }>;
      const msg = axiosErr?.response?.data?.error || axiosErr?.message || "启动监控失败";
      toast.error(msg);
      await refreshMonitorStates();
    }
  };

  if (loading) return <div className="text-sm text-muted-foreground">加载中...</div>;

  return (
    <>
      <CookieInspectCard />
      <MonitorSettingsTab
        monitorEnabled={monitorEnabled}
        setMonitorEnabled={setMonitorEnabled}
        accounts={accounts}
        selectedAccounts={selectedAccounts}
        toggleAccount={toggleAccount}
        pollInterval={pollInterval}
        setPollInterval={setPollInterval}
        eventTypes={eventTypes}
        setEventTypes={setEventTypes}
        removeEmptyDirs={removeEmptyDirs}
        setRemoveEmptyDirs={setRemoveEmptyDirs}
        notifyOnlyOnError={notifyOnlyOnError}
        setNotifyOnlyOnError={setNotifyOnlyOnError}
        minFileSizeMb={minFileSizeMb}
        setMinFileSizeMb={setMinFileSizeMb}
        firstPullMode={firstPullMode}
        setFirstPullMode={setFirstPullMode}
        moveMediaMode={moveMediaMode}
        setMoveMediaMode={setMoveMediaMode}
        moveOutRemoveLocalStrm={moveOutRemoveLocalStrm}
        setMoveOutRemoveLocalStrm={setMoveOutRemoveLocalStrm}
        mediaMountPaths={mediaMountPaths}
        setMediaMountPaths={setMediaMountPaths}
        pathMappings={pathMappings}
        setPathMappings={setPathMappings}
        newMappingAccount={newMappingAccount}
        setNewMappingAccount={setNewMappingAccount}
        newCloudPath={newCloudPath}
        setNewCloudPath={setNewCloudPath}
        newLocalPath={newLocalPath}
        setNewLocalPath={setNewLocalPath}
        openCloudPicker={openCloudPicker}
        openLocalPicker={openLocalPicker}
        openNewCloudPicker={openNewCloudPicker}
        openNewLocalPicker={openNewLocalPicker}
        addPathMapping={addPathMapping}
        removePathMapping={removePathMapping}
        verifying={verifying}
        verifyResult={verifyResult}
        handleVerify={handleVerify}
        displayMonitorStates={displayMonitorStates}
        handleStopMonitor={handleStopMonitor}
        handleStartAccount={handleStartAccount}
        handleRemoveFromMonitor={handleRemoveFromMonitor}
        handleStartMonitor={handleStartMonitor}
      />

      <DirectoryTreeDialog
        open={cloudPickerOpen}
        onOpenChange={setCloudPickerOpen}
        account={pickerAccount}
        onSelect={handleCloudPathSelected}
      />
      <LocalDirectoryTreeDialog
        open={localPickerOpen}
        onOpenChange={setLocalPickerOpen}
        onSelect={handleLocalPathSelected}
      />
    </>
  );
}
