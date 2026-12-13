import { createElement } from "react";
import { describe, expect, it } from "vitest";
import { AdvancedSection } from "../features/task-sheet/AdvancedSection";
import { draftFromTask } from "../features/task-sheet/useTaskDraft";
import { normalizeDraft } from "../features/task-sheet/payload";
import {
  needsPriorityKey,
  PRIORITY_HINT,
  PRIORITY_OPTIONS,
  priorityOf,
} from "../features/task-sheet/priority";
import {
  PriorityBadge,
  queuePriorityLevel,
} from "../features/files/PriorityBadge";
import type { Task } from "../lib/types";
import { draftTask, renderInDraft } from "./support/draft";

function renderAdvanced(overrides: Partial<Task> = {}): string {
  return renderInDraft(draftTask(overrides), createElement(AdvancedSection));
}

describe("任务面板：队列优先级", () => {
  it("三选一齐全，缺省回显「普通」", () => {
    expect(PRIORITY_OPTIONS.map((option) => option.value)).toEqual([
      "high",
      "normal",
      "low",
    ]);
    // 缺键、空串、错字都当普通（与后端 task-20 同口径）。
    expect(priorityOf(undefined)).toBe("normal");
    expect(priorityOf("")).toBe("normal");
    expect(priorityOf("URGENT")).toBe("normal");
    // 说明写清用途：追更用普通/高，批量升级用低。
    expect(PRIORITY_HINT).toContain("追更");
    expect(PRIORITY_HINT).toContain("低");
    expect(PRIORITY_HINT).toContain("避免堵住日常追更");

    // 三个选项的文案；Select 收起时只渲染当前项，所以列表按数据源断言。
    expect(PRIORITY_OPTIONS.map((option) => option.label)).toEqual([
      "高（优先出队）",
      "普通（默认）",
      "低（让位给追更）",
    ]);

    const html = renderAdvanced();
    expect(html).toContain("队列优先级");
    // 缺省（没有 priority 键）时控件回显「普通」。
    expect(html).toContain("普通（默认）");
    expect(html).toContain(PRIORITY_HINT);
  });

  it("选「低」后提交的 payload 带上 priority", () => {
    const payload = normalizeDraft(draftTask({ priority: "low" }));
    expect(payload.priority).toBe("low");
    // 不认识的值按普通处理（不写键）——后端可能给大小写不同的写法。
    expect("priority" in normalizeDraft(draftTask({ priority: "weird" as never }))).toBe(
      false,
    );
  });

  it("编辑已有任务时回填优先级", () => {
    const copy = draftFromTask(draftTask({ priority: "high" }));
    expect(copy.priority).toBe("high");
    const html = renderAdvanced({ priority: "high" });
    expect(html).toContain("高（优先出队）");
    // 低优先级也一样回显。
    expect(renderAdvanced({ priority: "low" })).toContain("低（让位给追更）");
  });

  it("「普通」不写进 Task：缺省与 normal 都被删键", () => {
    expect("priority" in normalizeDraft(draftTask())).toBe(false);
    expect("priority" in normalizeDraft(draftTask({ priority: "normal" }))).toBe(
      false,
    );
    expect(needsPriorityKey("normal")).toBe(false);
    expect(needsPriorityKey(undefined)).toBe(false);
    expect(needsPriorityKey("low")).toBe(true);
    expect(needsPriorityKey("high")).toBe(true);
  });

  it("仅下载任务也有优先级、但不显示同名重存", () => {
    const html = renderAdvanced({ download_only: true });
    expect(html).toContain("队列优先级");
    expect(html).not.toContain("同名重存");
  });
});

describe("下载队列：优先级徽标", () => {
  it("高/低各一个徽标，普通与缺失不出徽标也不崩", () => {
    expect(queuePriorityLevel("high")).toBe("high");
    expect(queuePriorityLevel("LOW")).toBe("low");
    expect(queuePriorityLevel("normal")).toBeNull();
    expect(queuePriorityLevel(undefined)).toBeNull();

    const high = renderInDraft(
      draftTask(),
      createElement(PriorityBadge, { priority: "high" }),
    );
    expect(high).toContain(">高<");
    expect(high).toContain("优先出队");

    const low = renderInDraft(
      draftTask(),
      createElement(PriorityBadge, { priority: "low" }),
    );
    expect(low).toContain(">低<");
    expect(low).toContain("让位给追更");

    // 后端没暴露 priority（task-20 还没落地）时什么都不渲染。
    expect(
      renderInDraft(draftTask(), createElement(PriorityBadge, { priority: undefined })),
    ).toBe("");
    expect(
      renderInDraft(draftTask(), createElement(PriorityBadge, { priority: "normal" })),
    ).toBe("");
  });
});
