import { SwitchField } from "../../components/SwitchField";
import { PageSection } from "../../components/PageSection";
import { useSettings } from "./SettingsContext";

export function TasksSection() {
  const { config, update } = useSettings();
  const autoOnce = config.task_archive?.auto_once ?? false;
  return (
    <PageSection
      id="settings-tasks"
      title="任务"
      description="任务生命周期与归档行为。"
    >
      <div className="rounded-md bg-line-soft/50 px-3 py-2.5">
        <SwitchField
          label="一次性任务完成后自动归档"
          description="开启后，一次性任务成功完成后直接进入「已归档」，不出现在默认任务列表；可在任务页筛选器「已归档」里查看或取消归档。"
          checked={autoOnce}
          onCheckedChange={(checked) =>
            update("task_archive", { ...config.task_archive, auto_once: checked })
          }
        />
      </div>
    </PageSection>
  );
}
