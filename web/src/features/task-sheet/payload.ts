import type { Task } from "../../lib/types";

/**
 * 提交前归一。目前只处理 `episodes`：留空时直接删掉这个键——服务端只在非空时
 * 落盘，但配置里原本就有这个键时，回写空串会留下一个噪声字段。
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
  return result;
}
