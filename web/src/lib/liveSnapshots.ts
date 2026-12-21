import { deepEqual } from "./compare";
import type { DownloadItem, DownloadJob, PluginConfig, Task } from "./types";

export type TaskCollectionSnapshot = {
  tasks: Task[];
  pluginDefaults: Record<string, PluginConfig>;
  pluginStatus: Record<string, boolean>;
};

/** 轮询结果与当前展示状态完全一致时，调用方可以保留旧引用跳过重渲染。 */
export function sameTaskSnapshot(
  current: TaskCollectionSnapshot,
  next: TaskCollectionSnapshot,
): boolean {
  return (
    deepEqual(current.tasks, next.tasks) &&
    deepEqual(current.pluginDefaults, next.pluginDefaults) &&
    deepEqual(current.pluginStatus, next.pluginStatus)
  );
}

export function sameDownloadJobs(
  current: readonly DownloadJob[],
  next: readonly DownloadJob[],
): boolean {
  return deepEqual(current, next);
}

/**
 * 把 `?detail=1` 响应里的逐文件明细并入缓存。
 * 不一致的条目才替换；全部一致时返回原对象，避免无谓重渲染。
 */
export function mergeDownloadDetails(
  previous: Readonly<Record<string, DownloadItem[]>>,
  jobs: readonly DownloadJob[],
): Record<string, DownloadItem[]> {
  let merged: Record<string, DownloadItem[]> | null = null;
  for (const job of jobs) {
    if (!job.items) continue;
    if (previous[job.id] && deepEqual(previous[job.id], job.items)) continue;
    merged ??= { ...previous };
    merged[job.id] = job.items;
  }
  return merged ?? (previous as Record<string, DownloadItem[]>);
}
