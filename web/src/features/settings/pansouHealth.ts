import type {
  PansouHealth,
  PansouHealthEmbedded,
  PansouHealthRemote,
} from "../../lib/api";

/** `poc/pansoubridge` 的 ProxySource：direct / options / env / unknown。 */
export type ProxyNote = {
  tone: "danger" | "warn" | "ok";
  title: string;
  description: string;
};

export function isEmbeddedReady(embedded?: PansouHealthEmbedded): boolean | undefined {
  if (!embedded) return undefined;
  if (typeof embedded.ready === "boolean") return embedded.ready;
  // bridge 的 HealthInfo 叫 Initialized。
  if (typeof embedded.initialized === "boolean") return embedded.initialized;
  return undefined;
}

export function pluginNames(embedded?: PansouHealthEmbedded): string[] {
  return Array.isArray(embedded?.plugins) ? embedded.plugins : [];
}

/**
 * 插件三档计数：可启用（编译进二进制的全部）/ 生效（本次真的跑了）/ 未编译（配置了但没编进来）。
 * 字段缺失就给 undefined，界面上缺哪项不显示哪项，不补造数字。
 */
export type PluginStats = {
  available?: number;
  effective?: number;
  missing?: number;
};

function countOf(names?: string[]): number | undefined {
  return Array.isArray(names) ? names.length : undefined;
}

export function pluginStats(embedded?: PansouHealthEmbedded): PluginStats {
  if (!embedded) return {};
  // 空数组一律当"没给"：available_plugins=[] 与白名单为空（＝全部启用）都不能算成 0。
  const available =
    countOf(embedded.available_plugins) ||
    // 老后端没有 available_plugins：白名单非空时至少是"能启用"的下界。
    countOf(embedded.whitelist) ||
    undefined;
  const effective =
    countOf(embedded.plugins) ||
    (typeof (embedded.plugin_count ?? embedded.imported_count) === "number"
      ? (embedded.plugin_count ?? embedded.imported_count)
      : undefined);
  const missing = countOf(embedded.missing);
  return { available, effective, missing };
}

/** 「可启用 21 / 生效 3 / 未编译 1」，缺的项不写。 */
export function pluginCountsText(stats: PluginStats): string | null {
  const parts: string[] = [];
  if (stats.available !== undefined) parts.push(`可启用 ${stats.available}`);
  if (stats.effective !== undefined) parts.push(`生效 ${stats.effective}`);
  if (stats.missing !== undefined) parts.push(`未编译 ${stats.missing}`);
  return parts.length > 0 ? parts.join(" / ") : null;
}

/** 生效 < 可启用时，告诉用户去哪儿把插件开起来（面板在上、勾选在搜索源里）。 */
export function pluginEnableHint(stats: PluginStats): string | null {
  if (stats.available === undefined || stats.effective === undefined) return null;
  if (stats.effective >= stats.available) return null;
  return `生效 ${stats.effective} < 可启用 ${stats.available}：可在上方「搜索源 → 内置参数 → 启用的插件」里勾选，改完需重启服务端。`;
}

/** 配置了但没编译进来：勾选列表里开不起来，必须 warn 出来。 */
export function missingPluginsNotice(
  embedded?: PansouHealthEmbedded,
): string | null {
  const missing = (embedded?.missing ?? []).filter(Boolean);
  if (missing.length === 0) return null;
  return `配置里有 ${missing.length} 个插件没编进当前二进制：${missing.join(", ")}。这些名字不会出现在生效列表里，重新编译内置 pansou 或从白名单里去掉。`;
}

/** 插件数：优先数注册名单，其次用服务端给的计数，都没有就写"未知"。 */
export function pluginCountText(embedded?: PansouHealthEmbedded): string {
  const names = pluginNames(embedded);
  if (names.length > 0) return `${names.length} 个`;
  const count = embedded?.plugin_count ?? embedded?.imported_count;
  return typeof count === "number" ? `${count} 个` : "未知";
}

export function cacheMaxText(embedded?: PansouHealthEmbedded): string | null {
  const value = embedded?.cache_max_mb ?? embedded?.cache_max_size_mb;
  return typeof value === "number" ? `${value} MB` : null;
}

export function outboundText(embedded?: PansouHealthEmbedded): string | null {
  const value =
    embedded?.outbound_concurrency ?? embedded?.outbound_max_concurrency;
  return typeof value === "number" ? String(value) : null;
}

export function secondsText(value?: number): string | null {
  return typeof value === "number" ? `${value} 秒` : null;
}

/** 单次批超时：后端 final 字段叫 `plugin_batch_timeout_seconds`，契约里是 `batch_timeout_seconds`。 */
export function batchTimeoutText(embedded?: PansouHealthEmbedded): string | null {
  return secondsText(
    embedded?.batch_timeout_seconds ?? embedded?.plugin_batch_timeout_seconds,
  );
}

