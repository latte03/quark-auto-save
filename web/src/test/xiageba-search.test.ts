import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getConfig } from "../lib/api/config";
import type { AppConfig, SearchResult } from "../lib/types";
import { SettingsProvider } from "../features/settings/SettingsContext";
import { SourceSection } from "../features/settings/SourceSection";
import { ResultCard } from "../features/search/ResultCard";
import {
  diskTypeOptions,
  needsSearchResolution,
  searchResultKey,
  supportsQuarkTaskActions,
} from "../features/search/model";
import {
  clearSearchResolutionCache,
  resolutionErrorMessage,
  resolveSearchHit,
} from "../features/search/useSearchResolution";

const pending: SearchResult = {
  shareurl: "",
  taskname: "新聊斋 (2026) 更新32集",
  content: "├─ S01E32 4KHDR60FPS.mp4",
  datetime: "2026-12-29 19:13:45",
  channel: "下歌吧",
  source: "下歌吧",
  disk_type: "quark",
  state: "ok",
  result_id: "txoqadfxqhkqtb2coha827mp",
  resolve_required: true,
};

function jsonResponse(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("下歌吧候选与网盘映射", () => {
  it("未解析候选用来源和内部 id 生成稳定 key", () => {
    expect(searchResultKey(pending)).toBe(
      "result:下歌吧:txoqadfxqhkqtb2coha827mp",
    );
    expect(searchResultKey({ ...pending, result_id: "another" })).not.toBe(
      searchResultKey(pending),
    );
    expect(searchResultKey({ ...pending, shareurl: "https://example.test/s/a" })).toBe(
      "url:https://example.test/s/a",
    );
  });

  it("只有空链接的延迟解析候选才需要 geturl", () => {
    expect(needsSearchResolution(pending)).toBe(true);
    expect(
      needsSearchResolution({
        ...pending,
        shareurl: "https://pan.quark.cn/s/ready",
        resolve_required: false,
      }),
    ).toBe(false);
    expect(supportsQuarkTaskActions(pending)).toBe(true);
    expect(supportsQuarkTaskActions({ ...pending, disk_type: "baidu" })).toBe(
      false,
    );
  });

  it("盘搜筛选包含移动与光鸭", () => {
    expect(diskTypeOptions).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ value: "mobile", label: "移动" }),
        expect.objectContaining({ value: "guangya", label: "光鸭" }),
      ]),
    );
  });
});

describe("下歌吧按需取链", () => {
  beforeEach(() => {
    clearSearchResolutionCache();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("并发点击只发一次请求，并把结果写入共享缓存", async () => {
    const fetchMock = vi.fn(async () =>
      jsonResponse({
        success: true,
        data: {
          shareurl: "https://pan.quark.cn/s/resolved",
          disk_type: "quark",
          source: "下歌吧",
        },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const [first, second] = await Promise.all([
      resolveSearchHit(pending),
      resolveSearchHit(pending),
    ]);
    const cached = await resolveSearchHit(pending);

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/search/resolve",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          source: "xiageba",
          result_id: pending.result_id,
          disk_type: "quark",
        }),
      }),
    );
    expect(first.shareurl).toBe("https://pan.quark.cn/s/resolved");
    expect(second.shareurl).toBe(first.shareurl);
    expect(cached.resolve_required).toBe(false);
  });

  it("429 返回可读错误且不缓存失败，恢复后可以重试", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        jsonResponse(
          { success: false, message: "请求过于频繁，请等待 180 秒" },
          429,
        ),
      )
      .mockResolvedValueOnce(
        jsonResponse({
          success: true,
          data: { shareurl: "https://pan.quark.cn/s/retry", source: "下歌吧" },
        }),
      );
    vi.stubGlobal("fetch", fetchMock);

    let error: unknown;
    try {
      await resolveSearchHit(pending);
    } catch (cause) {
      error = cause;
    }
    expect(resolutionErrorMessage(error)).toContain("180 秒");
    const retried = await resolveSearchHit(pending);
    expect(retried.shareurl).toBe("https://pan.quark.cn/s/retry");
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });
});

describe("下歌吧配置与展示", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("旧配置缺少 xiageba 时补默认关闭与官方地址", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        jsonResponse({
          success: true,
          data: {
            cookie: [],
            next_runs: [],
            push_config: {},
            plugins: {},
            magic_regex: [],
            plugin_status: {},
            webui: { username: "admin" },
            source: {
              cloudsaver: {
                enable: false,
                server: "",
                username: "",
                password: "",
                token: "",
              },
              pansou: { enable: false, server: "" },
            },
            local_download: { dir: "", concurrency: 2, min_free_gb: 5 },
            run_logs: { keep: 20 },
            task_archive: { auto_once: false },
            network: { listen_ipv6: false },
          },
        }),
      ),
    );
    const config = await getConfig();
    expect(config.source.xiageba).toEqual({
      enable: false,
      server: "https://so.liumingye.cn",
    });
  });

  it("待解析卡片显示状态，不渲染空 href", () => {
    const html = renderToStaticMarkup(createElement(ResultCard, { hit: pending }));
    expect(html).toContain("待获取链接");
    expect(html).toContain("点击操作后获取真实分享链接");
    expect(html).not.toContain('href=""');
  });

  it("设置页展示默认关闭的下歌吧卡片、限流与第三方提示", () => {
    const config: AppConfig = {
      cookie: [],
      crontab: "",
      next_runs: [],
      version: "test",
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
        pansou: { enable: false, server: "" },
      },
      local_download: { dir: "", concurrency: 2, min_free_gb: 5 },
      run_logs: { keep: 20 },
      task_archive: { auto_once: false },
      network: { listen_ipv6: false },
    };
    const html = renderToStaticMarkup(
      createElement(SettingsProvider, {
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
      }),
    );
    expect(html).toContain("下歌吧");
    expect(html).toContain("30 次/分钟");
    expect(html).toContain("15 次/分钟");
    expect(html).toContain("关键词会发送给该第三方站点");
    expect(html).toContain("任务操作仅开放夸克");
  });
});
