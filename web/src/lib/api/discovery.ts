import { request } from "./client";

export type DiscoveryFilterOption = {
  name: string;
  value: string;
};

export type DiscoveryFilter = {
  key: string;
  name: string;
  init: string;
  value: DiscoveryFilterOption[];
};

export type DiscoveryClass = {
  type_id: string;
  type_name: string;
};

export type DiscoveryPosterItem = {
  /** 当前上游列表不保证返回 id，卡片 key 必须用标题/封面/序号兜底。 */
  vod_id?: string;
  vod_name: string;
  vod_pic: string;
  vod_subtitle?: string;
  vod_douban_score?: number | string;
};

export type DiscoveryDoubanHome = {
  class: DiscoveryClass[];
  filters: Record<string, DiscoveryFilter[]>;
};

export type DiscoveryDoubanList = {
  list: DiscoveryPosterItem[];
  page: number;
  pagecount: number;
};

export type DiscoveryDoubanParams = {
  categoryId?: string;
  page?: number;
  filters?: Record<string, string>;
};

export type DiscoveryBangumiItem = {
  id: number;
  name: string;
  airDate: string;
  score: number | string;
  image: string;
};

export type DiscoveryBangumiDay = {
  id: number;
  cn: string;
  items: DiscoveryBangumiItem[];
};

export type DiscoveryBangumi = {
  days: DiscoveryBangumiDay[];
};

export type DiscoveryCategoryItem = {
  id: string;
  title: string;
  type: string;
  createdAt: string;
};

export type DiscoveryCategory = {
  id: number | string;
  name: string;
  image?: string;
  sort?: number;
  latest?: DiscoveryCategoryItem[];
};

export type DiscoveryCategories = {
  data: DiscoveryCategory[];
};

function doubanQuery(params: DiscoveryDoubanParams): string {
  const search = new URLSearchParams();
  if (params.categoryId) {
    search.set("categoryId", params.categoryId);
    search.set("page", String(params.page ?? 1));
    search.set("filters", JSON.stringify(params.filters ?? {}));
  }
  const query = search.toString();
  return query ? `?${query}` : "";
}

export function getDiscoveryDouban(
  params: DiscoveryDoubanParams,
  signal?: AbortSignal,
): Promise<DiscoveryDoubanHome | DiscoveryDoubanList> {
  return request<DiscoveryDoubanHome | DiscoveryDoubanList>(
    `/api/discovery/douban${doubanQuery(params)}`,
    { signal },
  );
}

export function getDiscoveryBangumi(
  signal?: AbortSignal,
): Promise<DiscoveryBangumi> {
  return request<DiscoveryBangumi>("/api/discovery/bangumi", { signal });
}

export function getDiscoveryCategories(
  signal?: AbortSignal,
): Promise<DiscoveryCategories> {
  return request<DiscoveryCategories>("/api/discovery/categories", { signal });
}
