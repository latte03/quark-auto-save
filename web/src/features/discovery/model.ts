import type {
  DiscoveryClass,
  DiscoveryFilter,
} from "../../lib/api/discovery";

export type DiscoveryTab = "category" | "douban" | "bangumi";

export const DISCOVERY_TABS: {
  value: DiscoveryTab;
  label: string;
}[] = [
  { value: "category", label: "资源分类" },
  { value: "douban", label: "热门影视" },
  { value: "bangumi", label: "番组放送" },
];

export const DEFAULT_DOUBAN_CATEGORY = "tv";

export function preferredCategoryId(
  classes: DiscoveryClass[],
  preferred = DEFAULT_DOUBAN_CATEGORY,
): string {
  if (classes.some((item) => item.type_id === preferred)) return preferred;
  return classes[0]?.type_id ?? preferred;
}

export function defaultFiltersFor(
  all: Record<string, DiscoveryFilter[]> | undefined,
  categoryId: string,
): Record<string, string> {
  const result: Record<string, string> = {};
  for (const filter of all?.[categoryId] ?? []) {
    result[filter.key] = filter.init;
  }
  return result;
}

export function scoreText(score: unknown): string {
  const value =
    typeof score === "number" ? score : Number.parseFloat(String(score ?? ""));
  if (!Number.isFinite(value) || value <= 0) return "";
  return value.toFixed(1);
}

export function currentWeekday(date = new Date()): number {
  const day = date.getDay();
  return day === 0 ? 7 : day;
}

export function weekdayLabel(id: number): string {
  const labels: Record<number, string> = {
    1: "一",
    2: "二",
    3: "三",
    4: "四",
    5: "五",
    6: "六",
    7: "日",
  };
  return `星期${labels[id] ?? id}`;
}

export function discoveryError(cause: unknown): string {
  if (cause instanceof Error && cause.message.trim()) return cause.message;
  return "内容加载失败，请稍后重试";
}
