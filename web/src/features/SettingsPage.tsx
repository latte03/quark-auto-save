import { memo, useEffect, useRef, useState } from "react";
import type { AppConfig } from "../lib/types";
import { PageHeader } from "../components/PageHeader";
import { useToast } from "../components/ToastProvider";
import type { ThemeMode } from "../lib/theme";
import { SettingsProvider } from "./settings/SettingsContext";
import { SettingsNav } from "./settings/SettingsNav";
import { SaveBar } from "./settings/SaveBar";
import { AppearanceSection } from "./settings/AppearanceSection";
import { CookieSection } from "./settings/CookieSection";
import { LogsSection } from "./settings/LogsSection";
import { TasksSection } from "./settings/TasksSection";
import { NotifySection } from "./settings/NotifySection";
import { DownloadSection } from "./settings/DownloadSection";
import { BackupSection } from "./settings/BackupSection";
import { PluginsSection } from "./settings/PluginsSection";
import { MagicSection } from "./settings/MagicSection";
import { SourceSection } from "./settings/SourceSection";
import { PansouHealthSection } from "./settings/PansouHealthSection";
import { AccessSection } from "./settings/AccessSection";
import type { SettingsSection } from "./settings/constants";

// 分区无 props 且只经切片 selector 订阅 store；父页因保存态/导航重渲染时直接跳过。
const MemoAppearanceSection = memo(AppearanceSection);
const MemoCookieSection = memo(CookieSection);
const MemoLogsSection = memo(LogsSection);
const MemoTasksSection = memo(TasksSection);
const MemoNotifySection = memo(NotifySection);
const MemoDownloadSection = memo(DownloadSection);
const MemoBackupSection = memo(BackupSection);
const MemoPluginsSection = memo(PluginsSection);
const MemoMagicSection = memo(MagicSection);
const MemoSourceSection = memo(SourceSection);
const MemoPansouHealthSection = memo(PansouHealthSection);
const MemoAccessSection = memo(AccessSection);

type SettingsPageProps = {
  config: AppConfig;
  setConfig: (updater: React.SetStateAction<AppConfig>) => void;
  pluginStatus: Record<string, boolean>;
  running: boolean;
  dirty: boolean;
  theme: ThemeMode;
  onThemeChange: (mode: ThemeMode) => void;
  onAdoptDefaults: () => void;
  onAdoptPatch: (patch: Partial<AppConfig>) => void;
  onSign: () => void;
  onSave: () => Promise<void>;
  onTasksReload: () => void;
};

export function SettingsPage({
  config,
  setConfig,
  pluginStatus,
  running,
  dirty,
  theme,
  onThemeChange,
  onAdoptDefaults,
  onAdoptPatch,
  onSign,
  onSave,
  onTasksReload,
}: SettingsPageProps) {
  const notify = useToast();
  const [section, setSection] = useState<SettingsSection>("cookie");
  const [saving, setSaving] = useState(false);
  // saving 要等渲染后才生效，连点两下会重复提交，用 ref 做同步锁。
  const savingRef = useRef(false);

  useEffect(() => {
    const frame = window.requestAnimationFrame(() => {
      document
        .getElementById(`settings-${section}`)
        ?.scrollIntoView({ block: "start" });
    });
    return () => window.cancelAnimationFrame(frame);
  }, []);

  const go = (id: SettingsSection) => {
    setSection(id);
    document.getElementById(`settings-${id}`)?.scrollIntoView({
      behavior: "smooth",
      block: "start",
    });
  };

  const save = async () => {
    if (savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    try {
      await onSave();
      notify("配置已保存，调度器已重载", "ok");
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "保存失败", "error");
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  return (
    <SettingsProvider
      config={config}
      setConfig={setConfig}
      pluginStatus={pluginStatus}
      running={running}
      theme={theme}
      onThemeChange={onThemeChange}
      onAdoptDefaults={onAdoptDefaults}
      onAdoptPatch={onAdoptPatch}
      onSign={onSign}
      onTasksReload={onTasksReload}
    >
      <div className="space-y-4">
        <PageHeader
          title="设置"
          description="账号、通知、插件与命名规则。"
        />
        <div className="grid gap-4 lg:grid-cols-[172px_minmax(0,1fr)]">
          <SettingsNav section={section} onNavigate={go} />
          <div className="min-w-0 space-y-4">
            <MemoAppearanceSection />
            <MemoCookieSection />
            <MemoLogsSection />
            <MemoTasksSection />
            <MemoNotifySection />
            <MemoDownloadSection />
            <MemoBackupSection />
            <MemoPluginsSection />
            <MemoMagicSection />
            <MemoSourceSection />
            <MemoPansouHealthSection />
            <MemoAccessSection />
          </div>
        </div>
        <SaveBar dirty={dirty} saving={saving} onSave={() => void save()} />
      </div>
    </SettingsProvider>
  );
}
