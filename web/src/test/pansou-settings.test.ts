import { createElement, type ComponentProps } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { AppConfig, PansouEmbeddedConfig } from "../lib/types";
import { SettingsProvider } from "../features/settings/SettingsContext";
import { SourceSection } from "../features/settings/SourceSection";
import {
  channelsToText,
  EMBEDDED_RESTART_HINT,
  PANSOU_MODE_OPTIONS,
  parseNumberInput,
  readPansou,
  resolvePansouMode,
  textToChannels,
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
      pansou: {
        enable: true,
        server: "http://127.0.0.1:8888",
        ...overrides.pansou,
      },
    },
    local_download: { dir: "", concurrency: 2, min_free_gb: 5 },
    run_logs: { keep: 20 },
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
