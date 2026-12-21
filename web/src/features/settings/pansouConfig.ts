import type { PansouHealthEmbedded } from "../../lib/api";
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

/**
 * 侧边栏盘搜 / 任务面板搜索是否可用。
 * remote 必须有至少一个远程实例地址；auto / embedded 只看启用开关——内置能否
 * 初始化由服务端决定（不可用时 /api/search 会给出明确错误），不能因为 server
 * 留空就把内置模式误判成「未配置搜索源」。
 */
export function pansouSearchReady(
  pansou: AppConfig["source"]["pansou"],
): boolean {
  if (!pansou.enable) return false;
  if (resolvePansouMode(pansou.mode) === "remote") {
    const endpoints = [pansou.server, ...(pansou.servers ?? [])];
    return endpoints.some(
      (value) => typeof value === "string" && value.trim() !== "",
    );
  }
  return true;
}

const EMPTY_EMBEDDED: PansouEmbeddedConfig = {};

/** 配置落位是 `source.pansou`（mode + embedded 嵌套），见 `poc/server/store.go`。 */
export function readPansou(config: Pick<AppConfig, "source">): PansouShelf {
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
 * `plugins` 白名单的三态：
 * - 调用方没有显式给这个键（老调用点只改数字/频道）＝别碰它，沿用配置里的值；
 * - 显式给空数组＝"全部启用"，删键跟随服务端默认（与校验后为空等价）；
 * - 非空＝写这份勾选集合（去空、去重、保持顺序）。
 */
function normalizedPlugins(
  next: PansouEmbeddedConfig,
): { present: boolean; value?: string[] } {
  if (!Object.prototype.hasOwnProperty.call(next, "plugins")) {
    return { present: false };
  }
  const names = (next.plugins ?? []).map((item) => item.trim()).filter(Boolean);
  const unique = names.filter((item, index) => names.indexOf(item) === index);
  return { present: true, value: unique.length > 0 ? unique : undefined };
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
  // 先摘掉认得的字段，再把新值盖上去；剩下的（proxy_url …）跟着回去。
  const keep: Record<string, unknown> = { ...(pansou.embedded ?? {}) };
  for (const field of EMBEDDED_FIELDS) delete keep[field.key];
  delete keep.channels;
  // plugins 单独处理：没显式给就沿用旧值，给空数组就删键。
  const previousPlugins = Array.isArray(keep.plugins)
    ? (keep.plugins as string[])
    : undefined;
  delete keep.plugins;
  const embedded: PansouEmbeddedConfig & Record<string, unknown> = {
    ...keep,
    ...normalizedEmbedded(next.embedded),
  };
  const plugins = normalizedPlugins(next.embedded);
  if (plugins.present) {
    if (plugins.value) embedded.plugins = plugins.value;
  } else if (previousPlugins) {
    // 只改数字/频道时白名单原样带回，别把用户在别处配好的东西丢了。
    embedded.plugins = [...previousPlugins];
  }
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

/* ────────────────────────── 启用的插件（白名单） ────────────────────────── */

/** 清单来源：health 的 available_plugins → whitelist → plugins → 本地配置。 */
export type PluginCatalogSource = "available" | "whitelist" | "plugins" | "config" | "none";

export type PluginCatalog = {
  names: string[];
  source: PluginCatalogSource;
  /**
   * `available_plugins` 才是"编译进二进制的全部插件"；退化来源（whitelist / 生效列表 /
   * 本地配置）只是能显示的那一部分，界面上要说明清单可能不全。
   */
  complete: boolean;
};

/** 列表去空、去重、保持首次出现的顺序。 */
function uniqueNames(names?: string[]): string[] {
  const cleaned = (names ?? []).map((item) => item.trim()).filter(Boolean);
  return cleaned.filter((item, index) => cleaned.indexOf(item) === index);
}

/**
 * 「启用的插件」勾选列表的候选清单。
 * health 可用时优先用 `available_plugins`（编译进二进制的全部）；老后端没有这个字段时
 * 退化成 `whitelist` / 生效列表；health 整个拿不到时退到本地配置里的白名单——
 * 能显示就显示，报错留给 health 面板。
 */
export function pluginCatalog(
  healthEmbedded?: PansouHealthEmbedded | null,
  configured?: string[],
): PluginCatalog {
  const available = uniqueNames(healthEmbedded?.available_plugins);
  if (available.length > 0) {
    return { names: available, source: "available", complete: true };
  }
  const whitelist = uniqueNames(healthEmbedded?.whitelist);
  if (whitelist.length > 0) {
    return { names: whitelist, source: "whitelist", complete: false };
  }
  const effective = uniqueNames(healthEmbedded?.plugins);
  if (effective.length > 0) {
    return { names: effective, source: "plugins", complete: false };
  }
  const local = uniqueNames(configured);
  if (local.length > 0) {
    return { names: local, source: "config", complete: false };
  }
  return { names: [], source: "none", complete: false };
}

export type PluginPick = {
  /** 候选清单（顺序即展示顺序）。 */
  catalog: string[];
  /** 勾选中的插件。 */
  selected: string[];
  /** 配置里有、清单里没有的名字（二进制没编译进来），保存时原样保留。 */
  preserved: string[];
  /** 配置缺键/空数组＝跟随默认（全部启用）。 */
  followingDefault: boolean;
  /** 勾了几个之外还剩几个没勾。 */
  unchecked: number;
};

/**
 * 由「候选清单 + 配置里的白名单」算出勾选状态。
 * 白名单为空＝全部启用，所以全部勾上；否则只勾白名单里出现的名字。
 */
export function readPluginPick(
  catalog: string[],
  configured?: string[],
): PluginPick {
  const names = uniqueNames(catalog);
  const cfg = uniqueNames(configured);
  const followingDefault = cfg.length === 0;
  const selected = followingDefault
    ? [...names]
    : names.filter((name) => cfg.includes(name));
  return {
    catalog: names,
    selected,
    preserved: cfg.filter((name) => !names.includes(name)),
    followingDefault,
    unchecked: names.length - selected.length,
  };
}

/** 至少启用一个：空数组语义是"全部"，没法表达"零个"。 */
export const LAST_PLUGIN_HINT =
  "至少启用一个插件：空数组等于「全部启用」，没法表达「一个都不启用」。";

/**
 * 把勾选集合折算成要写进配置的值：
 * - 全部勾上＝跟默认等价，删键（返回 undefined），之后服务端有新增插件也会自动启用；
 * - 部分勾选＝写这份数组，未编译的名字（preserved）跟着保留，别动用户在别处配过的东西。
 */
export function pluginPayload(
  catalog: string[],
  selected: string[],
  preserved: string[] = [],
): string[] | undefined {
  const names = uniqueNames(catalog);
  const ordered = names.filter((name) => selected.includes(name));
  if (ordered.length === names.length && names.length > 0) return undefined;
  const kept = uniqueNames(preserved).filter((name) => !ordered.includes(name));
  return [...ordered, ...kept];
}

export type PluginToggle =
  /** 写回配置；`plugins` 为 undefined ＝删键（跟随默认）。 */
  | { kind: "update"; plugins: string[] | undefined }
  /** 拒绝改动：最后一个勾选项不许取消，或名字不在清单里。 */
  | { kind: "hold"; reason: "last" | "unknown" };

/** 勾 / 取消一个插件，算出新的白名单值。 */
export function togglePlugin(
  catalog: string[],
  configured: string[] | undefined,
  name: string,
): PluginToggle {
  const pick = readPluginPick(catalog, configured);
  if (!pick.catalog.includes(name)) return { kind: "hold", reason: "unknown" };
  const checked = pick.selected.includes(name);
  if (checked) {
    if (pick.selected.length <= 1) return { kind: "hold", reason: "last" };
    return {
      kind: "update",
      plugins: pluginPayload(
        pick.catalog,
        pick.selected.filter((item) => item !== name),
        pick.preserved,
      ),
    };
  }
  return {
    kind: "update",
    plugins: pluginPayload(
      pick.catalog,
      [...pick.selected, name],
      pick.preserved,
    ),
  };
}

/** 只改白名单：`plugins` 为 undefined 时删键＝全部启用。 */
export function writePlugins(
  config: AppConfig,
  plugins: string[] | undefined,
): AppConfig {
  const shelf = readPansou(config);
  const embedded: PansouEmbeddedConfig = {
    ...shelf.embedded,
    // 显式写空数组：writePansou 据此删掉这个键。
    plugins: plugins ? [...plugins] : [],
  };
  return writePansou(config, { mode: shelf.mode, embedded });
}
