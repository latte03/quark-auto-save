import type { LinkState, SearchResponse, SearchResult } from "../types";
import { post, request } from "./client";

/**
 * `/api/search` 的扩展参数（docs/qas-next.md 3.7）。全部可选：旧调用点不传
 * 就保持今天的行为，服务端也允许只实现其中一部分。
 */
export type SearchOptions = {
  /** `只显示有效链接`：让服务端过滤失效项并回 `filtered` 计数。 */
  verify?: boolean;
  /** 指定来源频道（逗号分隔）。 */
  channels?: string;
  /** 指定来源插件（逗号分隔）。 */
  plugins?: string;
  /** 网盘类型，逗号分隔，如 `quark`。 */
  cloud_types?: string;
  /** 强制刷新上游缓存。 */
  refresh?: boolean;
  /** 来源大类：全部 / TG / 插件（pansou 的 `src`）。 */
  src?: "all" | "tg" | "plugin";
  /** CloudSaver 的深度搜索，保留旧参数。 */
  deep?: boolean;
};

function searchQuery(keyword: string, options: SearchOptions): string {
  const params = new URLSearchParams();
  // 现网 handler 读 `keyword`，契约文档（3.7）写的是 `kw`；两个都带同一个值，
  // 服务端采用任一字段都能命中，等契约定下来再删掉多余的那个。
  params.set("keyword", keyword);
  params.set("kw", keyword);
  if (options.deep) params.set("deep", "1");
  if (options.verify) params.set("verify", "1");
  if (options.refresh) params.set("refresh", "1");
  for (const key of ["channels", "plugins", "cloud_types", "src"] as const) {
    const value = options[key]?.trim();
    if (value) params.set(key, value);
  }
  return params.toString();
}

export function searchShares(
  keyword: string,
  options: SearchOptions = {},
): Promise<SearchResponse> {
  return request<SearchResponse>(`/api/search?${searchQuery(keyword, options)}`);
}

export type ResolveSearchResultInput = {
  source: "xiageba";
  result_id: string;
  disk_type?: string;
};

export type ResolvedSearchResult = Pick<
  SearchResult,
  "shareurl" | "disk_type" | "password" | "source"
>;

/** 两阶段搜索源按需把内部 result_id 换成真实分享链接。 */
export function resolveSearchResult(input: ResolveSearchResultInput) {
  return post<ResolvedSearchResult>("/api/search/resolve", input);
}

export type LinkCheckItem = {
  disk_type?: string;
  url: string;
  password?: string;
};

export type LinkCheckResult = {
  url: string;
  state: LinkState;
  message?: string;
};

/** `POST /api/links/check`：服务端没落地时这里会抛错，界面提示「未启用校验」。 */
export function checkLinks(items: LinkCheckItem[]) {
  return post<{ results?: LinkCheckResult[] }>("/api/links/check", { items });
}

export type SourceDetection = {
  cloudsaver: { online: boolean; server?: string };
  pansou: { online: boolean; server?: string };
  alist: { online: boolean; server?: string };
};

export function detectSources() {
  return request<SourceDetection>("/api/sources/detect");
}
