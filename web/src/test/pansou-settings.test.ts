import { createElement, type ComponentProps } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { AppConfig, PansouEmbeddedConfig } from "../lib/types";
import { SettingsProvider } from "../features/settings/SettingsContext";
import { PansouPluginsField } from "../features/settings/PansouPluginsField";
import { SourceSection } from "../features/settings/SourceSection";
import {
  channelsToText,
  EMBEDDED_RESTART_HINT,
  LAST_PLUGIN_HINT,
  PANSOU_MODE_OPTIONS,
  pansouSearchReady,
  parseNumberInput,
  pluginCatalog,
  pluginPayload,
  readPansou,
  readPluginPick,
  resolvePansouMode,
  textToChannels,
  togglePlugin,
  writePlugins,
  writePansou,
} from "../features/settings/pansouConfig";

type PansouConfig = AppConfig["source"]["pansou"];

/** 故意塞后端还没声明的键，用来验证"未知键原样透传"。 */
function withExtras<T>(base: T, extras: Record<string, unknown>): T {
  return { ...base, ...extras } as T;
}

type Overrides = {
  pansou?: Partial<PansouConfig>;
};

function configWith(overrides: Overrides = {}): AppConfig {
  return {
    cookie: [],
    crontab: "",
    next_runs: [],
    version: "0.4.5-dev",
    api_token: "",
    plugin_status: {},
    webui: { username: "admin" },
    push_config: {},
    plugins: {},
    magic_regex: [],
    source: {
      cloudsaver: {
        enable: false,
        server: "",
        username: "",
        password: "",
        token: "",
      },
      xiageba: { enable: false, server: "https://so.liumingye.cn" },
      pansou: {
        enable: true,
        server: "http://127.0.0.1:8888",
        ...overrides.pansou,
      },
    },
    local_download: { dir: "", concurrency: 2, min_free_gb: 5 },
    run_logs: { keep: 20 },
    task_archive: { auto_once: false },
    network: { listen_ipv6: false },
  };
}

function renderSource(config: AppConfig): string {
  const props: ComponentProps<typeof SettingsProvider> = {
    config,
    setConfig: () => {},
    pluginStatus: {},
    running: false,
    theme: "light",
    onThemeChange: () => {},
    onAdoptDefaults: () => {},
    onAdoptPatch: () => {},
    onSign: () => {},
    onTasksReload: () => {},
    children: createElement(SourceSection),
  };
  return renderToStaticMarkup(createElement(SettingsProvider, props));
}

describe("pansou mode 回显", () => {
  it("三档说明与后端语义一致：自动优先内置、内置不降级、远程只用远程", () => {
    const [auto, embedded, remote] = PANSOU_MODE_OPTIONS;
    expect(auto.hint).toContain("优先用内置");
    expect(auto.hint).toContain("回退到远程");
    expect(embedded.hint).toContain("只在 QAS 进程内搜");
    expect(embedded.hint).toContain("不会偷偷切到远程");
    expect(remote.hint).toContain("只用远程");
    expect(remote.hint).toContain("内置参数不参与");
    // 内置参数是 Init 时读一次的。
    expect(EMBEDDED_RESTART_HINT).toContain("第一次初始化时生效");
    expect(EMBEDDED_RESTART_HINT).toContain("重启服务端");
  });

  it("老配置没有 mode 键时显示「自动」，不认识的值也归到自动", () => {
    expect(readPansou(configWith()).mode).toBe("auto");
    expect(readPansou(configWith({ pansou: { mode: "" } })).mode).toBe("auto");
    expect(resolvePansouMode(undefined)).toBe("auto");
    expect(resolvePansouMode("weird")).toBe("auto");
    expect(resolvePansouMode("embedded")).toBe("embedded");
    expect(resolvePansouMode("remote")).toBe("remote");
  });

  it("切到远程写回 mode，切回自动删键（跟随服务端）", () => {
    const base = configWith();
    const remote = writePansou(base, { mode: "remote", embedded: {} });
    expect(remote.source.pansou.mode).toBe("remote");
    // 其它 pansou 字段不受影响。
    expect(remote.source.pansou.enable).toBe(true);
    expect(remote.source.pansou.server).toBe("http://127.0.0.1:8888");

    const back = writePansou(remote, { mode: "auto", embedded: {} });
    expect("mode" in back.source.pansou).toBe(false);
  });

  it("没认出来的 pansou 键原样透传", () => {
    const base = configWith({
      pansou: withExtras<PansouConfig>(
        { enable: true, server: "http://127.0.0.1:8888" },
        { notices: ["插件被裁剪"], future_key: "keep-me" },
      ),
    });
    const next = writePansou(base, { mode: "embedded", embedded: {} });
    const json = JSON.stringify(next.source.pansou);
    expect(json).toContain('"future_key":"keep-me"');
    expect(json).toContain('"notices":["插件被裁剪"]');
  });
});

