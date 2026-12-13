import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { PansouHealth } from "../lib/api";
import { PansouHealthPanel } from "../features/settings/PansouHealthSection";
import {
  authLabel,
  batchTimeoutText,
  cacheMaxText,
  failedNotice,
  healthWarnings,
  isEmbeddedReady,
  isEmptyHealth,
  missingPluginsNotice,
  modeLabel,
  outboundText,
  pluginCountsText,
  pluginEnableHint,
  pluginCountText,
  pluginStats,
  proxySourceNotice,
  proxySourceText,
  remoteNotice,
  secondsText,
} from "../features/settings/pansouHealth";

function render(
  health: PansouHealth | null,
  extra: Partial<{
    loading: boolean;
    error: string;
    unavailable: boolean;
  }> = {},
): string {
  return renderToStaticMarkup(
    createElement(PansouHealthPanel, {
      health,
      loading: extra.loading ?? false,
      error: extra.error ?? "",
      unavailable: extra.unavailable ?? false,
    }),
  );
}

const readyEmbedded: PansouHealth = {
  mode: "embedded",
  effective_mode: "embedded",
  reachable: true,
  embedded: {
    initialized: true,
    plugins: ["quark4k", "quarksoo", "weibo"],
    whitelist: ["quark4k", "quarksoo", "weibo", "didiuan"],
    missing: ["didiuan"],
    cache_path: "/vol1/@appdata/qas/pansou-cache",
    cache_max_size_mb: 64,
    outbound_max_concurrency: 8,
    background_workers: 8,
    background_tasks: 32,
    plugin_batch_timeout_seconds: 20,
    plugin_timeout_seconds: 18,
    async_response_timeout_seconds: 30,
    proxy_source: "direct",
    auth_enabled: false,
  },
};

