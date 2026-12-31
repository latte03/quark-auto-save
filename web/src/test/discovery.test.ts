import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type {
  DiscoveryClass,
  DiscoveryFilter,
} from "../lib/api/discovery";
import { DiscoverySection } from "../features/discovery/DiscoverySection";
import { PosterCard } from "../features/discovery/PosterCard";
import {
  currentWeekday,
  defaultFiltersFor,
  preferredCategoryId,
  scoreText,
  weekdayLabel,
} from "../features/discovery/model";

const classes: DiscoveryClass[] = [
  { type_id: "movie", type_name: "选电影" },
  { type_id: "tv", type_name: "选剧集" },
];

const filters: DiscoveryFilter[] = [
  {
    key: "type",
    name: "类型",
    init: "tv",
    value: [
      { name: "综合", value: "tv" },
      { name: "国产剧", value: "tv_domestic" },
    ],
  },
];

describe("影视发现纯函数", () => {
  it("优先选择剧集分类，分类缺失时回退首项", () => {
    expect(preferredCategoryId(classes)).toBe("tv");
    expect(preferredCategoryId([classes[0]])).toBe("movie");
    expect(preferredCategoryId([])).toBe("tv");
  });

  it("按分类生成默认筛选值", () => {
    expect(defaultFiltersFor({ tv: filters }, "tv")).toEqual({ type: "tv" });
    expect(defaultFiltersFor({ tv: filters }, "movie")).toEqual({});
  });

  it("评分格式统一且隐藏缺失/无效值", () => {
    expect(scoreText(9)).toBe("9.0");
    expect(scoreText("8.7")).toBe("8.7");
    expect(scoreText(0)).toBe("");
    expect(scoreText(undefined)).toBe("");
    expect(scoreText("invalid")).toBe("");
  });

  it("周日映射为 7，星期文案稳定", () => {
    expect(currentWeekday(new Date("2026-12-31T12:00:00+08:00"))).toBe(4);
    expect(currentWeekday(new Date("2026-12-27T12:00:00+08:00"))).toBe(7);
    expect(weekdayLabel(1)).toBe("星期一");
    expect(weekdayLabel(7)).toBe("星期日");
  });
});

describe("发现区组件", () => {
  it("来源未启用时不渲染", () => {
    const html = renderToStaticMarkup(
      createElement(DiscoverySection, {
        enabled: false,
        onSearch: () => {},
      }),
    );
    expect(html).toBe("");
  });

  it("默认展示热门影视页签并保留另外两个入口", () => {
    const html = renderToStaticMarkup(
      createElement(DiscoverySection, {
        enabled: true,
        onSearch: () => {},
      }),
    );
    expect(html).toContain("影视发现");
    expect(html).toContain("资源分类");
    expect(html).toContain("热门影视");
    expect(html).toContain("番组放送");
    expect(html).toContain("数据来自下歌吧");
    expect(html).toMatch(
      /id="discovery-tab-douban"[^>]*aria-selected="true"/,
    );
    expect(html).not.toContain("资源分类暂无可搜索资源");
  });

  it("海报卡显示评分、标题、副标题与封面", () => {
    const html = renderToStaticMarkup(
      createElement(PosterCard, {
        title: "新聊斋",
        subtitle: "中国大陆 / 剧情",
        image: "/api/discovery/image?url=test",
        score: 8.6,
        onSelect: () => {},
      }),
    );
    expect(html).toContain("新聊斋");
    expect(html).toContain("中国大陆 / 剧情");
    expect(html).toContain("8.6");
    expect(html).toContain("/api/discovery/image?url=test");
  });

  it("无封面和评分时显示降级状态", () => {
    const html = renderToStaticMarkup(
      createElement(PosterCard, {
        title: "暂无封面条目",
        onSelect: () => {},
      }),
    );
    expect(html).toContain("暂无封面");
    expect(html).not.toContain("bg-black/70");
  });
});
