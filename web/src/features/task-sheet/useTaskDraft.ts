import { useCallback, useEffect, useRef, useState } from "react";
import type { AppConfig, PluginConfig, Task, TaskSeed } from "../../lib/types";
import { deepEqual } from "../../lib/compare";
import { useBeforeUnload } from "../../hooks/use-before-unload";
import { emptyTask } from "./constants";

type TaskDraftParams = {
  open: boolean;
  task: Task | null;
  /** 盘搜结果带来的预填，只含 shareurl / taskname。 */
  seed?: TaskSeed;
  magicRegex: AppConfig["magic_regex"];
  pluginDefaults: Record<string, PluginConfig>;
};

/**
 * 新建草稿的初值。`seed` 只覆盖分享链接与任务名——保存路径、排期、结束日期、
 * 插件一律沿用 `emptyTask`，保证「盘搜一键建」与「任务页新建」的默认值唯一。
 */
export function draftFromSeed(seed?: TaskSeed, magicId = ""): Task {
  const base: Task = { ...structuredClone(emptyTask), magic_id: magicId };
  if (!seed) return base;
  return {
    ...base,
    shareurl: seed.shareurl,
    ...(seed.taskname ? { taskname: seed.taskname } : {}),
  };
}

/**
 * 编辑已有任务的草稿：原样深拷贝。`episodes`/`resave` 这类可选字段必须
 * 跟着任务一起进来，否则打开面板保存一次就被清空了。
 */
export function draftFromTask(task: Task): Task {
  return structuredClone(task);
}

export function useTaskDraft({
  open,
  task,
  seed,
  magicRegex,
  pluginDefaults,
}: TaskDraftParams) {
  const [draft, setDraft] = useState<Task>(emptyTask);
  const [baseline, setBaseline] = useState("");
  // 规则列表只在新开面板时用来挑默认值；把它放进依赖会让配置刷新重置草稿。
  const magicRegexRef = useRef(magicRegex);
  // 依赖基本类型而不是 seed 对象本身：父级重渲染时的等价新对象不该重置草稿。
  const seedShareUrl = seed?.shareurl ?? "";
  const seedTaskName = seed?.taskname ?? "";

  useEffect(() => {
    magicRegexRef.current = magicRegex;
  }, [magicRegex]);

  useEffect(() => {
    if (!open) return;
    const next = task
      ? draftFromTask(task)
      : draftFromSeed(
          seedShareUrl
            ? { shareurl: seedShareUrl, ...(seedTaskName ? { taskname: seedTaskName } : {}) }
            : undefined,
          magicRegexRef.current[0]?.id ?? "",
        );
    setDraft(next);
    setBaseline(JSON.stringify(next));
  }, [open, task, seedShareUrl, seedTaskName]);

  const dirty = open && baseline !== "" && !deepEqual(draft, JSON.parse(baseline));
  useBeforeUnload(dirty);

  const update = useCallback(
    <K extends keyof Task,>(key: K, value: Task[K]) =>
      setDraft((prev) => ({ ...prev, [key]: value })),
    [],
  );

  // Overrides equal to the plugin default are dropped, so flipping a switch
  // back leaves no stale override behind.
  const updateAddition = useCallback(
    (plugin: string, key: string, value: string | number | boolean) =>
      setDraft((prev) => {
        const defaults = pluginDefaults[plugin] ?? {};
        const merged: Record<string, string | number | boolean> = {
          ...(prev.addition[plugin] ?? {}),
          [key]: value,
        };
        for (const field of Object.keys(merged)) {
          if (field in defaults && String(merged[field]) === String(defaults[field])) {
            delete merged[field];
          }
        }
        const addition = { ...prev.addition };
        if (Object.keys(merged).length === 0) {
          delete addition[plugin];
        } else {
          addition[plugin] = merged;
        }
        return { ...prev, addition };
      }),
    [pluginDefaults],
  );

  return { draft, setDraft, dirty, update, updateAddition };
}
