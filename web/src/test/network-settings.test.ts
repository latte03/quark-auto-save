import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { AccessSection } from "../features/settings/AccessSection";
import { SettingsProvider } from "../features/settings/SettingsContext";
import type { AppConfig } from "../lib/types";

function configWithIPv6(listenIPv6: boolean): AppConfig {
  return {
    cookie: [],
    crontab: "",
    next_runs: [],
    version: "0.5.8-dev",
    api_token: "test-token",
    plugin_status: {},
    webui: { username: "admin" },
    push_config: {},
    plugins: {},
    magic_regex: [],
    source: {
      cloudsaver: {
        enable: false,
        server: "",
        username: "",
        password: "",
        token: "",
      },
      xiageba: { enable: false, server: "https://so.liumingye.cn" },
      pansou: { enable: false, server: "" },
    },
    local_download: { dir: "", concurrency: 2, min_free_gb: 5 },
    run_logs: { keep: 20 },
    task_archive: { auto_once: false },
    network: { listen_ipv6: listenIPv6 },
  };
}

function renderAccess(listenIPv6: boolean): string {
  return renderToStaticMarkup(
    createElement(SettingsProvider, {
      config: configWithIPv6(listenIPv6),
      setConfig: () => {},
      pluginStatus: {},
      running: false,
      theme: "light",
      onThemeChange: () => {},
      onAdoptDefaults: () => {},
      onAdoptPatch: () => {},
      onSign: () => {},
      onTasksReload: () => {},
      children: createElement(AccessSection),
    }),
  );
}

describe("IPv6 监听设置的安全提示", () => {
  it("默认关闭时展示开关、默认仅 IPv4 的说明与公网暴露风险", () => {
    const html = renderAccess(false);
    expect(html).toContain("IPv6 双栈监听（高风险，默认关闭）");
    expect(html).toContain("默认关闭时只监听 IPv4，不会在 IPv6 上开放 8710");
    expect(html).toContain("公网 IPv6");
    expect(html).toContain("没有 IP 白名单");
    expect(html).not.toContain("已选择开启 IPv6 双栈监听");
  });

  it("手动开启后显示高风险警示并提示重启生效", () => {
    const html = renderAccess(true);
    expect(html).toContain("已选择开启 IPv6 双栈监听（保存并重启后生效）");
    expect(html).toContain("8710 端口可能直接暴露到公网 IPv6");
  });
});