describe("embedded 参数", () => {
  it("写入后能读回来，清空即删键（用服务端默认）", () => {
    const base = configWith();
    const written = writePansou(base, {
      mode: "embedded",
      embedded: {
        cache_max_size_mb: 256,
        outbound_concurrency: 12,
        batch_timeout_seconds: 25,
        channels: ["tgsou", " qas "],
      },
    });
    expect(readPansou(written).embedded).toEqual({
      cache_max_size_mb: 256,
      outbound_concurrency: 12,
      batch_timeout_seconds: 25,
      channels: ["tgsou", "qas"],
    });

    const cleared = writePansou(written, {
      mode: "embedded",
      embedded: { cache_max_size_mb: 256, channels: [] },
    });
    expect(readPansou(cleared).embedded).toEqual({ cache_max_size_mb: 256 });
    // 全部清空时整个 embedded 键都不留。
    const empty = writePansou(cleared, { mode: "auto", embedded: {} });
    expect("embedded" in empty.source.pansou).toBe(false);
  });

  it("embedded 里前端不渲染的键（插件白名单 / proxy_url）保存后不丢", () => {
    // 后端 defaultPanSouEmbedded() 里就有这几个键，设置页只编辑数字与频道。
    const base = configWith({
      pansou: {
        embedded: withExtras<PansouEmbeddedConfig>(
          {},
          {
            plugins: ["quark4k", "quarksoo"],
            proxy_url: "http://127.0.0.1:7890",
            cache_max_size_mb: 64,
          },
        ),
      },
    });
    const next = writePansou(base, {
      mode: "embedded",
      embedded: { cache_max_size_mb: 128, outbound_concurrency: 12 },
    });
    const json = JSON.stringify(next.source.pansou.embedded);
    expect(json).toContain('"plugins":["quark4k","quarksoo"]');
    expect(json).toContain('"proxy_url":"http://127.0.0.1:7890"');
    expect(next.source.pansou.embedded?.cache_max_size_mb).toBe(128);
    expect(next.source.pansou.embedded?.outbound_concurrency).toBe(12);
  });

  it("数字输入三态：清空 / 合法 / 打错", () => {
    expect(parseNumberInput("")).toEqual({ kind: "clear" });
    expect(parseNumberInput("   ")).toEqual({ kind: "clear" });
    expect(parseNumberInput("256")).toEqual({ kind: "value", value: 256 });
    expect(parseNumberInput("0")).toEqual({ kind: "value", value: 0 });
    expect(parseNumberInput("abc")).toEqual({ kind: "invalid" });
    expect(parseNumberInput("-3")).toEqual({ kind: "invalid" });
    expect(parseNumberInput("1.5.2")).toEqual({ kind: "invalid" });
  });

  it("频道列表在文本与数组之间来回转换", () => {
    expect(channelsToText(undefined)).toBe("");
    expect(channelsToText(["a", "b"])).toBe("a, b");
    expect(textToChannels(" a , b ,, ")).toEqual(["a", "b"]);
    expect(textToChannels("")).toEqual([]);
  });
});

