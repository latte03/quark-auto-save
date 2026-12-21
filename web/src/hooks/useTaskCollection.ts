import { useCallback, useEffect, useRef, useState } from "react";
import { createTask, deleteTask, getTasks, setTaskArchived, updateTask } from "../lib/api";
import { deepEqual } from "../lib/compare";
import {
  sameTaskSnapshot,
  type TaskCollectionSnapshot,
} from "../lib/liveSnapshots";
import type { Task, TasksPayload } from "../lib/types";

const POLL_MS = 10_000;

const EMPTY_COLLECTION: TaskCollectionSnapshot = {
  tasks: [],
  pluginDefaults: {},
  pluginStatus: {},
};

export function useTaskCollection(polling: boolean) {
  const [collection, setCollection] =
    useState<TaskCollectionSnapshot>(EMPTY_COLLECTION);
  // 任何能改变展示状态的操作提交后递增；轮询响应只有版本未变时才允许落盘。
  const stateVersion = useRef(0);
  const refreshInFlight = useRef<Promise<TasksPayload> | null>(null);
  // 写操作按发出顺序编号：晚到的旧保存/删除/归档响应不能覆盖新结果。
  const mutationSeq = useRef(0);
  const appliedMutationSeq = useRef(0);

  const commitMutation = useCallback(
    (requestId: number, payload: Pick<TasksPayload, "tasks">) => {
      if (requestId <= appliedMutationSeq.current) return;
      appliedMutationSeq.current = requestId;
      stateVersion.current += 1;
      // 在途轮询基于写入前的快照，即使稍后返回也不会落盘；允许后续刷新另起一趟。
      refreshInFlight.current = null;
      setCollection((prev) =>
        deepEqual(prev.tasks, payload.tasks)
          ? prev
          : { ...prev, tasks: payload.tasks },
      );
    },
    [],
  );

  const apply = useCallback((payload: TasksPayload) => {
    // 引导/登录替换整份集合，也应作废此前还在飞的读和写响应。
    mutationSeq.current += 1;
    appliedMutationSeq.current = mutationSeq.current;
    stateVersion.current += 1;
    refreshInFlight.current = null;
    const next: TaskCollectionSnapshot = {
      tasks: payload.tasks,
      pluginDefaults: payload.task_plugins_default ?? {},
      pluginStatus: payload.plugin_status ?? {},
    };
    setCollection((prev) => (sameTaskSnapshot(prev, next) ? prev : next));
  }, []);

  const refresh = useCallback(async () => {
    // 轮询与运行结束后的刷新共用一趟；慢请求不会被定时器叠出多份。
    if (refreshInFlight.current) return refreshInFlight.current;
    const baseVersion = stateVersion.current;
    const request = (async () => {
      const payload = await getTasks();
      if (baseVersion === stateVersion.current) {
        stateVersion.current += 1;
        const next: TaskCollectionSnapshot = {
          tasks: payload.tasks,
          pluginDefaults: payload.task_plugins_default ?? {},
          pluginStatus: payload.plugin_status ?? {},
        };
        setCollection((prev) => (sameTaskSnapshot(prev, next) ? prev : next));
      }
      return payload;
    })();
    refreshInFlight.current = request;
    try {
      return await request;
    } finally {
      if (refreshInFlight.current === request) refreshInFlight.current = null;
    }
  }, []);

  const save = useCallback(async (previous: Task | null, next: Task) => {
    const requestId = ++mutationSeq.current;
    const index = previous?.index ?? null;
    const payload =
      index != null ? await updateTask(index, next) : await createTask(next);
    commitMutation(requestId, payload);
    // 新建的任务由后端追加到末尾，直接取返回列表的索引比按名字回查可靠。
    const created = payload.tasks.length - 1;
    return { payload, index: index ?? (created >= 0 ? created : null) };
  }, [commitMutation]);

  const remove = useCallback(async (task: Task) => {
    if (task.index == null) return;
    const requestId = ++mutationSeq.current;
    const payload = await deleteTask(task.index);
    commitMutation(requestId, payload);
  }, [commitMutation]);

  const setArchived = useCallback(async (task: Task, archived: boolean) => {
    if (task.index == null) return;
    const requestId = ++mutationSeq.current;
    const payload = await setTaskArchived(task.index, archived);
    commitMutation(requestId, payload);
  }, [commitMutation]);

  const clear = useCallback(() => {
    mutationSeq.current += 1;
    appliedMutationSeq.current = mutationSeq.current;
    stateVersion.current += 1;
    refreshInFlight.current = null;
    setCollection(EMPTY_COLLECTION);
  }, []);

  // One-shot tasks complete on the server when their download finishes, after
  // the run stream is closed; a slow poll keeps the list in sync. Hidden tabs
  // skip polling, and becoming visible pulls immediately before resuming.
  useEffect(() => {
    if (!polling) return;
    let stopped = false;
    let ticking = false;
    let refreshAgain = false;
    let timer = 0;
    const hidden = () => document.visibilityState === "hidden";

    const clearTimer = () => {
      if (!timer) return;
      window.clearTimeout(timer);
      timer = 0;
    };
    const schedule = () => {
      clearTimer();
      if (stopped || hidden()) return;
      timer = window.setTimeout(() => void tick(), POLL_MS);
    };
    const tick = async () => {
      clearTimer();
      if (stopped || hidden()) return;
      if (ticking) {
        refreshAgain = true;
        return;
      }
      ticking = true;
      try {
        do {
          refreshAgain = false;
          await refresh().catch(() => undefined);
        } while (
          refreshAgain &&
          !stopped &&
          !hidden()
        );
      } finally {
        ticking = false;
      }
      schedule();
    };
    const onVisibility = () => {
      if (hidden()) {
        clearTimer();
        return;
      }
      void tick();
    };

    document.addEventListener("visibilitychange", onVisibility);
    void tick();
    return () => {
      stopped = true;
      clearTimer();
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [polling, refresh]);

  const { tasks, pluginDefaults, pluginStatus } = collection;
  return { tasks, pluginDefaults, pluginStatus, apply, refresh, save, remove, setArchived, clear };
}
