import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { DownloadJob, SearchResult, Task } from "../lib/types";
import { emptyTask } from "../features/task-sheet/constants";
import { draftFromSeed } from "../features/task-sheet/useTaskDraft";
import { ResultCard } from "../features/search/ResultCard";
import { SearchGuide } from "../features/search/SearchGuide";
import { SearchPage } from "../features/SearchPage";
import {
  cleanTaskName,
  filterNotices,
  filterValidResults,
  searchViewPhase,
  seedFromResult,
  shareUrlWithPassword,
} from "../features/search/model";
import {
  searchOptionsFrom,
  type SearchFilters,
} from "../features/search/useSearchPage";
import { formatEta } from "../lib/format";
import { PAGES } from "../hooks/useHashRoute";

const hit: SearchResult = {
  shareurl: "https://pan.quark.cn/s/abc123",
  taskname: "【沧元图】全 42 集 密码: 4f2a",
  content: "沧元图 4K 全集",
  datetime: "2026-12-01 12:00:00",
  channel: "tgsou",
  source: "PanSou",
  tags: ["4K", "合集"],
  disk_type: "quark",
  password: "4f2a",
  state: "ok",
};

const filters: SearchFilters = {
  cloudTypes: ["quark"],
  source: "all",
  onlyValid: true,
  refresh: false,
  channels: "",
  plugins: "",
};

describe("结果卡片", () => {
  it("摘要形态渲染徽标、来源、时间与右侧补充信息", () => {
    const html = renderToStaticMarkup(
      createElement(ResultCard, {
        hit,
        variant: "summary",
        trailing: createElement("span", null, "12 项"),
      }),
    );
    expect(html).toContain("PanSou");
    expect(html).toContain("夸克网盘");
    expect(html).toContain("链接有效");
    expect(html).toContain("tgsou");
    expect(html).toContain("2026-12-01 12:00:00");
    expect(html).toContain("12 项");
    // 摘要形态不重复标题：弹窗那边由 DialogTitle 负责。
    expect(html).not.toContain("沧元图");
  });

  it("卡片形态渲染标题、链接、提取码、标签与动作区", () => {
    const html = renderToStaticMarkup(
      createElement(ResultCard, {
        hit,
        actions: createElement("span", null, "新建任务"),
      }),
    );
    expect(html).toContain("沧元图");
    expect(html).toContain("https://pan.quark.cn/s/abc123");
    expect(html).toContain("提取码 4f2a");
    expect(html).toContain("合集");
    expect(html).toContain("新建任务");
  });

  it("缺少新字段时不渲染多余徽标，也不崩", () => {
    const bare: SearchResult = {
      shareurl: "https://pan.quark.cn/s/abc",
      taskname: "无附加信息",
      content: "",
      datetime: "",
      channel: "",
      source: "",
    };
    const html = renderToStaticMarkup(createElement(ResultCard, { hit: bare }));
    expect(html).toContain("搜索结果");
    expect(html).toContain("无附加信息");
    expect(html).not.toContain("链接有效");
    expect(html).not.toContain("提取码");
  });
});

describe("建任务预填", () => {
  it("seed 只有 shareurl 与 taskname 两个字段", () => {
    const seed = seedFromResult(hit);
    expect(Object.keys(seed).sort()).toEqual(["shareurl", "taskname"]);
    expect(seed.shareurl).toBe("https://pan.quark.cn/s/abc123?pwd=4f2a");
    expect(seed.taskname).toBe("沧元图 全 42 集");
  });

  it("预填草稿与任务页新建逐项一致：只有链接和名称不同", () => {
    const draft: Task = draftFromSeed({
      shareurl: "https://pan.quark.cn/s/abc123",
      taskname: "沧元图",
    });
    const baseline: Task = { ...structuredClone(emptyTask), magic_id: "" };
    expect(draft.shareurl).toBe("https://pan.quark.cn/s/abc123");
    expect(draft.taskname).toBe("沧元图");
    // 其余字段必须与「任务页新建」完全相同，不许预填。
    for (const key of Object.keys(baseline) as (keyof Task)[]) {
      if (key === "shareurl" || key === "taskname") continue;
      expect(draft[key]).toEqual(baseline[key]);
    }
    expect(draft.savepath).toBe("");
    expect(draft.enddate).toBeUndefined();
    expect(draft.runweek).toEqual(emptyTask.runweek);
    expect(draft.addition).toEqual({});
    expect(draft.local_download).toBeUndefined();
  });

  it("seed 为空时与今天的空表单一致", () => {
    expect(draftFromSeed(undefined, "magic-1")).toEqual({
      ...structuredClone(emptyTask),
      magic_id: "magic-1",
    });
  });

  it("链接已带 pwd 时不重复拼提取码", () => {
    expect(
      shareUrlWithPassword("https://pan.quark.cn/s/abc?pwd=zzzz", "4f2a"),
    ).toBe("https://pan.quark.cn/s/abc?pwd=zzzz");
    expect(shareUrlWithPassword("https://pan.quark.cn/s/abc", undefined)).toBe(
      "https://pan.quark.cn/s/abc",
    );
  });

  it("标题清洗去表情、网盘前缀与密码话术，并截断 64 字", () => {
    expect(cleanTaskName("【夸克网盘】🔥三体 全集 提取码: abcd")).toBe(
      "三体 全集",
    );
    expect(cleanTaskName("   ")).toBe("");
    expect(cleanTaskName("x".repeat(80))).toHaveLength(64);
  });
});