describe("health 帮助函数", () => {
  it("就绪状态两套字段名都认", () => {
    expect(isEmbeddedReady({ ready: true })).toBe(true);
    expect(isEmbeddedReady({ initialized: false })).toBe(false);
    expect(isEmbeddedReady({})).toBeUndefined();
    expect(isEmbeddedReady(undefined)).toBeUndefined();
  });

  it("插件数、缓存上限、出口并发都有兜底", () => {
    expect(pluginCountText({ plugins: ["a", "b"] })).toBe("2 个");
    expect(pluginCountText({ plugin_count: 5 })).toBe("5 个");
    expect(pluginCountText({})).toBe("未知");
    expect(cacheMaxText({ cache_max_mb: 64 })).toBe("64 MB");
    expect(cacheMaxText({ cache_max_size_mb: 32 })).toBe("32 MB");
    expect(cacheMaxText({})).toBeNull();
    expect(outboundText({ outbound_concurrency: 8 })).toBe("8");
    expect(outboundText({ outbound_max_concurrency: 16 })).toBe("16");
    expect(secondsText(undefined)).toBeNull();
    expect(secondsText(20)).toBe("20 秒");
    // 后端最终字段名（plugin_batch_timeout_seconds）与契约名都要认。
    expect(batchTimeoutText({ plugin_batch_timeout_seconds: 20 })).toBe("20 秒");
    expect(batchTimeoutText({ batch_timeout_seconds: 25 })).toBe("25 秒");
    expect(modeLabel("embedded")).toBe("内置");
    expect(modeLabel("failed")).toBe("失败");
    expect(modeLabel("nope")).toBe("未知");
  });

  it("failedNotice 只在 effective_mode=failed 时给出，且带可执行建议", () => {
    expect(failedNotice({ effective_mode: "embedded" })).toBeNull();
    expect(failedNotice({})).toBeNull();
    const failed = failedNotice({
      effective_mode: "failed",
      embedded_error: "pansoubridge: Init 失败：缓存目录不可写",
    });
    expect(failed?.tone).toBe("danger");
    expect(failed?.title).toContain("不降级");
    expect(failed?.description).toBe("pansoubridge: Init 失败：缓存目录不可写");
    // 没有 embedded_error 时给下一步建议，而不是空白红条。
    expect(failedNotice({ effective_mode: "failed" })?.description).toContain(
      "不会回退远程实例",
    );
  });

  it("自带认证：auth_enabled 与 auth_disabled 两套写法都读", () => {
    expect(authLabel({ embedded: { auth_enabled: false } })).toContain("已关闭");
    expect(authLabel({ auth_disabled: true })).toContain("已关闭");
    expect(authLabel({ embedded: { auth_enabled: true } })).toContain("未关闭");
    expect(authLabel({})).toBeNull();
  });

  it("服务端 warnings 原样展示，但 env 代理那条只保留更醒目的专门告警", () => {
    const envProxyHealth: PansouHealth = {
      embedded: { proxy_source: "env" },
      warnings: [
        "出口代理来自环境变量（内置模式默认显式直连）http://127.0.0.1:7890",
        "白名单里这些插件没有编进二进制：didiuan",
      ],
    };
    expect(healthWarnings(envProxyHealth)).toEqual([
      "白名单里这些插件没有编进二进制：didiuan",
    ]);
    // 没有 env 告警时全部保留。
    expect(healthWarnings({ warnings: ["a", "b"] })).toEqual(["a", "b"]);
    expect(healthWarnings({})).toEqual([]);
  });

  it("proxy_source=env 是危险级，direct/options 不告警", () => {
    const danger = proxySourceNotice("env");
    expect(danger?.tone).toBe("danger");
    expect(danger?.description).toContain("嵌入补丁");
    expect(proxySourceNotice("unknown")?.tone).toBe("warn");
    expect(proxySourceNotice("direct")).toBeNull();
    expect(proxySourceNotice("options")).toBeNull();
    expect(proxySourceText("direct")).toContain("直连");
    expect(proxySourceText("options", "http://127.0.0.1:7890")).toContain(
      "http://127.0.0.1:7890",
    );
  });

  it("remote 不可达给出错误原文，可达时不告警", () => {
    expect(remoteNotice(undefined)).toBeNull();
    expect(remoteNotice({ reachable: true })?.tone).toBe("ok");
    const down = remoteNotice({ reachable: false, error: "connection refused" });
    expect(down?.tone).toBe("danger");
    expect(down?.description).toBe("connection refused");
    expect(remoteNotice({ reachable: false })?.description).toContain("连不上");
  });

  it("空 health 不当作有内容", () => {
    expect(isEmptyHealth(null)).toBe(true);
    expect(isEmptyHealth({})).toBe(true);
    expect(isEmptyHealth({ mode: "auto" })).toBe(false);
  });
});