describe("搜索源区块渲染", () => {
  it("缺 mode 的老配置：模式显示自动、内置参数可见且留空", () => {
    const html = renderSource(configWith());
    expect(html).toContain("自动（优先内置）");
    expect(html).toContain("内置参数");
    expect(html).toContain("缓存上限 (MB)");
    expect(html).toContain('placeholder="默认"');
    // 参数只在第一次初始化时生效，界面上必须写出来。
    expect(html).toContain("只在第一次初始化时生效");
  });

  it("内置模式回显已保存的参数值", () => {
    const html = renderSource(
      configWith({
        pansou: {
          mode: "embedded",
          embedded: { cache_max_size_mb: 256, outbound_concurrency: 12 },
        },
      }),
    );
    expect(html).toContain("内置（只用内置）");
    expect(html).toContain("不会偷偷切到远程");
    expect(html).toMatch(/<input[^>]*value="256"/);
    expect(html).toMatch(/<input[^>]*value="12"/);
  });

  it("远程模式显示 servers 实例列表，不再显示内置参数", () => {
    const html = renderSource(
      configWith({
        pansou: {
          mode: "remote",
          servers: ["http://10.0.0.2:8888", "http://10.0.0.3:8888"],
        },
      }),
    );
    expect(html).toContain("远程（只用远程）");
    expect(html).toContain("远程实例");
    expect(html).toContain("http://10.0.0.3:8888");
    expect(html).toContain("只用这些远程实例");
    // 远程档不该渲染内置参数输入框（模式说明里提到"内置参数不参与"是正常的）。
    expect(html).not.toContain("缓存上限 (MB)");
    expect(html).not.toContain("留空＝用服务端默认档");
  });
});

/* ───────────────────── 启用的插件（白名单）勾选 ───────────────────── */

/** 假装二进制里编译了 5 个插件。 */
const CATALOG = ["quark4k", "quarksoo", "weibo", "didiuan", "hunhepan"];

function renderPlugins(
  props: ComponentProps<typeof PansouPluginsField>,
): string {
  return renderToStaticMarkup(createElement(PansouPluginsField, props));
}

function countMatches(html: string, pattern: RegExp): number {
  return (html.match(pattern) ?? []).length;
}

