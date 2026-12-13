import type {
  AppConfig,
  PansouEmbeddedConfig,
  PansouMode,
} from "../../lib/types";

/**
 * 三选一的模式（语义见 `poc/server/handlers_links.go` 的 resolvePansouMode）：
 * auto 是**内置优先**、内置起不来才回退远程；显式 embedded 失败就直接报错。
 */
export const PANSOU_MODE_OPTIONS: {
  value: PansouMode;
  label: string;
  hint: string;
}[] = [
  {
    value: "auto",
    label: "自动（优先内置）",
    hint: "优先用内置 pansou；内置起不来时回退到远程实例（前提是填了 server / servers）。",
  },
  {
    value: "embedded",
    label: "内置（只用内置）",
    hint: "只在 QAS 进程内搜；初始化失败会直接报错，不会偷偷切到远程实例。",
  },
  {
    value: "remote",
    label: "远程（只用远程）",
    hint: "只用远程 PanSou 实例（可填多个 servers），内置参数不参与、也不会被启动。",
  },
];

/** 内置参数是 Init 时读一次的，改完必须重启才生效。 */
export const EMBEDDED_RESTART_HINT =
  "这些参数只在第一次初始化时生效，改完需要重启服务端。";

export type EmbeddedNumberKey =
  | "cache_max_size_mb"
  | "outbound_concurrency"
  | "background_workers"
  | "background_tasks"
  | "batch_timeout_seconds"
  | "plugin_timeout_seconds"
  | "async_response_timeout_seconds";

export const EMBEDDED_FIELDS: {
  key: EmbeddedNumberKey;
  label: string;
  hint: string;
  min: number;
  max: number;
}[] = [
  {
    key: "cache_max_size_mb",
    label: "缓存上限 (MB)",
    hint: "两级磁盘缓存上限，内置默认 64；留空用服务端默认。",
    min: 0,
    max: 4096,
  },
  {
    key: "outbound_concurrency",
    label: "出口并发",
    hint: "全进程对外请求总闸，内置默认 8。调太高会一次搜索打满上行。",
    min: 1,
    max: 128,
  },
  {
    key: "background_workers",
    label: "后台补跑线程",
    hint: "超时之后在后台补齐缓存的工作线程数，内置默认 8。",
    min: 1,
    max: 64,
  },
  {
    key: "background_tasks",
    label: "后台补跑队列",
    hint: "后台补跑任务的排队上限，内置默认 32。",
    min: 1,
    max: 512,
  },
  {
    key: "batch_timeout_seconds",
    label: "单次批超时 (秒)",
    hint: "一次搜索最多等多久，超时先返回「处理中」再后台补缓存。",
    min: 1,
    max: 600,
  },
  {
    key: "plugin_timeout_seconds",
    label: "单插件超时 (秒)",
    hint: "单个来源的处理上限；NAS 上冷启动通常要 15–20 秒。",
    min: 1,
    max: 600,
  },
  {
    key: "async_response_timeout_seconds",
    label: "异步窗口 (秒)",
    hint: "插件的异步等待窗口，超时转后台补缓存。",
    min: 1,
    max: 600,
  },
];

export const EMBEDDED_CHANNELS_HINT =
  "要搜的 TG 频道，逗号分隔；留空＝只用插件，不打 t.me。";

export type PansouShelf = {
  /** `auto` 表示没有明确指定，由服务端决定。 */
  mode: PansouMode;
  embedded: PansouEmbeddedConfig;
};

/** 老配置没有 mode 键、或者写了个不认识的值，一律显示「自动」。 */
export function resolvePansouMode(
  mode: PansouMode | "" | string | undefined,
): PansouMode {
  return mode === "embedded" || mode === "remote" ? mode : "auto";
}

const EMPTY_EMBEDDED: PansouEmbeddedConfig = {};

/** 配置落位是 `source.pansou`（mode + embedded 嵌套），见 `poc/server/store.go`。 */
export function readPansou(config: AppConfig): PansouShelf {
  const pansou = config.source.pansou;
  return {
    mode: resolvePansouMode(pansou.mode),
    embedded: pansou.embedded ?? EMPTY_EMBEDDED,
  };
}

/** 只保留认得出来的字段；留空/非法值一律删键，交给服务端默认档。 */
function normalizedEmbedded(next: PansouEmbeddedConfig): PansouEmbeddedConfig {
  const out: PansouEmbeddedConfig = {};
  for (const field of EMBEDDED_FIELDS) {
    const value = next[field.key];
    if (typeof value === "number" && Number.isFinite(value)) {
      out[field.key] = value;
    }
  }
  const channels = next.channels?.map((item) => item.trim()).filter(Boolean);
  if (channels && channels.length > 0) out.channels = channels;
  return out;
}

/**
 * 写配置：`mode` 为 `auto` 时删掉这个键＝跟随服务端。没认出来的键原样保留——
 * 尤其是 `embedded` 里的 `plugins` 白名单与 `proxy_url`，那是服务端默认档里
 * 就存在的字段，前端不渲染也不能丢。
 */
export function writePansou(
  config: AppConfig,
  next: { mode: PansouMode; embedded: PansouEmbeddedConfig },
): AppConfig {
  const pansou = { ...config.source.pansou };
  // 先摘掉认得的字段，再把新值盖上去；剩下的（plugins / proxy_url …）跟着回去。
  const keep: Record<string, unknown> = { ...(pansou.embedded ?? {}) };
  for (const field of EMBEDDED_FIELDS) delete keep[field.key];
  delete keep.channels;
  const embedded: PansouEmbeddedConfig & Record<string, unknown> = {
    ...keep,
    ...normalizedEmbedded(next.embedded),
  };
  if (Object.keys(embedded).length > 0) pansou.embedded = embedded;
  else delete pansou.embedded;
  if (next.mode === "auto") delete pansou.mode;
  else pansou.mode = next.mode;
  return { ...config, source: { ...config.source, pansou } };
}

export type NumberInputParse =
  | { kind: "clear" }
  | { kind: "value"; value: number }
  | { kind: "invalid" };

/** 数字输入框的三态：清空（用服务端默认）/ 合法数字 / 打字打错了。 */
export function parseNumberInput(text: string): NumberInputParse {
  const raw = text.trim();
  if (raw === "") return { kind: "clear" };
  const value = Number(raw);
  if (!Number.isFinite(value) || value < 0) return { kind: "invalid" };
  return { kind: "value", value };
}

export function channelsToText(channels?: string[]): string {
  return (channels ?? []).join(", ");
}

export function textToChannels(text: string): string[] {
  return text
    .split(",")
    .map((item) => item.trim())
    .filter(Boolean);
}
