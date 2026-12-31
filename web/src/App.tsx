import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useRef,
  useState,
  type CSSProperties,
} from "react";
import { Loader2 } from "lucide-react";
import { AppSidebar } from "./components/layout/AppSidebar";
import { Topbar } from "./components/layout/Topbar";
import { BootScreen } from "./components/layout/BootScreen";
import { Toast } from "./components/Toast";
import { ToastProvider } from "./components/ToastProvider";
import { ConfirmDialog } from "./components/ConfirmDialog";
import { useBeforeUnload } from "./hooks/use-before-unload";
import { useConsoleSession } from "./hooks/useConsoleSession";
import { useHashRoute } from "./hooks/useHashRoute";
import { useRunController } from "./hooks/useRunController";
import { useSettingsDraft } from "./hooks/useSettingsDraft";
import { useTaskCollection } from "./hooks/useTaskCollection";
import { useThemeMode } from "./hooks/useThemeMode";
import { useToastQueue } from "./hooks/useToastQueue";
import { ScrollArea } from "./components/ui/scroll-area";
import { SidebarInset, SidebarProvider } from "./components/ui/sidebar";
import { TooltipProvider } from "./components/ui/tooltip";
import { OverviewPage } from "./features/OverviewPage";
import { pansouSearchReady } from "./features/settings/pansouConfig";
import type { TaskFilter } from "./features/TasksPage";
import { LoginPage } from "./features/LoginPage";
import { DeleteTaskDialog } from "./features/DeleteTaskDialog";

// Everything except the landing page loads on first visit, so the initial
// bundle stays close to the shell.
const TasksPage = lazy(() =>
  import("./features/TasksPage").then((module) => ({
    default: module.TasksPage,
  })),
);
const FilesPage = lazy(() =>
  import("./features/FilesPage").then((module) => ({
    default: module.FilesPage,
  })),
);
const RunsPage = lazy(() =>
  import("./features/RunsPage").then((module) => ({
    default: module.RunsPage,
  })),
);
const SettingsPage = lazy(() =>
  import("./features/SettingsPage").then((module) => ({
    default: module.SettingsPage,
  })),
);
const SearchPage = lazy(() =>
  import("./features/SearchPage").then((module) => ({
    default: module.SearchPage,
  })),
);
const TaskSheet = lazy(() =>
  import("./features/TaskSheet").then((module) => ({
    default: module.TaskSheet,
  })),
);
const RunLogDialog = lazy(() =>
  import("./features/RunLogDialog").then((module) => ({
    default: module.RunLogDialog,
  })),
);

import { ApiError, getConfig, getSession, getTasks, login } from "./lib/api";
import type { Page, Task, TaskSeed } from "./lib/types";

