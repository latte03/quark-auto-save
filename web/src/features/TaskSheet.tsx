import { useState } from "react";
import {
  AlertTriangle,
  ArchiveRestore,
  FlaskConical,
  Play,
  Trash2,
} from "lucide-react";
import type { AppConfig, PluginConfig, Task, TaskSeed } from "../lib/types";
import { cn } from "../lib/utils";
import { Button } from "../components/ui/button";
import {
  Sheet,
  SheetBody,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "../components/ui/sheet";
import { TaskStatusBadge } from "../components/TaskStatusBadge";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { useToast } from "../components/ToastProvider";
import { FilePickerDialog } from "./FilePickerDialog";
import { SearchPreviewDialog } from "./SearchPreviewDialog";
import { BasicInfoSection } from "./task-sheet/BasicInfoSection";
import { AdvancedSection } from "./task-sheet/AdvancedSection";
import { ScheduleSection } from "./task-sheet/ScheduleSection";
import { MatchSection } from "./task-sheet/MatchSection";
import { PluginsSection } from "./task-sheet/PluginsSection";
import { WatchSection } from "./task-sheet/WatchSection";
import {
  TaskDraftProvider,
  type PickerMode,
} from "./task-sheet/TaskDraftContext";
import { useTaskDraft } from "./task-sheet/useTaskDraft";
import { normalizeDraft } from "./task-sheet/payload";
import { useShareSearch } from "./task-sheet/useShareSearch";
import { useLinkValidation } from "./task-sheet/useLinkValidation";

type TaskSheetProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  task: Task | null;
  magicRegex: AppConfig["magic_regex"];
  pluginDefaults: Record<string, PluginConfig>;
  searchReady: boolean;
  /** 打开时自动展开搜索面板（失效修复入口直接带用户到搜索）。 */
  initialSearch?: boolean;
  /** 盘搜结果的预填：只有 shareurl / taskname，其余字段仍走面板默认值。 */
  seed?: TaskSeed;
  onOpenSettings: () => void;
  onSave: (task: Task, runAfter: boolean) => Promise<boolean>;
  onTry: (task: Task) => Promise<boolean>;
  onDelete: (task: Task) => void;
  onArchive: (task: Task, archived: boolean) => Promise<boolean>;
};

