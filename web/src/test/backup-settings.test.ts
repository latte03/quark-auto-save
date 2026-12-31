import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { BackupSection } from "../features/settings/BackupSection";
import { sections } from "../features/settings/constants";

describe("backup settings", () => {
  it("is reachable from the settings navigation", () => {
    const section = sections.find((item) => item.id === "backup");
    expect(section?.label).toBe("备份与恢复");
    expect(section?.description).toContain("快照");
  });

  it("renders immediate actions separately from the save bar", () => {
    const html = renderToStaticMarkup(createElement(BackupSection));
    expect(html).toContain("立即备份");
    expect(html).toContain("导出配置");
    expect(html).toContain("导入备份");
    expect(html).toContain("内部完整快照");
    expect(html).toContain("外置脱敏快照");
  });
});