describe("搜索源缺失的引导态", () => {
  const noop = () => {};

  it("未配置搜索源时显示引导卡与设置入口", () => {
    const html = renderToStaticMarkup(
      createElement(SearchGuide, { onOpenSettings: () => {} }),
    );
    expect(html).toContain("还没有可用的搜索源");
    expect(html).toContain("去设置搜索源");
    expect(html).toContain("设置 → 搜索源");
  });

  it("整页在搜索源缺失时只渲染引导卡，不出筛选条", () => {
    const html = renderToStaticMarkup(
      createElement(SearchPage, {
        searchReady: false,
        onNewTask: noop,
        onOpenSettings: noop,
      }),
    );
    expect(html).toContain("还没有可用的搜索源");
    expect(html).not.toContain("只显示有效链接");
  });

  it("搜索源就绪时渲染筛选条，默认只勾夸克并打开「只显示有效链接」", () => {
    const html = renderToStaticMarkup(
      createElement(SearchPage, {
        searchReady: true,
        onNewTask: noop,
        onOpenSettings: noop,
      }),
    );
    expect(html).not.toContain("输入关键词开始搜索");
    expect(html).not.toContain("没有找到相关分享");
    expect(html).toMatch(/aria-pressed="true"[^<]*夸克/);
    expect(html).toMatch(/aria-pressed="true"[^<]*只显示有效链接/);
    // 未设置有效期筛选时不该显示「强制刷新」被选中。
    expect(html).toMatch(/aria-pressed="false"[^<]*强制刷新/);
  });

  it("初始态只展示发现区与重置按钮，不展示引导卡或空结果", () => {
    const html = renderToStaticMarkup(
      createElement(SearchPage, {
        searchReady: true,
        xiagebaEnabled: true,
        onNewTask: noop,
        onOpenSettings: noop,
      }),
    );
    expect(html).not.toContain("输入关键词开始搜索");
    expect(html).not.toContain("没有找到相关分享");
    expect(html).toContain("影视发现");
    expect(html).toContain("重置");
  });

  it("搜索提交后立即离开初始态，0 条结果仍停留在搜索完成态", () => {
    expect(
      searchViewPhase({
        searching: true,
        submitted: "沧元图",
        error: "",
        hits: [],
      }),
    ).toBe("searching");
    expect(
      searchViewPhase({
        searching: false,
        submitted: "沧元图",
        error: "",
        hits: [],
      }),
    ).toBe("empty");
    expect(
      searchViewPhase({
        searching: false,
        submitted: "沧元图",
        error: "",
        hits: [hit],
      }),
    ).toBe("results");
    expect(
      searchViewPhase({
        searching: false,
        submitted: "沧元图",
        error: "上游超时",
        hits: [],
      }),
    ).toBe("error");
    expect(
      searchViewPhase({
        searching: false,
        submitted: "",
        error: "",
        hits: [],
      }),
    ).toBe("idle");
  });

  it("盘搜在路由白名单里，刷新后能保持", () => {
    expect(PAGES).toContain("search");
    // 侧栏顺序：任务之后紧跟盘搜。
    expect(PAGES.indexOf("search")).toBe(PAGES.indexOf("tasks") + 1);
  });
});

