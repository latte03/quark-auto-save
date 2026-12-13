import type { TaskPriority } from "../../lib/types";

/** 三档优先级；「普通」是缺省值，后端空值也按 normal 处理。 */
export const PRIORITY_OPTIONS: {
  value: TaskPriority;
  label: string;
}[] = [
  { value: "high", label: "高（优先出队）" },
  { value: "normal", label: "普通（默认）" },
  { value: "low", label: "低（让位给追更）" },
];

export const PRIORITY_HINT =
  "追更、准点上线的任务用「普通」或「高」；一次性批量升级几十 GB 用「低」，它会排在后面并主动让位，避免堵住日常追更。";

export const PRIORITY_LABEL = "队列优先级";

/**
 * 读任务上的优先级：缺键、空串、不认识的值一律当「普通」——后端
 * （task-20）也是这个口径，两边都不会因为一个错字改变出队顺序。
 */
export function priorityOf(value?: string | null): TaskPriority {
  const normalized = typeof value === "string" ? value.trim().toLowerCase() : "";
  return normalized === "high" || normalized === "low" ? normalized : "normal";
}

/** 「普通」不写进 Task：后端空值即普通，写进去只是噪声。 */
export function needsPriorityKey(value?: string | null): boolean {
  return priorityOf(value) !== "normal";
}
