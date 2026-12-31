import { describe, expect, it } from "vitest";
import { normalizeDraft } from "../features/task-sheet/payload";
import { draftTask } from "./support/draft";

describe("追更任务提交", () => {
  it("保留 watch、剥离派生状态并省略默认空值", () => {
    const payload = normalizeDraft(
      draftTask({
        id: "0123456789abcdef0123456789abcdef",
        watch: {
          title: "天赋",
          season: 2,
          year: "",
          auto_save: false,
          quality_pref: "auto",
          skip_units: "1-3",
        },
        watch_state: { status: "preview", planned: ["S01E04"] },
      }),
    );
    expect(payload.id).toBe("0123456789abcdef0123456789abcdef");
    expect(payload.watch).toEqual({
      title: "天赋",
      season: 2,
      skip_units: "1-3",
    });
    expect("watch_state" in payload).toBe(false);
    expect("shareurl" in payload).toBe(false);
  });
});
