import { createElement, type ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { Task } from "../lib/types";
import {
  emptyTask,
  episodesHint,
  episodesLabel,
  episodesPlaceholder,
  resaveDescription,
  resaveLabel,
  resaveWarning,
} from "../features/task-sheet/constants";
import { draftFromSeed, draftFromTask } from "../features/task-sheet/useTaskDraft";
import { normalizeDraft } from "../features/task-sheet/payload";
import {
  EpisodeFilterField,
  MatchSection,
} from "../features/task-sheet/MatchSection";
import { AdvancedSection } from "../features/task-sheet/AdvancedSection";
import {
  TaskDraftProvider,
  type TaskDraftContextValue,
} from "../features/task-sheet/TaskDraftContext";

function draft(overrides: Partial<Task> = {}): Task {
  return { ...structuredClone(emptyTask), taskname: "黑镜", ...overrides };
}

/** 用真实的 TaskDraftProvider 包住被测分组，断言控件的实际渲染结果。 */
function renderWith(task: Task, child: ReactNode): string {
  const value: TaskDraftContextValue = {
    draft: task,
    setDraft: () => {},
    update: () => {},
    updateAddition: () => {},
    magicRegex: [],
    pluginDefaults: {},
    search: {
      show: false,
      setShow: () => {},
      query: "",
      setQuery: () => {},
      hits: [],
      messages: [],
      searching: false,
      previewHit: null,
      setPreviewHit: () => {},
      resolvingKey: "",
      resolveError: "",
      openPreview: async () => {},
    },
    link: {
      state: "unknown",
      validating: false,
      validate: async () => {},
      reset: () => {},
      markOk: () => {},
    },
    searchReady: true,
    onOpenSettings: () => {},
    openPicker: () => {},
  };
  return renderToStaticMarkup(createElement(TaskDraftProvider, { value }, child));
}

/** 取出第一个匹配标签，避免对整段 HTML 做断言。 */
function firstTag(html: string, pattern: RegExp): string {
  const match = html.match(pattern);
  expect(match, `没有找到匹配 ${pattern} 的标签`).not.toBeNull();
  return match?.[0] ?? "";
}

describe("episodes 草稿与提交", () => {
  it("编辑已有任务时 episodes/resave 被原样回填，不会被清空", () => {
    const existing = draft({ episodes: "11,17,18,24-51", resave: true });
    const copy = draftFromTask(existing);
    expect(copy.episodes).toBe("11,17,18,24-51");
    expect(copy.resave).toBe(true);
    // 深拷贝：改草稿不该反向改到列表里那份任务。
    copy.episodes = "1";
    expect(existing.episodes).toBe("11,17,18,24-51");
    // 盘搜预填只带两个字段，不能凭空长出 episodes/resave。
    const seeded = draftFromSeed({ shareurl: "https://pan.quark.cn/s/x" });
    expect("episodes" in seeded).toBe(false);
    expect("resave" in seeded).toBe(false);
  });

  it("空 episodes 提交时不带这个键；有值时只去首尾空白", () => {
    for (const blank of ["", "   "]) {
      const payload = normalizeDraft(draft({ episodes: blank }));
      expect("episodes" in payload).toBe(false);
    }
    const kept = normalizeDraft(draft({ episodes: " 11, 24-51 " }));
    expect(kept.episodes).toBe("11, 24-51");
    // 前端不替服务端校验集号格式：非法写法原样交给后端报中文原因。
    const untouched = normalizeDraft(draft({ episodes: "30-10", resave: false }));
    expect(untouched.episodes).toBe("30-10");
    expect(untouched.resave).toBe(false);
    expect(untouched.taskname).toBe("黑镜");
  });

  it("已有任务里的 episodes 开着，保存时不会被 normalizeDraft 丢掉", () => {
    const payload = normalizeDraft(draft({ episodes: " 11,17 " }));
    expect(payload.episodes).toBe("11,17");
  });
});

describe("面板文案", () => {
  it("episodes 的标签、占位与说明」", () => {
    expect(episodesLabel).toBe("只处理这些集");
    expect(episodesPlaceholder).toBe("例：11,17,18,24-51");
    expect(episodesHint).toContain("留空＝全部集");
    expect(episodesHint).toContain("无集号的文件会被剔除");
    expect(episodesHint).toContain("24-51 这样的区间");
    expect(episodesHint).toContain("服务端保存时校验");
  });

  it("resave 的文案写明「先删除再重存（不可撤销）」与默认语义", () => {
    expect(resaveLabel).toBe("同名重存");
    expect(resaveDescription).toContain("先删除再重存（不可撤销）");
    expect(resaveDescription).toContain("关闭时不重存");
    expect(resaveWarning).toContain("无法恢复");
  });
});

describe("控件渲染", () => {
  it("episodes 输入框确实带着标签与占位，说明行也在", () => {
    const html = renderWith(draft(), createElement(EpisodeFilterField));
    const input = firstTag(html, /<input[^>]*>/);
    expect(input).toContain(`placeholder="${episodesPlaceholder}"`);
    expect(html).toContain(`>${episodesLabel}<`);
    expect(html).toContain("留空＝全部集");
    expect(html).toContain("无集号的文件会被剔除");
  });

  it("episodes 有值时原样回填到输入框，前端不做格式纠正", () => {
    const html = renderWith(
      draft({ episodes: "11，17" }),
      createElement(EpisodeFilterField),
    );
    const input = firstTag(html, /<input[^>]*>/);
    expect(input).toContain('value="11，17"');
  });

  it("resave 开关默认未选中，描述写清「不可撤销」", () => {
    const html = renderWith(draft(), createElement(AdvancedSection));
    const toggle = firstTag(html, /<[a-z]+[^>]*role="switch"[^>]*>/);
    expect(toggle).toContain('aria-checked="false"');
    expect(html).toContain(resaveLabel);
    expect(html).toContain("不可撤销");
  });

  it("resave 开启时开关选中并补警告", () => {
    const html = renderWith(
      draft({ resave: true }),
      createElement(AdvancedSection),
    );
    const toggle = firstTag(html, /<[a-z]+[^>]*role="switch"[^>]*>/);
    expect(toggle).toContain('aria-checked="true"');
    expect(html).toContain("无法恢复");
  });

  it("折叠的保存规则标题行会露出已启用的集号", () => {
    const collapsed = renderWith(
      draft({ episodes: "11,24-51" }),
      createElement(MatchSection, { open: false }),
    );
    expect(collapsed).toContain("仅 11,24-51");
  });
});
