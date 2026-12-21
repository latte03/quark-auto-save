import { describe, expect, it } from "vitest";
import { MAX_LOG_LINES, RunLogBuffer, toLogLines } from "../lib/runLogBuffer";

describe("RunLogBuffer", () => {
  it("keeps pushed lines pending until flush, then publishes them with increasing ids", () => {
    const buffer = new RunLogBuffer();
    buffer.push("first");
    buffer.push("second");

    expect(buffer.snapshot()).toEqual([]);
    expect(buffer.flush()).toEqual([
      { id: 1, text: "first" },
      { id: 2, text: "second" },
    ]);
    expect(buffer.flush()).toBeNull();
  });

  it("caps the published snapshot at MAX_LOG_LINES, dropping oldest and keeping surviving ids", () => {
    const buffer = new RunLogBuffer();
    buffer.replace(
      Array.from({ length: MAX_LOG_LINES - 2 }, (_, index) => `old-${index}`),
    );
    buffer.push("a");
    buffer.push("b");
    buffer.push("c");

    const flushed = buffer.flush();
    expect(flushed).not.toBeNull();
    expect(flushed).toHaveLength(MAX_LOG_LINES);
    // 旧行 id 1 被淘汰，其余旧行 id 不变。
    expect(flushed?.[0]).toEqual({ id: 2, text: "old-1" });
    expect(flushed?.at(-1)).toEqual({
      id: MAX_LOG_LINES + 1,
      text: "c",
    });

    buffer.push("d");
    const next = buffer.flush();
    expect(next).toHaveLength(MAX_LOG_LINES);
    // 再淘汰一行后，原来就在 DOM 里的行（id 3 起）id 仍然稳定。
    expect(next?.[0]).toEqual({ id: 3, text: "old-2" });
    expect(next?.[0]).not.toBe(flushed?.[0]);
    expect(next?.at(-1)).toEqual({ id: MAX_LOG_LINES + 2, text: "d" });
    // 上一份快照不能被后续 flush 改写（React state 依赖不可变更新）。
    expect(flushed?.[0]?.text).toBe("old-1");
  });

  it("keeps only the latest MAX lines in pending while dialog stays closed", () => {
    const buffer = new RunLogBuffer();
    for (let index = 0; index <= MAX_LOG_LINES + 4; index += 1) {
      buffer.push(`line-${index}`);
    }

    const flushed = buffer.flush();
    expect(flushed).toHaveLength(MAX_LOG_LINES);
    expect(flushed?.[0]).toEqual({ id: 6, text: "line-5" });
    expect(flushed?.at(-1)).toEqual({
      id: MAX_LOG_LINES + 5,
      text: `line-${MAX_LOG_LINES + 4}`,
    });
  });

  it("reset clears snapshot and pending and restarts ids for a new run", () => {
    const buffer = new RunLogBuffer();
    buffer.push("old");
    buffer.flush();
    buffer.push("pending");

    buffer.reset();
    expect(buffer.snapshot()).toEqual([]);
    expect(buffer.flush()).toBeNull();

    buffer.push("fresh");
    expect(buffer.flush()).toEqual([{ id: 1, text: "fresh" }]);
  });

  it("replace drops stale pending lines, renumbers and keeps persisted history untrimmed", () => {
    const buffer = new RunLogBuffer();
    buffer.push("stale");

    buffer.replace(["a", "b"]);
    expect(buffer.snapshot()).toEqual([
      { id: 1, text: "a" },
      { id: 2, text: "b" },
    ]);
    expect(buffer.flush()).toBeNull();

    buffer.push("c");
    expect(buffer.flush()?.at(-1)).toEqual({ id: 3, text: "c" });

    // 已结束运行的历史日志原本就是全量展示，2,000 行上限只针对实时 SSE。
    const total = MAX_LOG_LINES + 3;
    buffer.replace(
      Array.from({ length: total }, (_, index) => `line-${index}`),
    );
    const loaded = buffer.snapshot();
    expect(loaded).toHaveLength(total);
    expect(loaded[0]).toEqual({ id: 1, text: "line-0" });
    expect(loaded.at(-1)).toEqual({ id: total, text: `line-${total - 1}` });
  });

  it("numbers standalone text lines sequentially", () => {
    expect(toLogLines(["x", "y"], 5)).toEqual([
      { id: 5, text: "x" },
      { id: 6, text: "y" },
    ]);
  });
});
