import { describe, expect, it } from "vitest";
import { inFilter } from "../features/TasksPage";

describe("task archive filter", () => {
  it("keeps archived tasks out of the default list and other filters", () => {
    expect(inFilter("archived", "all")).toBe(false);
    expect(inFilter("tracking", "all")).toBe(true);
    expect(inFilter("archived", "tracking")).toBe(false);
    expect(inFilter("archived", "waiting")).toBe(false);
    expect(inFilter("archived", "done")).toBe(false);
    expect(inFilter("archived", "banned")).toBe(false);
    expect(inFilter("archived", "paused")).toBe(false);
  });

  it("shows only archived tasks under the archived filter", () => {
    expect(inFilter("archived", "archived")).toBe(true);
    expect(inFilter("once_done", "archived")).toBe(false);
    expect(inFilter("paused", "archived")).toBe(false);
  });
});