export default function App() {
  const { toast, notify, dismiss } = useToastQueue();
  const { theme, changeTheme } = useThemeMode();
  const {
    session,
    setSession,
    bootError,
    setBootError,
    expiredNotice,
    markExpired,
    revalidate,
    signOut,
  } = useConsoleSession();

  const {
    route,
    navigate: navigateHash,
    consumeRunId,
    reset: resetRoute,
  } = useHashRoute();
  const page = route.page;

  // 侧边栏宽度：拖拽 Rail 调整，localStorage 持久化（防抖落盘）。
  const [sidebarWidth, setSidebarWidth] = useState(() => {
    const stored = Number(localStorage.getItem("qas-sidebar-width"));
    return stored >= 180 && stored <= 400 ? stored : 232;
  });
  const changeSidebarWidth = useCallback((width: number) => {
    setSidebarWidth(Math.min(400, Math.max(180, width)));
  }, []);
  useEffect(() => {
    const timer = window.setTimeout(
      () => localStorage.setItem("qas-sidebar-width", String(sidebarWidth)),
      300,
    );
    return () => window.clearTimeout(timer);
  }, [sidebarWidth]);
  const [leaveTarget, setLeaveTarget] = useState<Page | null>(null);
  const [taskFilter, setTaskFilter] = useState<TaskFilter>("all");
  const [query, setQuery] = useState("");
  const [taskSheet, setTaskSheet] = useState<{
    open: boolean;
    task: Task | null;
    autoSearch?: boolean;
    /** 盘搜结果的预填：只有 shareurl / taskname。 */
    seed?: TaskSeed;
  }>({ open: false, task: null });
  // 两个 lazy 弹窗首次打开后才挂载；置位后即使关闭也留在树上（保留关闭动画与表单状态）。
  const [taskSheetMounted, setTaskSheetMounted] = useState(false);
  const [runLogMounted, setRunLogMounted] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Task | null>(null);
  const [deleting, setDeleting] = useState(false);

  const taskStore = useTaskCollection(
    Boolean(session?.authenticated) && page === "tasks",
  );
  const runs = useRunController({
    notify,
    refreshTasks: taskStore.refresh,
    revalidate,
  });
  const settings = useSettingsDraft();
  const config = settings.config;

  const {
    apply: applyTasks,
    refresh: refreshTasks,
    save: saveTask,
    remove: removeTask,
    setArchived,
  } = taskStore;
  const {
    runTasks,
    runInline,
    runSign,
    attach: attachRun,
    loadLatest: loadLatestRun,
  } = runs;
  const { load: loadConfig, clear: clearConfig } = settings;

  const booted = useRef(false);
  // 重试/登录可能触发多次引导：只采用最新一次的结果，旧请求晚到也不覆盖状态。
  const bootSeq = useRef(0);
  const contentRef = useRef<HTMLDivElement | null>(null);

  const bootstrap = useCallback(async () => {
    const runId = ++bootSeq.current;
    const current = () => runId === bootSeq.current;
    setBootError("");
    try {
      const info = await getSession();
      if (!current()) return;
      if (!info.authenticated) {
        setSession(info);
        return;
      }
      // 先取到配置与任务再标记已登录，失败时才回得到带重试的启动页。
      const [cfg, payload] = await Promise.all([getConfig(), getTasks()]);
      if (!current()) return;
      loadConfig(cfg);
      applyTasks(payload);
      setSession(info);
      void loadLatestRun();
      if (payload.running) attachRun(payload.running);
    } catch (cause) {
      if (!current()) return;
      if (cause instanceof ApiError && cause.status === 401) {
        markExpired();
        return;
      }
      // Keep the shell in its loading state so the retry screen can come back.
      setBootError(cause instanceof Error ? cause.message : "加载失败");
    }
  }, [
    applyTasks,
    attachRun,
    loadConfig,
    loadLatestRun,
    markExpired,
    setBootError,
    setSession,
  ]);

  useEffect(() => {
    if (booted.current) return;
    booted.current = true;
    void bootstrap();
  }, [bootstrap]);

  // Expiring or logging out must drop every piece of per-session state.
  const wasAuthed = useRef(false);
  const resetRuns = runs.reset;
  const clearTasks = taskStore.clear;
  useEffect(() => {
    if (session?.authenticated) {
      wasAuthed.current = true;
      return;
    }
    if (!wasAuthed.current) return;
    wasAuthed.current = false;
    resetRuns();
    clearTasks();
    clearConfig();
    setTaskSheetMounted(false);
    setRunLogMounted(false);
    setTaskSheet({ open: false, task: null });
    setDeleteTarget(null);
    setDeleting(false);
    setLeaveTarget(null);
    resetRoute();
    setTaskFilter("all");
    setQuery("");
  }, [clearConfig, clearTasks, resetRoute, resetRuns, session?.authenticated]);

  // 打开当帧就直接渲染（不必等 effect），之后由 mounted 标记保持挂载。
  const taskSheetVisible = taskSheetMounted || taskSheet.open;
  const runLogVisible = runLogMounted || runs.logOpen;
  useEffect(() => {
    if (taskSheet.open) setTaskSheetMounted(true);
  }, [taskSheet.open]);
  useEffect(() => {
    if (runs.logOpen) setRunLogMounted(true);
  }, [runs.logOpen]);

  useEffect(() => {
    const el = contentRef.current;
    if (!el) return;
    const viewport = el.closest("[data-slot=scroll-area-viewport]");
    if (viewport instanceof HTMLElement) viewport.scrollTop = 0;
    el.classList.remove("page-enter");
    void el.offsetWidth;
    el.classList.add("page-enter");
  }, [page]);

  const handleLogin = async (username: string, password: string) => {
    try {
      await login(username, password);
    } catch (cause) {
      throw cause instanceof Error ? cause : new Error("登录失败");
    }
    booted.current = false;
    setBootError("");
    await bootstrap();
  };

  const handleLogout = () => {
    void signOut();
  };

  const openTask = (task: Task) => setTaskSheet({ open: true, task });
  // 失效任务的修复入口直接展开搜索面板，少一步。
  const repairTask = (task: Task) =>
    setTaskSheet({ open: true, task, autoSearch: true });
  const openNewTask = () => setTaskSheet({ open: true, task: null });
  // 盘搜「新建任务」：打开的就是这个 TaskSheet，只带 shareurl / taskname 预填。
  const openTaskFromSearch = (seed: TaskSeed) =>
    setTaskSheet({ open: true, task: null, seed });
  const handleDelete = (task: Task) => setDeleteTarget(task);

  const handleSave = async (
    next: Task,
    runAfter: boolean,
  ): Promise<boolean> => {
    const previous = taskSheet.task;
    let savedIndex: number | null = null;
    try {
      const { index } = await saveTask(previous, next);
      savedIndex = index;
      notify(runAfter ? "任务已保存，开始运行" : "任务已保存", "ok");
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "保存失败", "error");
      return false;
    }
    if (!runAfter) return true;
    // 启动失败属于运行问题，不能再报成「保存失败」。
    if (savedIndex == null) {
      notify("任务已保存，但没能定位到它，请在列表里手动运行", "warn");
      return true;
    }
    await runTasks([savedIndex], true);
    return true;
  };

  const confirmDelete = async () => {
    if (!deleteTarget || deleting) return;
    setDeleting(true);
    try {
      await removeTask(deleteTarget);
      setDeleteTarget(null);
      // 从任务面板发起删除时，成功后一并收起面板。
      setTaskSheet({ open: false, task: null });
      notify("任务已删除", "ok");
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "删除失败", "error");
    } finally {
      setDeleting(false);
    }
  };

  // 行内启停：停用的任务离开调度器与「运行全部」，仍可手动运行。
  const toggleTask = async (task: Task, disabled: boolean) => {
    try {
      await saveTask(task, { ...task, disabled });
      notify(disabled ? "任务已停用，不再参与定时调度" : "任务已启用", "ok");
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "操作失败", "error");
    }
  };

  // 归档/取消归档：归档后任务只读，默认列表不显示；取消归档恢复可用。
  const archiveTask = async (task: Task, archived: boolean): Promise<boolean> => {
    try {
      await setArchived(task, archived);
      notify(
        archived ? "任务已归档，不再出现在默认列表" : "已取消归档，可重新编辑与运行",
        "ok",
      );
      return true;
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "操作失败", "error");
      return false;
    }
  };

  const handleSettingsSave = async () => {
    await settings.save();
    // 配置已经落盘；任务列表刷新失败不该把这次保存报成失败。
    void refreshTasks().catch(() => undefined);
  };

  const settingsDirty = page === "settings" && settings.dirty;
  useBeforeUnload(settingsDirty);

  // Leaving settings with edits asks first; the draft is thrown away, not saved.
  const navigate = useCallback(
    (next: Page) => {
      if (next === page) return;
      if (settingsDirty) {
        setLeaveTarget(next);
        return;
      }
      navigateHash(next);
    },
    [navigateHash, page, settingsDirty],
  );

  const goTasks = (filter: TaskFilter = "all") => {
    setTaskFilter(filter);
    navigate("tasks");
  };

  if (!session) {
    return <BootScreen error={bootError} onRetry={() => void bootstrap()} />;
  }

  if (!session.authenticated) {
    return (
      <>
        <LoginPage
          version={session.version}
          notice={expiredNotice || bootError}
          onLogin={handleLogin}
        />
        <Toast toast={toast} onClose={dismiss} />
      </>
    );
  }

  const tasks = taskStore.tasks;
  const bannedCount = tasks.filter((task) => task.status === "banned").length;
  const cloudSaver = config?.source.cloudsaver;
  const cloudReady = Boolean(
    cloudSaver &&
    cloudSaver.enable &&
    cloudSaver.server.trim() &&
    (cloudSaver.token.trim() ||
      (cloudSaver.username.trim() && cloudSaver.password.trim())),
  );
  const panReady = config ? pansouSearchReady(config.source.pansou) : false;
  const xiaReady = Boolean(config?.source.xiageba?.enable);
  const searchReady = cloudReady || panReady || xiaReady;

  return (
    <TooltipProvider delay={220}>
      <ToastProvider notify={notify}>
        <SidebarProvider
          className="h-svh overflow-hidden bg-backdrop"
          style={{ "--sidebar-width": `${sidebarWidth}px` } as CSSProperties}
        >
          {/* Floating Island 外壳：侧边栏与内容是两座独立的悬浮岛，
              各自带 12px 外边距、圆角与阴影；背后的 backdrop 负责留白。 */}
          <AppSidebar
            page={page}
            bannedCount={bannedCount}
            username={session.username}
            onNavigate={navigate}
            onLogout={handleLogout}
            onSidebarResize={changeSidebarWidth}
          />

          <SidebarInset className="min-w-0 flex-col overflow-hidden bg-canvas md:m-3 md:rounded-shell md:border md:border-line md:shadow-shell">
            <Topbar
              search={page === "tasks" ? query : null}
              onSearch={setQuery}
              onRunAll={() => void runTasks([], true)}
              onAddTask={openNewTask}
              onOpenLog={() => navigate("runs")}
            />

            <ScrollArea className="min-h-0 flex-1">
              <div className="px-3 pt-[72px] pb-4 sm:px-4 lg:px-7 lg:pt-[76px] lg:pb-5">
                <div ref={contentRef} className="mx-auto w-full max-w-[1320px]">
                  <Suspense
                    fallback={
                      <div className="flex h-48 items-center justify-center text-muted-ink">
                        <Loader2 className="h-4 w-4 animate-spin" />
                      </div>
                    }
                  >
                    {page === "overview" ? (
                      <OverviewPage
                        tasks={tasks}
                        bannedCount={bannedCount}
                        latestRun={runs.latestRun}
                        onOpenTask={openTask}
                        onRunTask={(task) =>
                          task.index != null &&
                          void runTasks([task.index], true)
                        }
                        onDeleteTask={handleDelete}
                        onRepairTask={repairTask}
                        onToggleTask={toggleTask}
                        onArchiveTask={archiveTask}
                        onOpenLog={() => void runs.openLog()}
                        onRunAll={() => void runTasks([], true)}
                        onGoTasks={goTasks}
                      />
                    ) : null}

                    {page === "tasks" ? (
                      <TasksPage
                        tasks={tasks}
                        initialFilter={taskFilter}
                        query={query}
                        latestRun={runs.latestRun}
                        onQueryChange={setQuery}
                        onOpenTask={openTask}
                        onRunTask={(task) =>
                          task.index != null &&
                          void runTasks([task.index], true)
                        }
                        onDeleteTask={handleDelete}
                        onRepairTask={repairTask}
                        onToggleTask={toggleTask}
                        onArchiveTask={archiveTask}
                      />
                    ) : null}

                    {page === "files" ? (
                      <FilesPage
                        onOpenSettings={() => navigateHash("settings")}
                      />
                    ) : null}

                    {page === "search" ? (
                      <SearchPage
                        searchReady={searchReady}
                        xiagebaEnabled={xiaReady}
                        onNewTask={openTaskFromSearch}
                        onOpenSettings={() => navigateHash("settings")}
                      />
                    ) : null}

                    {page === "runs" ? (
                      <RunsPage
                        running={runs.running}
                        initialRunId={route.runId}
                        onConsumeRunId={consumeRunId}
                        onOpenActive={() => void runs.openLog()}
                      />
                    ) : null}

                    {page === "settings" && config ? (
                      <SettingsPage
                        config={config}
                        setConfig={settings.update}
                        pluginStatus={taskStore.pluginStatus}
                        dirty={settingsDirty}
                        running={runs.running}
                        theme={theme}
                        onThemeChange={changeTheme}
                        onSign={() => void runSign()}
                        onSave={handleSettingsSave}
                        onTasksReload={() => void refreshTasks()}
                        onAdoptDefaults={settings.adoptDefaults}
                        onAdoptPatch={settings.adoptPatch}
                      />
                    ) : null}
                  </Suspense>
                </div>
              </div>
            </ScrollArea>
          </SidebarInset>
        </SidebarProvider>

        {taskSheetVisible ? (
          <Suspense fallback={null}>
            <TaskSheet
              open={taskSheet.open}
              onOpenChange={(open) =>
                // 关掉面板就丢掉预填，下次「新建任务」仍是干净的空表单。
                setTaskSheet((prev) => ({
                  open,
                  task: open ? prev.task : null,
                  autoSearch: open ? prev.autoSearch : undefined,
                  seed: open ? prev.seed : undefined,
                }))
              }
              task={taskSheet.task}
              seed={taskSheet.seed}
              magicRegex={config?.magic_regex ?? []}
              pluginDefaults={taskStore.pluginDefaults}
              searchReady={searchReady}
              onOpenSettings={() => {
                setTaskSheet({ open: false, task: null });
                navigateHash("settings");
              }}
              onSave={handleSave}
              onTry={runInline}
              onDelete={handleDelete}
              onArchive={archiveTask}
              initialSearch={taskSheet.autoSearch}
            />
          </Suspense>
        ) : null}

        {runLogVisible ? (
          <Suspense fallback={null}>
            <RunLogDialog
              open={runs.logOpen}
              onOpenChange={runs.setLogOpen}
              lines={runs.log}
              loading={runs.logLoading}
              running={runs.running}
              dry={runs.dryRun || runs.latestRun?.dry}
              onRunAgain={runs.rerun}
            />
          </Suspense>
        ) : null}

        <DeleteTaskDialog
          target={deleteTarget}
          busy={deleting}
          onOpenChange={() => setDeleteTarget(null)}
          onConfirm={() => void confirmDelete()}
        />

        <ConfirmDialog
          open={leaveTarget !== null}
          onOpenChange={(open) => {
            if (!open) setLeaveTarget(null);
          }}
          title="放弃未保存的设置？"
          description="设置里有改动还没保存，离开后这些改动会丢失。"
          confirmLabel="放弃更改"
          cancelLabel="继续编辑"
          onConfirm={() => {
            const target = leaveTarget;
            setLeaveTarget(null);
            if (settings.savedConfig) settings.update(settings.savedConfig);
            if (target) navigateHash(target);
          }}
        />
      </ToastProvider>

      <Toast
        toast={toast}
        onClose={dismiss}
        className={page === "settings" ? "bottom-[72px]" : undefined}
      />
    </TooltipProvider>
  );
}