describe("内置 PanSou 状态面板", () => {
  it("内置就绪：显示就绪、插件数、缓存路径与出口并发", () => {
    const html = render(readyEmbedded);
    expect(html).toContain("内置实例就绪");
    expect(html).toContain("插件 3 个");
    expect(html).toContain("出口并发 8");
    expect(html).toContain("缓存路径");
    expect(html).toContain("/vol1/@appdata/qas/pansou-cache");
    expect(html).toContain("单次批超时");
    expect(html).toContain("20 秒");
    expect(html).toContain("didiuan");
    expect(html).toContain("后台补跑");
    expect(html).toContain("8 线程 / 32 队列");
    expect(html).toContain("自带认证");
    expect(html).toContain("已关闭");
    // 直连是正常状态，不该出现代理告警。
    expect(html).not.toContain("嵌入补丁可能失效");
    // 配置模式与实际模式一致时不重复显示。
    expect(html).not.toContain("实际 内置");
  });

  it("proxy_source=env：醒目告警，讲明补丁可能被上游升级冲掉", () => {
    const html = render({
      ...readyEmbedded,
      embedded: { ...readyEmbedded.embedded, proxy_source: "env" },
    });
    expect(html).toContain("出口代理来自进程环境变量");
    expect(html).toContain("被上游升级覆盖");
    // 用危险色（AlertStrip danger = bg-danger-soft）而不是普通提示。
    expect(html).toMatch(/class="[^"]*bg-danger-soft/);
    expect(html).not.toContain("内置实例未就绪");
  });

  it("remote 不可达：显示错误原文与危险色", () => {
    const html = render({
      mode: "remote",
      effective_mode: "remote",
      remote: {
        reachable: false,
        server: "http://10.0.0.2:8888",
        error: "connection refused",
      },
    });
    expect(html).toContain("远程 PanSou 不可达");
    expect(html).toContain("connection refused");
    expect(html).toContain("远程实例");
    expect(html).toContain("http://10.0.0.2:8888");
    expect(html).toMatch(/class="[^"]*bg-danger-soft/);
  });

  it("auto 落到内置时同时显示配置模式与实际模式", () => {
    const html = render({ ...readyEmbedded, mode: "auto", effective_mode: "embedded" });
    expect(html).toContain("模式 自动");
    expect(html).toContain("实际 内置");
  });

  it("初始化失败、服务端 warnings 与 message 都各自降级显示", () => {
    const failed = render({
      mode: "auto",
      effective_mode: "embedded",
      embedded_error: "pansoubridge: 已初始化，Init 只能生效一次",
      warnings: ["内置 pansou 尚未初始化"],
    });
    expect(failed).toContain("内置 pansou 初始化失败");
    expect(failed).toContain("Init 只能生效一次");
    expect(failed).toContain("内置 pansou 尚未初始化");

    const none = render({
      mode: "auto",
      effective_mode: "auto",
      message: "没有可用的 PanSou：到「设置 → 搜索源」启用内置",
    });
    expect(none).toContain("没有可用的 PanSou");
  });

  it("字段缺失/接口未落地/请求失败都不崩，各自降级", () => {
    // 老后端返回空对象
    expect(render({})).toContain("服务端返回了空状态");
    // 接口还没有
    expect(render(null, { unavailable: true })).toContain(
      "服务端暂未提供内置 PanSou 状态接口",
    );
    // 请求失败
    expect(render(null, { error: "网络断开" })).toContain("读取内置 PanSou 状态失败");
    expect(render(null, { error: "网络断开" })).toContain("网络断开");
    // 只有 mode
    const sparse = render({ mode: "auto" });
    expect(sparse).toContain("模式 自动");
    expect(sparse).toContain("服务端只返回了模式");
    // 正在读取
    expect(render(null, { loading: true })).toContain("正在读取");
  });

  it("effective_mode=failed：红条 + embedded_error 原文，且绝不说远程可用", () => {
    const html = render({
      mode: "embedded",
      effective_mode: "failed",
      reachable: false,
      embedded_error: "pansoubridge: Init 失败：pansou 全局配置只能初始化一次",
      embedded: {
        initialized: false,
        cache_path: "/vol1/@appdata/qas/pansou-cache",
        plugin_batch_timeout_seconds: 20,
      },
      // 极端情况：服务端顺手带了 remote 段，UI 也不该提示"远程可用 / 已是远程"。
      remote: { reachable: true, server: "http://10.0.0.2:8888" },
    });
    expect(html).toContain("内置初始化失败（mode=embedded 不降级）");
    expect(html).toContain("pansou 全局配置只能初始化一次");
    expect(html).toContain("实际 失败");
    expect(html).toMatch(/class="[^"]*bg-danger-soft/);
    expect(html).not.toContain("远程 PanSou 可用");
    expect(html).not.toContain("远程 PanSou 不可达");
    expect(html).not.toContain("远程实例");
    expect(html).not.toContain("服务端只返回了模式");
  });

  it("failed 且没有 embedded_error 时仍给出红条与下一步建议", () => {
    const html = render({ mode: "embedded", effective_mode: "failed" });
    expect(html).toContain("内置初始化失败（mode=embedded 不降级）");
    expect(html).toContain("不会回退远程实例");
    expect(html).toMatch(/class="[^"]*bg-danger-soft/);
  });
});