describe("搜索参数与降级提示", () => {
  it("默认只带 quark 与 verify，不塞空参数", () => {
    expect(searchOptionsFrom(filters)).toEqual({
      verify: true,
      refresh: false,
      cloud_types: "quark",
    });
  });

  it("筛选变化映射到契约参数", () => {
    expect(
      searchOptionsFrom({
        ...filters,
        cloudTypes: ["quark", "aliyun"],
        source: "tg",
        refresh: true,
        channels: "tgsou",
        plugins: "pansou",
        onlyValid: false,
      }),
    ).toEqual({
      verify: false,
      refresh: true,
      cloud_types: "quark,aliyun",
      channels: "tgsou",
      plugins: "pansou",
      src: "tg",
    });
  });

  it("verify_available=false 才提示「未启用校验」，缺字段时不替服务端下结论", () => {
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: null,
        verifyAvailable: false,
        localRemoved: 0,
      }),
    ).toEqual({
      filteredText: null,
      verifyNotice: "服务端未启用链接校验，当前结果未做有效性过滤",
    });
    // 老后端没有 verify_available：不知道该不该提示，于是不提示。
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: null,
        verifyAvailable: null,
        localRemoved: 0,
      }),
    ).toEqual({ filteredText: null, verifyNotice: null });
    // 服务端会校验时也不提示。
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: 0,
        verifyAvailable: true,
        localRemoved: 0,
      }).verifyNotice,
    ).toBeNull();
  });

  it("内置模式下没有校验器时，按服务端 verify_note 原话提示", () => {
    // 后端在 mode=embedded 但没 Cookie / 内置未就绪时给的原话。
    const note =
      "没有可用的校验器（未配置夸克 Cookie，内置 pansou 也未就绪），本次结果未过滤";
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: null,
        verifyAvailable: false,
        verifyNote: note,
        localRemoved: 0,
      }),
    ).toEqual({ filteredText: null, verifyNotice: note });
  });

  it("filtered>0 显示「服务端已过滤 N 条」，本地兜底单独计数", () => {
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: 3,
        verifyAvailable: true,
        localRemoved: 0,
      }).filteredText,
    ).toBe("服务端已过滤 3 条失效链接");
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: null,
        verifyAvailable: false,
        localRemoved: 2,
      }).filteredText,
    ).toBe("已过滤 2 条失效链接");
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: 0,
        verifyAvailable: true,
        localRemoved: 0,
      }).filteredText,
    ).toBeNull();
    expect(
      filterNotices({
        onlyValid: false,
        serverFiltered: 3,
        verifyAvailable: false,
        localRemoved: 0,
      }),
    ).toEqual({ filteredText: null, verifyNotice: null });
  });

  it("服务端给了 verify_note 就用原话（例如只校验了前 N 条）", () => {
    expect(
      filterNotices({
        onlyValid: true,
        serverFiltered: 4,
        verifyAvailable: true,
        verifyNote: "只校验了前 100 条链接，其余未过滤",
        localRemoved: 0,
      }),
    ).toEqual({
      filteredText: "服务端已过滤 4 条失效链接",
      verifyNotice: "只校验了前 100 条链接，其余未过滤",
    });
    // 原话优先于默认文案，但仍受「只显示有效链接」开关约束。
    expect(
      filterNotices({
        onlyValid: false,
        serverFiltered: null,
        verifyAvailable: false,
        verifyNote: "没有可用的校验器",
        localRemoved: 0,
      }).verifyNotice,
    ).toBeNull();
  });

  it("本地兜底过滤只剔除 state=bad 的条目", () => {
    const bad: SearchResult = { ...hit, state: "bad", shareurl: "https://x/1" };
    const locked: SearchResult = { ...hit, state: "locked", shareurl: "https://x/2" };
    expect(filterValidResults([hit, bad, locked], true).kept).toHaveLength(2);
    expect(filterValidResults([hit, bad, locked], true).removedCount).toBe(1);
    expect(filterValidResults([hit, bad], false).kept).toHaveLength(2);
  });
});

describe("下载队列可观测字段", () => {
  it("ETA 口语化，缺数据时不显示", () => {
    expect(formatEta(undefined)).toBe("");
    expect(formatEta(0)).toBe("");
    expect(formatEta(45)).toBe("45 秒");
    expect(formatEta(60)).toBe("1 分");
    expect(formatEta(3599)).toBe("59 分 59 秒");
    expect(formatEta(3660)).toBe("1 小时 1 分");
  });

  it("旧后端返回的 job 不带新字段也能照常渲染所需数据", () => {
    const legacy: DownloadJob = {
      id: "j1",
      task_name: "沧元图",
      root: "/vol2/影视",
      status: "running",
      total: 3,
      done: 1,
      failed: 0,
      skipped: 0,
      bytes: 100,
      total_bytes: 300,
    };
    expect(legacy.eta_seconds).toBeUndefined();
    expect(legacy.queue_pos).toBeUndefined();
    expect(legacy.items).toBeUndefined();
  });
});
