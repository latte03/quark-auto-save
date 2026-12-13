import { ApiError, request } from "./client";

/**
 * `GET /api/pansou/health`（task-13 契约）。字段名后续可能微调，这里两套常见
 * 写法都收：契约的短名（ready / cache_max_mb / outbound_concurrency）与
 * `poc/pansoubridge` 的 HealthInfo 原名（initialized / cache_max_size_mb /
 * outbound_max_concurrency）。缺哪个就不显示哪个，不补造数据。
 */
export type PansouHealthEmbedded = {
  ready?: boolean;
  initialized?: boolean;
  /** 编译进二进制的全部插件（task-22 新增，21 个）。老后端可能没有。 */
  available_plugins?: string[];
  /** 本次实际生效的插件（= 白名单 ∩ available）。 */
  plugins?: string[];
  plugin_count?: number;
  imported_count?: number;
  /** 配置里的白名单；空数组＝全部启用。 */
  whitelist?: string[];
  /** 配置了但没编译进二进制。 */
  missing?: string[];
  channels?: string[];
  appdata?: string;
  cache_path?: string;
  cache_max_mb?: number;
  cache_max_size_mb?: number;
  proxy_source?: string;
  proxy_url?: string;
  outbound_concurrency?: number;
  outbound_max_concurrency?: number;
  background_workers?: number;
  background_tasks?: number;
  batch_timeout_seconds?: number;
  plugin_batch_timeout_seconds?: number;
  plugin_timeout_seconds?: number;
  async_response_timeout_seconds?: number;
  auth_enabled?: boolean;
};

export type PansouHealthRemote = {
  reachable?: boolean;
  /** 探测到的第一个实例（后端 probe 只报这一个）。 */
  server?: string;
  servers?: string[];
  message?: string;
  error?: string;
  latency_ms?: number;
  status?: number;
  upstream_status?: string;
};

export type PansouHealth = {
  mode?: string;
  /** 服务端实际选用的模式（auto 解析后的结果）。 */
  effective_mode?: string;
  reachable?: boolean;
  embedded_error?: string;
  warnings?: string[];
  message?: string;
  auth_disabled?: boolean;
  embedded?: PansouHealthEmbedded;
  remote?: PansouHealthRemote;
};

/** 后端还没落地 `/api/pansou/health` 时抛这个，界面按"未启用"降级而不是报错。 */
export class PansouHealthUnavailable extends Error {
  constructor() {
    super("服务端暂未提供内置 PanSou 状态接口");
    this.name = "PansouHealthUnavailable";
  }
}

export async function getPansouHealth(): Promise<PansouHealth> {
  try {
    return await request<PansouHealth>("/api/pansou/health");
  } catch (cause) {
    if (cause instanceof ApiError && (cause.status === 404 || cause.status === 405)) {
      throw new PansouHealthUnavailable();
    }
    throw cause;
  }
}
