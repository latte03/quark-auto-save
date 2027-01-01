import type { AppConfig } from "../../lib/types";

export type PushConfig = AppConfig["push_config"];
export type PushValue = PushConfig[string];

/** push_config 里保留给事件订阅的键，它不是推送渠道。 */
export const EVENTS_KEY = "events";
/** 成功摘要周期，同样不是推送渠道。 */
export const DIGEST_INTERVAL_KEY = "SUCCESS_DIGEST_MINUTES";
export const DEFAULT_DIGEST_INTERVAL = "10";

export const DIGEST_INTERVALS = [
  { value: "0", label: "关闭" },
  { value: "5", label: "每 5 分钟" },
  { value: "10", label: "每 10 分钟" },
  { value: "30", label: "每 30 分钟" },
  { value: "60", label: "每 60 分钟" },
] as const;

/** 与后端 `poc/notify/events.go` 的 `EventNames()` 同名同序。 */
export const NOTIFY_EVENTS = [
  { value: "download_done", label: "下载成功（进入摘要）" },
  { value: "download_failed", label: "下载失败（实时）" },
  { value: "disk_low", label: "磁盘空间不足（实时）" },
  { value: "task_failed", label: "任务失败（实时）" },
] as const;

export type NotifyEventKey = (typeof NOTIFY_EVENTS)[number]["value"];

const EVENT_KEYS: readonly string[] = NOTIFY_EVENTS.map((event) => event.value);

/** 推送渠道条目：通知策略键不能当成渠道渲染。 */
export function channelEntries(pushConfig: PushConfig): [string, PushValue][] {
  return Object.entries(pushConfig).filter(
    ([key]) => key !== EVENTS_KEY && key !== DIGEST_INTERVAL_KEY,
  );
}

/** 读取成功摘要周期；缺省、未知或非法值回显默认 10 分钟。 */
export function selectedDigestInterval(raw: unknown): string {
  const value = String(raw ?? "").trim();
  return DIGEST_INTERVALS.some((option) => option.value === value)
    ? value
    : DEFAULT_DIGEST_INTERVAL;
}

/** 10 分钟是默认值，写回时删键以便以后跟随版本默认。 */
export function applyDigestInterval(
  pushConfig: PushConfig,
  interval: string,
): PushConfig {
  const next: PushConfig = { ...pushConfig };
  if (interval === DEFAULT_DIGEST_INTERVAL) {
    delete next[DIGEST_INTERVAL_KEY];
  } else {
    next[DIGEST_INTERVAL_KEY] = interval;
  }
  return next;
}

/** `events` 也接受逗号分隔的字符串（后端为了兼容环境变量写法），解析成名单。 */
function parseEventNames(raw: unknown): string[] | null {
  if (Array.isArray(raw)) {
    return raw
      .filter((item): item is string => typeof item === "string")
      .map((name) => name.trim());
  }
  if (typeof raw === "string") return raw.split(",").map((name) => name.trim());
  return null;
}

/**
 * 读取当前勾选的事件。后端语义（`poc/notify/events.go` 的 `resolveEvents`）：
 * 缺键、空数组、空字符串、只写了未知事件名，一律按「全开」处理，所以这几种
 * 情况一律回显成全选；未知事件名不渲染成选项（保存时仍原样带回）。
 */
export function selectedEvents(raw: unknown): string[] {
  const names = parseEventNames(raw);
  if (!names) return [...EVENT_KEYS];
  const known = EVENT_KEYS.filter((key) => names.includes(key));
  return known.length === 0 ? [...EVENT_KEYS] : known;
}

/**
 * 勾选变化后要写进 `push_config.events` 的值。
 *
 * - 四个事件全选 → `undefined`（调用方删掉这个键）：跟随默认，以后后端新增
 *   事件会被自动订阅；**不要**写成"四个都列出来的数组"，那等于把名单写死。
 * - 否则 → 按后端顺序列出勾选项；配置里原本就有的未知事件名原样带上，免得
 *   因为前端不认识就把别人已订阅的事件丢掉。
 */
export function nextEventsValue(
  selected: readonly string[],
  raw: unknown,
): string[] | undefined {
  const known = EVENT_KEYS.filter((key) => selected.includes(key));
  const unknown = (parseEventNames(raw) ?? []).filter(
    (name) => name !== "" && !EVENT_KEYS.includes(name),
  );
  if (known.length === EVENT_KEYS.length && unknown.length === 0) return undefined;
  return [...known, ...unknown];
}

/** 把勾选结果落到 push_config：全选时删键，其余情况写数组。 */
export function applyEvents(
  pushConfig: PushConfig,
  selected: readonly string[],
): PushConfig {
  const next: PushConfig = { ...pushConfig };
  const value = nextEventsValue(selected, pushConfig[EVENTS_KEY]);
  if (value === undefined) {
    delete next[EVENTS_KEY];
  } else {
    next[EVENTS_KEY] = value;
  }
  return next;
}

/**
 * 能否取消这一项。空列表在服务端等于「全开」，所以至少保留一项，
 * 否则用户点"全部取消"反而会把所有告警重新打开。
 */
export function canUncheckEvent(selected: readonly string[], key: string): boolean {
  if (!selected.includes(key)) return true;
  return selected.length > 1;
}
