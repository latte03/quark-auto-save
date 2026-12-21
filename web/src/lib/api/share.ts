import { post } from "./client";

export type ShareValidation = {
  ok: boolean;
  title?: string;
  count?: number;
  message?: string;
};

export function validateShare(shareurl: string) {
  return post<ShareValidation>("/api/share/validate", { shareurl });
}

export type ShareDetailFile = {
  name: string;
  fid: string;
  is_dir: boolean;
  size: number;
  category?: string;
  matched: boolean;
  saved: boolean;
  renamed?: string;
};

export type ShareDetail = {
  title: string;
  savepath: string;
  pattern: string;
  replace: string;
  total: number;
  files: ShareDetailFile[];
};

export type ShareDetailRequest = {
  shareurl: string;
  pdir_fid?: string;
  taskname: string;
  pattern: string;
  replace: string;
  savepath: string;
  update_subdir?: string;
  ignore_extension?: boolean;
};

export function shareDetail(payload: ShareDetailRequest) {
  return post<ShareDetail>("/api/share/detail", payload);
}

/**
 * 分享摘要（docs/qas-next.md P1-4，契约已由后端 fileshare 波次落地）。
 * 所有字段按「缺失即可不展示」处理，前端不把它们当成必要条件。
 */
export type ShareSummary = {
  title: string;
  fid?: string;
  /** 摘要对应的根目录，其余路径都相对它。 */
  path?: string;
  file_count?: number;
  episode_count?: number;
  /** 缺失的集号（数字）；没有任何集号时后端会留空。 */
  missing_episodes?: number[];
  size_distribution?: {
    min: number;
    median: number;
    max: number;
    total: number;
    count?: number;
  };
  /** `episodes` 按集统计，`files` 表示没解析出集号、退化为按文件统计。 */
  size_basis?: "episodes" | "files";
  has_archive?: boolean;
  archives?: string[];
  junk_files?: string[];
  dirs?: string[];
  /** 节点数超过上限时后端截断并置真。 */
  truncated?: boolean;
  warnings?: string[];
};

export function shareSummary(payload: { shareurl: string; subpath?: string }) {
  return post<ShareSummary>("/api/share/summary", payload);
}

export type RenamePreviewItem = {
  name: string;
  matched: boolean;
  renamed: string;
};

export function previewRename(payload: {
  taskname: string;
  magic_id?: string;
  pattern: string;
  replace: string;
  files: string[];
}, signal?: AbortSignal) {
  return post<{
    pattern: string;
    replace: string;
    files: RenamePreviewItem[];
  }>("/api/rename/preview", payload, signal ? { signal } : undefined);
}