/* ─────────────────── 可启用 / 生效 / 未编译 计数 ─────────────────── */

/** 假装二进制里编译了 21 个插件（task-22 的 available_plugins）。 */
const AVAILABLE = Array.from({ length: 21 }, (_, index) => `plugin${index + 1}`);

describe("插件计数", () => {
  it("三档计数：可启用 / 生效 / 未编译，字段缺失就不编数字", () => {
    expect(
      pluginStats({
        available_plugins: AVAILABLE,
        plugins: ["plugin1", "plugin2"],
        missing: ["didiuan"],
      }),
    ).toEqual({ available: 21, effective: 2, missing: 1 });

    // 老后端没有 available_plugins：白名单长度当"能启用"的下界。
    expect(pluginStats({ whitelist: ["a", "b", "c"], plugins: ["a", "b"] })).toEqual({
      available: 3,
      effective: 2,
      missing: undefined,
    });
    // 白名单为空＝全部启用，不能拿 0 当"可启用 0 个"。
    expect(pluginStats({ whitelist: [], plugins: ["a"] }).available).toBeUndefined();
    expect(pluginStats({ available_plugins: [], whitelist: [] }).available).toBeUndefined();
    // 只有计数也能用。
    expect(pluginStats({ plugin_count: 9 }).effective).toBe(9);
    expect(pluginStats(undefined)).toEqual({});
    expect(pluginCountsText({})).toBeNull();
    expect(
      pluginCountsText({ available: 21, effective: 2, missing: 1 }),
    ).toBe("可启用 21 / 生效 2 / 未编译 1");
  });

  it("生效数 < 可启用数时提示可在上方勾选，相等/未知时不提示", () => {
    const hint = pluginEnableHint({ available: 21, effective: 2 });
    expect(hint).toContain("生效 2 < 可启用 21");
    expect(hint).toContain("可在上方");
    expect(hint).toContain("启用的插件");
    expect(hint).toContain("重启服务端");

    expect(pluginEnableHint({ available: 21, effective: 21 })).toBeNull();
    expect(pluginEnableHint({ available: 21 })).toBeNull();
    expect(pluginEnableHint({})).toBeNull();
  });

  it("missing 非空时讲清「配置了但没编译进来」，空列表不给告警", () => {
    const notice = missingPluginsNotice({ missing: ["didiuan", "hunhepan"] });
    expect(notice).toContain("2 个插件没编进当前二进制");
    expect(notice).toContain("didiuan");
    expect(notice).toContain("hunhepan");
    expect(missingPluginsNotice({ missing: [] })).toBeNull();
    expect(missingPluginsNotice(undefined)).toBeNull();
  });

  it("面板上显示「可启用 21 / 生效 2 / 未编译 1」与勾选提示", () => {
    const html = render({
      mode: "embedded",
      effective_mode: "embedded",
      embedded: {
        initialized: true,
        available_plugins: AVAILABLE,
        plugins: ["plugin1", "plugin2"],
        whitelist: ["plugin1", "plugin2", "didiuan"],
        missing: ["didiuan"],
        proxy_source: "direct",
      },
    });
    expect(html).toContain("可启用 21 / 生效 2 / 未编译 1");
    expect(html).toContain("可在上方");
    expect(html).toContain("启用的插件");
    // 原有的白名单 / 未注册两行照旧。
    expect(html).toContain("插件白名单");
    expect(html).toContain("未注册");
  });

  it("生效数已经等于可启用数：只显示计数，不再催去勾选", () => {
    const html = render({
      mode: "embedded",
      effective_mode: "embedded",
      embedded: {
        initialized: true,
        available_plugins: ["plugin1", "plugin2"],
        plugins: ["plugin1", "plugin2"],
        whitelist: [],
        missing: [],
        proxy_source: "direct",
      },
    });
    expect(html).toContain("可启用 2 / 生效 2 / 未编译 0");
    expect(html).not.toContain("可在上方");
  });
});