export function TaskSheet({
  open,
  onOpenChange,
  task,
  magicRegex,
  pluginDefaults,
  searchReady,
  initialSearch = false,
  seed,
  onOpenSettings,
  onSave,
  onTry,
  onDelete,
  onArchive,
}: TaskSheetProps) {
  const notify = useToast();
  const { draft, setDraft, dirty, update, updateAddition } = useTaskDraft({
    open,
    task,
    seed,
    magicRegex,
    pluginDefaults,
  });
  const search = useShareSearch(open, searchReady, initialSearch);
  const link = useLinkValidation(open, task);
  const [picker, setPicker] = useState<PickerMode | null>(null);
  const [confirmClose, setConfirmClose] = useState(false);
  const [saving, setSaving] = useState(false);

  const isNew = !task;
  // 归档任务是只读的：字段禁用，底部只留关闭/取消归档/删除。
  const readOnly = Boolean(task?.archived_at);
  const banned = Boolean(draft.shareurl_ban);
  const onceMode = draft.mode === "once";
  const downloadOnly = Boolean(draft.download_only);
  const watchMode = Boolean(draft.watch);

  const requestClose = () => {
    if (!dirty) {
      onOpenChange(false);
      return;
    }
    setConfirmClose(true);
  };

  // 校验失败时把第一个出错的字段滚到视野中央并聚焦，省去自己找。
  const focusField = (id: string) => {
    const el = document.getElementById(id);
    if (!el) return;
    el.scrollIntoView({ behavior: "smooth", block: "center" });
    if (el instanceof HTMLElement) el.focus({ preventScroll: true });
  };

  // 保存与试运行共用同一份规范化结果，避免两条路径的字段产生差异。
  const buildPayload = () => {
    if (downloadOnly) {
      if (!draft.taskname.trim() || !draft.savepath.trim()) {
        notify("任务名称、网盘源目录为必填项", "warn");
        focusField(!draft.taskname.trim() ? "taskname" : "savepath");
        return null;
      }
      if (!draft.local_download?.dir?.trim()) {
        notify("仅下载任务需要选择本地下载目录", "warn");
        focusField("download-dir");
        return null;
      }
    } else if (watchMode) {
      const subject =
        draft.watch?.title?.trim() || draft.taskname.trim();
      if (!subject || !draft.savepath.trim()) {
        notify("追更任务需要片名（或任务名称）与云端保存路径", "warn");
        focusField(!subject ? "watch-title" : "savepath");
        return null;
      }
    } else if (
      !draft.taskname.trim() ||
      !draft.shareurl.trim() ||
      !draft.savepath.trim()
    ) {
      notify("任务名称、分享链接、保存路径为必填项", "warn");
      focusField(
        !draft.taskname.trim()
          ? "taskname"
          : !draft.shareurl.trim()
            ? "shareurl"
            : "savepath",
      );
      return null;
    }
    // normalizeDraft 负责「空的 episodes 不进提交」等归一，见 payload.ts。
    const next = normalizeDraft({
      ...draft,
      shareurl_ban: undefined,
      status: banned ? "tracking" : draft.status,
    });
    if (!onceMode) delete next.mode;
    if (!downloadOnly) delete next.download_only;
    return next;
  };

  const submit = async (runAfter: boolean) => {
    if (saving) return;
    const next = buildPayload();
    if (!next) return;
    setSaving(true);
    try {
      const saved = await onSave(next, runAfter);
      // 保存失败时保留面板与草稿，失败提示由父级给出。
      if (saved) onOpenChange(false);
    } catch (cause) {
      // 父级按约定返回 false，但抛错时也要有可见反馈。
      notify(cause instanceof Error ? cause.message : "保存失败", "error");
    } finally {
      setSaving(false);
    }
  };

  const tryRun = async () => {
    if (saving) return;
    const next = buildPayload();
    if (!next) return;
    setSaving(true);
    try {
      if (await onTry(next)) {
        notify("试运行已开始，可点「运行记录」查看日志", "ok");
      }
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "试运行启动失败", "error");
    } finally {
      setSaving(false);
    }
  };

  const unarchive = async () => {
    if (!task || saving) return;
    setSaving(true);
    try {
      if (await onArchive(task, false)) onOpenChange(false);
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "操作失败", "error");
    } finally {
      setSaving(false);
    }
  };

  return (
    <TaskDraftProvider
      value={{
        draft,
        setDraft,
        update,
        updateAddition,
        magicRegex,
        pluginDefaults,
        search,
        link,
        searchReady,
        onOpenSettings,
        openPicker: setPicker,
      }}
    >
      <Sheet
        open={open}
        onOpenChange={(next) => {
          if (next) onOpenChange(true);
          else requestClose();
        }}
      >
        <SheetContent className="w-full sm:!max-w-[600px]">
          <SheetHeader>
            <div className="flex items-center gap-2">
              <SheetTitle>{isNew ? "新增任务" : draft.taskname}</SheetTitle>
              {isNew ? null : <TaskStatusBadge status={draft.status} />}
            </div>
            <SheetDescription>
              {isNew
                ? "填写分享链接与保存规则；保存后可立即运行。"
                : readOnly
                  ? "任务已归档（只读）。取消归档后才能编辑或运行。"
                  : "编辑任务配置，或修复失效链接后立即重跑。"}
            </SheetDescription>
          </SheetHeader>

          <SheetBody className="space-y-4 [&_[data-slot=field-label]]:text-muted-ink">
            <fieldset
              disabled={readOnly}
              inert={readOnly || undefined}
              className={cn(
                "m-0 min-w-0 space-y-4 border-0 p-0",
                readOnly && "pointer-events-none",
              )}
            >
              <BasicInfoSection />
              <ScheduleSection open={open} />
              {watchMode ? (
                <WatchSection />
              ) : downloadOnly ? (
                <p className="rounded-md border border-line bg-line-soft/40 px-3 py-2.5 text-[12px] leading-5 text-muted-ink">
                  仅下载任务按网盘目录与本地目录的差集增量下载，命名规则与插件不参与。
                </p>
              ) : (
                <>
                  <MatchSection open={open} />
                  <PluginsSection open={open} />
                </>
              )}
              {/* 高级分组两种任务都显示：队列优先级对仅下载任务同样生效。 */}
              <AdvancedSection />
            </fieldset>
          </SheetBody>

          <SheetFooter className="flex-row items-center justify-between gap-2">
            {isNew ? (
              <span className="text-[12px] text-subtle">
                保存后可在任务列表继续编辑
              </span>
            ) : (
              <Button
                variant="ghost"
                size="sm"
                className="text-danger hover:bg-danger-soft hover:text-danger"
                disabled={saving}
                onClick={() => {
                  // 删除走确认弹窗；面板在删除成功后由父级关闭，取消时保留草稿。
                  if (task) onDelete(task);
                }}
              >
                <Trash2 className="h-3.5 w-3.5" />
                删除任务
              </Button>
            )}
            <div className="flex items-center gap-2">
              {readOnly ? (
                <>
                  <Button variant="secondary" size="sm" onClick={requestClose}>
                    关闭
                  </Button>
                  <Button size="sm" disabled={saving} onClick={() => void unarchive()}>
                    <ArchiveRestore className="h-3.5 w-3.5" />
                    取消归档
                  </Button>
                </>
              ) : (
                <>
                  <Button variant="secondary" size="sm" onClick={requestClose}>
                    取消
                  </Button>
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={saving}
                    onClick={() => void tryRun()}
                  >
                    <FlaskConical className="h-3.5 w-3.5" />
                    试运行
                  </Button>
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={saving}
                    onClick={() => void submit(false)}
                  >
                    保存
                  </Button>
                  <Button size="sm" disabled={saving} onClick={() => void submit(true)}>
                    {banned ? (
                      <AlertTriangle className="h-3.5 w-3.5" />
                    ) : (
                      <Play className="h-3.5 w-3.5" />
                    )}
                    {onceMode ? "保存并执行" : "保存并运行"}
                  </Button>
                </>
              )}
            </div>
          </SheetFooter>
        </SheetContent>
      </Sheet>

      <ConfirmDialog
        open={confirmClose}
        onOpenChange={setConfirmClose}
        title="放弃未保存的修改？"
        description={
          isNew
            ? "这个新任务还没有保存，关闭后填写的内容会丢失。"
            : "关闭后，这个任务里改动的内容不会保存。"
        }
        confirmLabel="放弃修改"
        cancelLabel="继续编辑"
        onConfirm={() => {
          setConfirmClose(false);
          onOpenChange(false);
        }}
      />

      <FilePickerDialog
        open={picker !== null}
        mode={picker ?? "savepath"}
        task={draft}
        onOpenChange={(next) => {
          if (!next) setPicker(null);
        }}
        onPickPath={(path) => {
          update("savepath", path);
          setPicker(null);
          notify(`保存路径已设为 ${path}`, "ok");
        }}
      />

      <SearchPreviewDialog
        open={search.previewHit !== null}
        hit={search.previewHit}
        task={draft}
        onOpenChange={(next) => {
          if (!next) search.setPreviewHit(null);
        }}
        onUse={(hit) => {
          setDraft((prev) => ({
            ...prev,
            shareurl: hit.shareurl,
            shareurl_ban: undefined,
            status: "tracking",
          }));
          link.markOk();
          search.setPreviewHit(null);
          search.setShow(false);
          notify("已填入候选链接，保存后生效", "ok");
        }}
      />
    </TaskDraftProvider>
  );
}