describe("启用的插件：勾选语义", () => {
  it("白名单为空（缺键或 []）＝全部启用，所以默认全选且跟随默认", () => {
    for (const configured of [undefined, [] as string[]]) {
      const pick = readPluginPick(CATALOG, configured);
      expect(pick.selected).toEqual(CATALOG);
      expect(pick.followingDefault).toBe(true);
      expect(pick.unchecked).toBe(0);
      expect(pick.preserved).toEqual([]);
    }

    const html = renderPlugins({
      catalog: { names: CATALOG, source: "available", complete: true },
      configured: undefined,
      onCommit: () => {},
    });
    // 5 个复选框全部勾上。
    expect(countMatches(html, /data-plugin="/g)).toBe(CATALOG.length);
    expect(countMatches(html, /data-state="on"/g)).toBe(CATALOG.length);
    expect(html).toContain("已选 5 / 5");
    expect(html).toContain("跟随默认");
    expect(html).toContain("启用的插件");
  });

  it("取消一个：payload 是剩下的勾选集合，写进 embedded.plugins", () => {
    const toggle = togglePlugin(CATALOG, undefined, "weibo");
    expect(toggle).toEqual({
      kind: "update",
      plugins: ["quark4k", "quarksoo", "didiuan", "hunhepan"],
    });

    // 落到配置上：mode 不变，数字等其它参数也不丢。
    const base = configWith({
      pansou: {
        mode: "embedded",
        embedded: { cache_max_size_mb: 64, channels: ["tg"] },
      },
    });
    const committed =
      toggle.kind === "update" ? writePlugins(base, toggle.plugins) : base;
    expect(readPansou(committed).embedded.plugins).toEqual([
      "quark4k",
      "quarksoo",
      "didiuan",
      "hunhepan",
    ]);
    expect(readPansou(committed).embedded.cache_max_size_mb).toBe(64);
    expect(readPansou(committed).embedded.channels).toEqual(["tg"]);
    expect(readPansou(committed).mode).toBe("embedded");

    // 已有白名单时只勾白名单里的：取消 weibo 后剩 quark4k。
    expect(togglePlugin(CATALOG, ["quark4k", "weibo"], "weibo")).toEqual({
      kind: "update",
      plugins: ["quark4k"],
    });
  });

  it("全部重新勾上＝删键（跟随默认），不是写全量数组", () => {
    const almost = CATALOG.filter((name) => name !== "quark4k");
    const toggle = togglePlugin(CATALOG, almost, "quark4k");
    expect(toggle).toEqual({ kind: "update", plugins: undefined });

    const base = configWith({
      pansou: { mode: "embedded", embedded: { plugins: [...almost] } },
    });
    const committed = writePlugins(base, undefined);
    expect("embedded" in committed.source.pansou).toBe(false);
    // 别的 embedded 参数在时，只删 plugins 这一个键。
    const withCache = writePlugins(
      configWith({
        pansou: {
          mode: "embedded",
          embedded: { cache_max_size_mb: 64, plugins: [...almost] },
        },
      }),
      undefined,
    );
    expect(readPansou(withCache).embedded).toEqual({ cache_max_size_mb: 64 });
    // 显式写 [] 与删键等价（服务端按"全部启用"处理）。
    expect(readPansou(writePlugins(base, [])).embedded.plugins).toBeUndefined();
  });

  it("最后一个不许取消：拒绝改动并给出原因，界面把那个勾选框锁住", () => {
    expect(togglePlugin(CATALOG, ["quark4k"], "quark4k")).toEqual({
      kind: "hold",
      reason: "last",
    });
    // 只剩一个候选时同理：取消它就是"一个都不启用"。
    expect(togglePlugin(["quark4k"], undefined, "quark4k")).toEqual({
      kind: "hold",
      reason: "last",
    });
    // 清单里没有的名字不写进配置。
    expect(togglePlugin(CATALOG, undefined, "not-compiled")).toEqual({
      kind: "hold",
      reason: "unknown",
    });

    const html = renderPlugins({
      catalog: { names: ["quark4k"], source: "available", complete: true },
      configured: ["quark4k"],
      onCommit: () => {},
    });
    expect(html).toMatch(/<input[^>]*data-plugin="quark4k"[^>]*disabled/);
    expect(html).toContain(LAST_PLUGIN_HINT);
    expect(html).toContain("至少启用一个插件");
  });

  it("选一部分时保留配置里未编译的名字，别把用户配过的东西洗掉", () => {
    const pick = readPluginPick(CATALOG, ["quark4k", "weibo", "legacy"]);
    expect(pick.selected).toEqual(["quark4k", "weibo"]);
    expect(pick.preserved).toEqual(["legacy"]);
    expect(pluginPayload(CATALOG, pick.selected, pick.preserved)).toEqual([
      "quark4k",
      "weibo",
      "legacy",
    ]);
    // 全勾就回到"跟随默认"：删键。
    expect(pluginPayload(CATALOG, CATALOG, [])).toBeUndefined();
  });
});

describe("启用的插件：清单来源与降级", () => {
  it("优先用 available_plugins（完整清单），其次白名单、生效列表、本地配置", () => {
    const available = pluginCatalog({
      available_plugins: [...CATALOG, "pan123"],
      whitelist: ["quark4k"],
      plugins: ["quark4k"],
    });
    expect(available.source).toBe("available");
    expect(available.complete).toBe(true);
    expect(available.names).toEqual([...CATALOG, "pan123"]);

    expect(pluginCatalog({ whitelist: ["a", "b"] })).toEqual({
      names: ["a", "b"],
      source: "whitelist",
      complete: false,
    });
    expect(pluginCatalog({ plugins: ["a"] }).source).toBe("plugins");
    // health 整个读不到：退到本地已保存的白名单，能显示就显示。
    expect(pluginCatalog(null, ["a", "b"])).toEqual({
      names: ["a", "b"],
      source: "config",
      complete: false,
    });
    // 什么都没有：不炸，交给界面写"读不到清单"。
    expect(pluginCatalog(null, undefined)).toEqual({
      names: [],
      source: "none",
      complete: false,
    });
  });

  it("health 不可用：勾选区降级成一句提示，不报错也不渲染复选框", () => {
    const html = renderPlugins({
      catalog: pluginCatalog(null, undefined),
      configured: undefined,
      onCommit: () => {},
    });
    expect(html).toContain("启用的插件");
    expect(html).toContain("读不到插件清单");
    expect(html).not.toContain('type="checkbox"');

    // 只有本地白名单时：能渲染勾选项，并说明清单可能不全。
    const partial = renderPlugins({
      catalog: pluginCatalog(null, ["quark4k", "quarksoo"]),
      configured: ["quark4k", "quarksoo"],
      onCommit: () => {},
    });
    expect(countMatches(partial, /data-state="on"/g)).toBe(2);
    expect(partial).toContain("可能不完整");
    expect(partial).toContain("已选 2 / 2");
  });

  it("missing 非空：warn 提示配置了但没编译进来", () => {
    const html = renderPlugins({
      catalog: { names: CATALOG, source: "available", complete: true },
      configured: [...CATALOG, "didiuan"],
      missing: ["didiuan"],
      onCommit: () => {},
    });
    expect(html).toContain("有插件没编进当前二进制");
    expect(html).toContain("didiuan");
    expect(html).toContain("没编进当前二进制");
    // 用 warn 色，而不是普通灰字。
    expect(html).toMatch(/class="[^"]*bg-warn-soft/);

    // 没有 missing 时不出现这条告警。
    const clean = renderPlugins({
      catalog: { names: CATALOG, source: "available", complete: true },
      configured: undefined,
      missing: [],
      onCommit: () => {},
    });
    expect(clean).not.toContain("有插件没编进当前二进制");
  });

  it("搜索源里真的挂了这块，并复用「改完需重启」提示", () => {
    const html = renderSource(
      configWith({
        pansou: { embedded: { plugins: ["quark4k", "quarksoo"] } },
      }),
    );
    expect(html).toContain("启用的插件");
    expect(html).toContain("已选 2 / 2");
    // 服务端状态读不到时清单来自本地白名单。
    expect(html).toContain("清单用的是已保存的白名单");
    // 已有的重启提示还在（参数块里那条）。
    expect(html).toContain("只在第一次初始化时生效");
  });
});

describe("pansouSearchReady", () => {
  it("内置/自动模式只看开关，server 留空也算就绪", () => {
    expect(pansouSearchReady(configWith({ pansou: { enable: false } }).source.pansou)).toBe(false);
    expect(
      pansouSearchReady(configWith({ pansou: { mode: "embedded", server: "" } }).source.pansou),
    ).toBe(true);
    expect(
      pansouSearchReady(configWith({ pansou: { mode: "", server: "" } }).source.pansou),
    ).toBe(true);
    expect(pansouSearchReady(configWith().source.pansou)).toBe(true);
  });

  it("远程模式必须有远程实例地址", () => {
    expect(
      pansouSearchReady(configWith({ pansou: { mode: "remote", server: "" } }).source.pansou),
    ).toBe(false);
    expect(
      pansouSearchReady(
        configWith({ pansou: { mode: "remote", server: "   " } }).source.pansou,
      ),
    ).toBe(false);
    expect(
      pansouSearchReady(configWith({ pansou: { mode: "remote" } }).source.pansou),
    ).toBe(true);
    expect(
      pansouSearchReady(
        configWith({
          pansou: { mode: "remote", server: "", servers: ["http://127.0.0.1:8888"] },
        }).source.pansou,
      ),
    ).toBe(true);
  });
});