/** 内置模式不该暴露 pansou 的 JWT 认证；这里把两种写法都读一遍。 */
export function authLabel(health?: PansouHealth | null): string | null {
  const enabled =
    health?.embedded?.auth_enabled ?? (health?.auth_disabled ? false : undefined);
  if (enabled === undefined) return null;
  return enabled
    ? "未关闭：内置模式不应暴露 pansou 的认证接口"
    : "已关闭（不暴露 pansou 的 JWT 接口）";
}

export function modeLabel(mode?: string): string {
  switch (mode) {
    case "embedded":
      return "内置";
    case "remote":
      return "远程";
    case "auto":
      return "自动";
    // mode=embedded 但 Init 失败：内置起不来，而且按新语义不会换源。
    case "failed":
      return "失败";
    default:
      return "未知";
  }
}

/** `effective_mode === "failed"`：显式内置失败，必须红条报错，且不能提示"已回退远程"。 */
export function failedNotice(
  health?: PansouHealth | null,
): ProxyNote | null {
  if (health?.effective_mode !== "failed") return null;
  return {
    tone: "danger",
    title: "内置初始化失败（mode=embedded 不降级）",
    description:
      health.embedded_error ||
      "内置 pansou 起不来，而且当前是「只用内置」模式，不会回退远程实例。请按日志修复内置配置，或把运行模式改成自动 / 远程。",
  };
}

/**
 * 代理来源提示。`env` 是**真风险**，不是普通提示：内置模式本应显式直连、
 * 无视进程环境变量，一旦读到 `env` 说明嵌入补丁没生效或被上游升级冲掉，
 * 出口流量会悄悄绕道代理，所以这里用 danger 且把原因写清。
 */
export function proxySourceNotice(source?: string): ProxyNote | null {
  switch (source) {
    case "env":
      return {
        tone: "danger",
        title: "出口代理来自进程环境变量（嵌入补丁可能失效）",
        description:
          "内置 PanSou 本应忽略 HTTP(S)_PROXY / ALL_PROXY 等环境变量、由 QAS 显式决定出口；现在它读到了环境变量，说明 proxy.go 里的嵌入补丁没生效，或者被上游升级覆盖了。请重新打补丁并复跑 proxy 测试，否则内置搜索的出口流量会绕道进程环境里的代理。",
      };
    case "unknown":
      return {
        tone: "warn",
        title: "读不到出口代理来源",
        description:
          "服务端探测出口代理时出错，无法确认是直连还是走了代理；重启 QAS 后仍未恢复请检查日志。",
      };
    default:
      return null;
  }
}

/** direct/options 是正常状态，用一行字说明，不占用告警位。 */
export function proxySourceText(source?: string, proxyUrl?: string): string | null {
  switch (source) {
    case "direct":
      return "直连（已忽略环境变量）";
    case "options":
      return proxyUrl ? `由配置指定：${proxyUrl}` : "由配置指定";
    default:
      return proxyUrl ? proxyUrl : null;
  }
}

export type RemoteState = {
  tone: "ok" | "danger";
  title: string;
  description?: string;
};

export function remoteNotice(remote?: PansouHealthRemote): RemoteState | null {
  if (!remote) return null;
  if (remote.reachable === false) {
    return {
      tone: "danger",
      title: "远程 PanSou 不可达",
      description:
        remote.error || remote.message || "服务端连不上配置的 PanSou 地址。",
    };
  }
  if (remote.reachable === true) {
    const target = remote.server ?? remote.servers?.[0] ?? "";
    const latency =
      typeof remote.latency_ms === "number" ? ` · ${remote.latency_ms} ms` : "";
    return {
      tone: "ok",
      title: "远程 PanSou 可用",
      description: `${target}${latency}`.trim() || undefined,
    };
  }
  return null;
}

/**
 * 服务端 `warnings` 原样展示，但代理来源那条改用更醒目的专门告警（避免同一件事
 * 出现两条）。返回还能提示的其余条目。
 */
export function healthWarnings(health?: PansouHealth | null): string[] {
  const warnings = health?.warnings ?? [];
  if (!proxySourceNotice(health?.embedded?.proxy_source)) return warnings;
  return warnings.filter((warning) => !warning.includes("出口代理来自环境变量"));
}

/** health 里一个能渲染的字段都没有（老后端返回 `{}`）时，别显示一张空表。 */
export function isEmptyHealth(health?: PansouHealth | null): boolean {
  if (!health) return true;
  return (
    !health.mode &&
    !health.effective_mode &&
    !health.embedded &&
    !health.remote &&
    !health.message &&
    (health.warnings?.length ?? 0) === 0 &&
    health.auth_disabled === undefined
  );
}
