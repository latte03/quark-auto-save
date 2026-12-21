import { describe, expect, it } from "vitest";
import { emptyTask } from "../features/task-sheet/constants";
import {
  changedPreviewRules,
  previewSignature,
} from "../features/settings/previewRules";
import {
  mergeDownloadDetails,
  sameDownloadJobs,
  sameTaskSnapshot,
} from "../lib/liveSnapshots";
import type { DownloadItem, DownloadJob, Task } from "../lib/types";

function task(overrides: Partial<Task> = {}): Task {
  return { ...structuredClone(emptyTask), taskname: "剧集", ...overrides };
}

function job(overrides: Partial<DownloadJob> = {}): DownloadJob {
  return {
    id: "job-1",
    task_name: "剧集",
    root: "/vol1/media",
    status: "running",
    total: 2,
    done: 1,
    failed: 0,
    skipped: 0,
    bytes: 100,
    total_bytes: 200,
    ...overrides,
  };
}

const item = (rel: string, state: DownloadItem["state"]): DownloadItem => ({
  rel,
  state,
});

describe("轮询快照比较", () => {
  it("tasks/pluginDefaults/pluginStatus 都相同才跳过状态替换", () => {
    const base = {
      tasks: [task()],
      pluginDefaults: { aria2: { enable: false } },
      pluginStatus: { aria2: true },
    };
    const equalCopy = structuredClone(base);
    expect(sameTaskSnapshot(base, equalCopy)).toBe(true);
    expect(
      sameTaskSnapshot(base, { ...equalCopy, tasks: [task({ taskname: "改了" })] }),
    ).toBe(false);
    expect(
      sameTaskSnapshot(base, {
        ...equalCopy,
        pluginDefaults: { aria2: { enable: true } },
      }),
    ).toBe(false);
    expect(
      sameTaskSnapshot(base, { ...equalCopy, pluginStatus: { aria2: false } }),
    ).toBe(false);
  });

  it("下载任务内容一致时视为未变化，进度/明细变化会打破相等", () => {
    const base = [job({ items: [item("a.mkv", "pending")] })];
    expect(sameDownloadJobs(base, structuredClone(base))).toBe(true);
    expect(sameDownloadJobs(base, [job({ done: 2 })])).toBe(false);
    expect(
      sameDownloadJobs(base, [
        job({ items: [item("a.mkv", "done")] }),
      ]),
    ).toBe(false);
  });

  it("合并明细时无变化返回原引用，只替换变化条目", () => {
    const a = [item("a.mkv", "pending")];
    const b = [item("b.mkv", "done")];
    const previous = { "job-1": a, "job-2": b };
    const unchanged = mergeDownloadDetails(previous, [
      job({ id: "job-1", items: structuredClone(a) }),
    ]);
    expect(unchanged).toBe(previous);

    const changedItems = [item("a.mkv", "done")];
    const merged = mergeDownloadDetails(previous, [
      job({ id: "job-1", items: changedItems }),
      job({ id: "job-2" }),
    ]);
    expect(merged).not.toBe(previous);
    expect(merged["job-1"]).toBe(changedItems);
    expect(merged["job-2"]).toBe(b);

    const addedItems = [item("c.mkv", "pending")];
    const added = mergeDownloadDetails(previous, [
      job({ id: "job-3", items: addedItems }),
    ]);
    expect(added["job-3"]).toBe(addedItems);
    expect(added["job-1"]).toBe(a);
  });
});

describe("rename 预览只重算真正变化的规则", () => {
  const rules = [
    { id: "r1", name: "规则一", pattern: "a", replace: "x" },
    { id: "r2", name: "规则二", pattern: "b", replace: "y" },
  ];
  const sample = "sample.mkv";

  it("只改一条规则表达式时只命中该规则", () => {
    const scheduled = new Map(
      rules.map((rule) => [rule.id, previewSignature(sample, rule)]),
    );
    expect(changedPreviewRules(rules, scheduled, sample)).toEqual([]);
    const edited = rules.map((rule) =>
      rule.id === "r2" ? { ...rule, pattern: "c" } : rule,
    );
    expect(changedPreviewRules(edited, scheduled, sample).map((r) => r.id)).toEqual([
      "r2",
    ]);
  });

  it("规则改名不算变化，新增规则会命中", () => {
    const scheduled = new Map(
      rules.map((rule) => [rule.id, previewSignature(sample, rule)]),
    );
    const renamed = rules.map((rule, index) =>
      index === 0 ? { ...rule, name: "新名字" } : rule,
    );
    expect(changedPreviewRules(renamed, scheduled, sample)).toEqual([]);
    const added = [...rules, { id: "r3", name: "新规则", pattern: "", replace: "" }];
    expect(changedPreviewRules(added, scheduled, sample).map((r) => r.id)).toEqual([
      "r3",
    ]);
  });

  it("样本变化时全部规则重算，修改 replace 也只命中对应规则", () => {
    const scheduled = new Map(
      rules.map((rule) => [rule.id, previewSignature(sample, rule)]),
    );
    expect(
      changedPreviewRules(rules, scheduled, "other.mkv").map((r) => r.id),
    ).toEqual(["r1", "r2"]);
    const replaced = rules.map((rule) =>
      rule.id === "r1" ? { ...rule, replace: "z" } : rule,
    );
    expect(changedPreviewRules(replaced, scheduled, sample).map((r) => r.id)).toEqual([
      "r1",
    ]);
  });
});
