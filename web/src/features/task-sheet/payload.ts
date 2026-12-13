import type { Task } from "../../lib/types";
import { priorityOf } from "./priority";

/**
 * 提交前归一。
 *
 * - `episodes`：留空时删掉这个键——服务端只在非空时落盘，但配置里原本就有这个
 *   键时，回写空串会留下一个噪声字段。
 * - `priority`：「普通」是后端缺省值，不写进去，免得每个任务都多一行 noise。
 *
 * 集号格式故意**不在这里校验**：`quark.ParseEpisodes` 已经会逐段报中文原因，
 * 前端抢先拒会让两边的口径打架。
 */
export function normalizeDraft(next: Task): Task {
  const result: Task = { ...next };
  const episodes = result.episodes?.trim() ?? "";
  if (episodes) {
    result.episodes = episodes;
  } else {
    delete result.episodes;
  }
  const priority = priorityOf(result.priority);
  if (priority === "normal") delete result.priority;
  else result.priority = priority;
  return result;
}
