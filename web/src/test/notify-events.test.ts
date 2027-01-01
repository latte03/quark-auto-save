import { describe, expect, it } from "vitest";
import {
  applyEvents,
  applyDigestInterval,
  canUncheckEvent,
  channelEntries,
  DIGEST_INTERVAL_KEY,
  EVENTS_KEY,
  nextEventsValue,
  NOTIFY_EVENTS,
  selectedEvents,
  selectedDigestInterval,
  type PushConfig,
} from "../features/settings/notifyEvents";

const ALL = NOTIFY_EVENTS.map((event) => event.value);

/** 一份"已经有渠道、还没写过 events"的老配置。 */
const basePush: PushConfig = {
  BARK_PUSH: "https://api.day.app/xxx",
  TG_RUN_NOTIFY: true,
};

describe("push_config.events", () => {
  it("事件名与后端 EventNames() 同名同序", () => {
    expect(ALL).toEqual([
      "download_done",
      "download_failed",
      "disk_low",
      "task_failed",
    ]);
  });

  it("默认全选：缺键、空数组、空字符串、只写未知名都按全开回显", () => {
    expect(selectedEvents(undefined)).toEqual(ALL);
    expect(selectedEvents([])).toEqual(ALL);
    expect(selectedEvents("")).toEqual(ALL);
    expect(selectedEvents(["not_an_event"])).toEqual(ALL);
    expect(selectedEvents(["download_failed"])).toEqual(["download_failed"]);
  });

  it("取消一项后的 payload：只列剩余事件，渠道原样保留", () => {
    const next = applyEvents(
      basePush,
      ALL.filter((key) => key !== "download_failed"),
    );
    expect(next[EVENTS_KEY]).toEqual(["download_done", "disk_low", "task_failed"]);
    expect(next.BARK_PUSH).toBe("https://api.day.app/xxx");
    expect(next.TG_RUN_NOTIFY).toBe(true);
    expect(Object.keys(next).sort()).toEqual(
      ["BARK_PUSH", "TG_RUN_NOTIFY", "events"].sort(),
    );
    // 渠道不能被 events 连累：除了新增的 events，其余键值一字不改。
    expect(channelEntries(next)).toEqual(channelEntries(basePush));
  });

  it("只留一项时 payload 就一个事件", () => {
    const next = applyEvents(basePush, ["task_failed"]);
    expect(next[EVENTS_KEY]).toEqual(["task_failed"]);
    expect(selectedEvents(next[EVENTS_KEY])).toEqual(["task_failed"]);
  });

  it("重载配置后回显正确：数组按后端顺序、逗号字符串也认", () => {
    const reloaded: PushConfig = {
      ...basePush,
      events: ["task_failed", "download_done"],
    };
    expect(selectedEvents(reloaded[EVENTS_KEY])).toEqual([
      "download_done",
      "task_failed",
    ]);
    expect(selectedEvents("disk_low, task_failed")).toEqual([
      "disk_low",
      "task_failed",
    ]);
    // 老配置（没写过 events）回显成全选。
    expect(selectedEvents(basePush[EVENTS_KEY])).toEqual(ALL);
  });

  it("全选时省略 events 键（跟随默认），而不是写死四个名字", () => {
    const partial = applyEvents(basePush, ["task_failed"]);
    const back = applyEvents(partial, ALL);
    expect(EVENTS_KEY in back).toBe(false);
    expect(nextEventsValue(ALL, ["task_failed"])).toBeUndefined();
    // 从没写过 events 的配置保持原样。
    expect(EVENTS_KEY in applyEvents(basePush, ALL)).toBe(false);
  });

  it("events 不是渠道：渠道列表里不会出现它", () => {
    const keys = channelEntries({
      ...basePush,
      events: ["task_failed"],
      [DIGEST_INTERVAL_KEY]: "30",
    }).map(([key]) => key);
    expect(keys).toEqual(["BARK_PUSH", "TG_RUN_NOTIFY"]);
    expect(keys).not.toContain(EVENTS_KEY);
    expect(keys).not.toContain(DIGEST_INTERVAL_KEY);
  });

  it("成功摘要默认 10 分钟，选默认值不写死配置，关闭时显式写 0", () => {
    expect(selectedDigestInterval(undefined)).toBe("10");
    expect(selectedDigestInterval("bad")).toBe("10");
    expect(applyDigestInterval(basePush, "10")).toEqual(basePush);
    expect(applyDigestInterval(basePush, "30")[DIGEST_INTERVAL_KEY]).toBe(
      "30",
    );
    expect(applyDigestInterval({ ...basePush, SUCCESS_DIGEST_MINUTES: "30" }, "0")[
      DIGEST_INTERVAL_KEY
    ]).toBe("0");
  });

  it("配置里的未知事件名保存时原样带回，不会被前端吞掉", () => {
    expect(nextEventsValue(["download_done"], ["download_done", "future_event"])).toEqual(
      ["download_done", "future_event"],
    );
  });

  it("最后一项不能取消：空名单在服务端等于全开", () => {
    expect(canUncheckEvent(ALL, "download_done")).toBe(true);
    expect(canUncheckEvent(["task_failed"], "task_failed")).toBe(false);
    // 未勾选的项照常可以勾上。
    expect(canUncheckEvent(["task_failed"], "disk_low")).toBe(true);
  });
});
