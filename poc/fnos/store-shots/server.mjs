// 商店截图用的假后端：把 web/dist 当作静态站点，/api/* 全部返回固定 mock。
// 不连网、不读真实配置，所有数据（任务名、路径、Cookie、账号）都是这里现造的，
// 截图里不会出现真实 IP、真实网盘内容或真实账号。
//
// 用法：node poc/fnos/store-shots/server.mjs [port]
// 端口默认 8710（= 后端默认端口，设置页那段 MCP 示例才不会露出「截图专用端口」），
// 页面地址 http://127.0.0.1:8710/#/overview
//
// 前置：web/dist 必须是最新的（`pnpm -C web build`，或跑一次 poc/fnos/build.sh）。

import { createServer } from "node:http";
import { readFile, stat } from "node:fs/promises";
import { extname, join, normalize, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const PORT = Number(process.argv[2] ?? process.env.PORT ?? 8710);
const HERE = fileURLToPath(new URL(".", import.meta.url));
const DIST = resolve(HERE, "../../../web/dist");

const WEEK = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];

function dayOffset(offset) {
  const date = new Date();
  date.setDate(date.getDate() + offset);
  return WEEK[date.getDay()];
}

function at(offsetDays, hour, minute = 0) {
  const date = new Date();
  date.setDate(date.getDate() + offsetDays);
  date.setHours(hour, minute, 0, 0);
  return date.toISOString();
}

const share = (id) => `https://pan.quark.cn/s/${id}`;

function task(overrides) {
  const base = {
    pattern: "^(.+)\\.(S\\d+E\\d+)\\..*\\.mp4$",
    replace: "{TASKNAME}/$E$",
    runweek: [1, 2, 3, 4, 5, 6, 7],
    runtime: ["08:00"],
    addition: { fnv: { enable: true }, auto_unarchive: { enable: true } },
    local_download: { enable: false },
    latest: "+0",
    next_run: "—",
    status: "waiting",
    progress: { saved: 0, expected: 0, days: [] },
    magic_id: "",
    magic_name: "",
  };
  return { ...base, ...overrides };
}

const TASKS = [
  task({
    index: 0,
    taskname: "庆余年 第二季",
    shareurl: share("6f2b9c1d4e8a"),
    savepath: "/影视/剧集/庆余年 第二季",
    pattern: "^庆余年\\.S02E(\\d+)\\..*\\.mkv$",
    replace: "{TASKNAME}/第 $1 集",
    magic_name: "标准剧集 · S02Exx",
    runweek: [1, 3, 5],
    latest: "+2",
    next_run: `${dayOffset(1)} 08:00`,
    status: "tracking",
    progress: { saved: 24, expected: 36, days: [2, 0, 2, 0, 4, 0, 0] },
  }),
  task({
    index: 1,
    taskname: "三体",
    shareurl: share("b8d1e4a72c60"),
    savepath: "/影视/剧集/三体",
    pattern: "^三体\\.S01E(\\d+)\\..*\\.mp4$",
    replace: "{TASKNAME}/$1",
    magic_name: "标准剧集 · S01Exx",
    latest: "+1",
    next_run: `${dayOffset(0)} 20:00`,
    status: "tracking",
    progress: { saved: 12, expected: 30, days: [1, 1, 0, 1, 0, 1, 1] },
  }),
  task({
    index: 2,
    taskname: "繁花",
    shareurl: share("2e9a4c7f10bd"),
    savepath: "/影视/剧集/繁花",
    pattern: "^繁花\\.S01E(\\d+)\\..*\\.mkv$",
    replace: "{TASKNAME}/$1",
    magic_name: "标准剧集 · S01Exx",
    latest: "+4",
    next_run: "—",
    status: "done",
    progress: { saved: 30, expected: 30, days: [0, 0, 0, 2, 0, 0, 2] },
  }),
  task({
    index: 3,
    taskname: "流浪地球 3",
    shareurl: share("c4f80b6a35d9"),
    savepath: "/影视/电影/流浪地球 3",
    pattern: "^流浪地球3\\..*\\.(mp4|mkv)$",
    replace: "{TASKNAME}/{EXT}",
    magic_name: "电影原盘 · 不重命名",
    runweek: [6],
    latest: "+0",
    next_run: `${dayOffset(3)} 08:00`,
    progress: { saved: 0, expected: 0, days: [] },
  }),
  task({
    index: 4,
    taskname: "你的名字",
    shareurl: share("7a3e95d10c4f"),
    savepath: "/影视/电影/你的名字",
    pattern: "^Your\\.Name\\..*\\.(mp4|mkv)$",
    replace: "{TASKNAME}/{EXT}",
    magic_name: "电影原盘 · 不重命名",
    mode: "once",
    latest: "+1",
    next_run: "—",
    status: "once_done",
    runweek: [],
    progress: { saved: 1, expected: 1, days: [] },
  }),
  task({
    index: 5,
    taskname: "蓝色星球 II",
    shareurl: share("d15c3b8e6a27"),
    savepath: "/影视/纪录片/蓝色星球 II",
    pattern: "^Blue\\.Planet\\.II\\.S01E(\\d+)\\..*\\.mp4$",
    replace: "{TASKNAME}/$1",
    magic_name: "标准剧集 · S01Exx",
    disabled: true,
    status: "paused",
    latest: "+0",
    next_run: "—",
    progress: { saved: 8, expected: 8, days: [] },
  }),
  task({
    index: 6,
    taskname: "漫长的季节",
    shareurl: share("39f6d2c08b1e"),
    savepath: "/影视/剧集/漫长的季节",
    pattern: "^漫长的季节\\.S01E(\\d+)\\..*\\.mp4$",
    replace: "{TASKNAME}/$1",
    magic_name: "标准剧集 · S01Exx",
    latest: "+0",
    next_run: `${dayOffset(4)} 08:00`,
    progress: { saved: 0, expected: 12, days: [] },
  }),
  task({
    index: 7,
    taskname: "沙丘 2",
    shareurl: share("5b27a0e4d9c8"),
    savepath: "/影视/电影/沙丘 2",
    pattern: "^沙丘2\\..*\\.(mp4|mkv)$",
    replace: "{TASKNAME}/{EXT}",
    magic_name: "电影原盘 · 不重命名",
    runweek: [5],
    latest: "+0",
    next_run: `${dayOffset(2)} 08:00`,
    progress: { saved: 0, expected: 1, days: [] },
  }),
];

const RECENT_RUNS = [
  {
    id: "run-20261213-0800",
    label: "定时运行 · 8 个任务",
    started_at: at(0, 8, 0),
    finished_at: at(0, 8, 0) /* +1.4s below */,
    done: true,
    dry: false,
    saved_total: 37,
    failed_tasks: 0,
  },
  {
    id: "run-20261212-0800",
    label: "定时运行 · 8 个任务",
    started_at: at(-1, 8, 0),
    finished_at: at(-1, 8, 0),
    done: true,
    saved_total: 5,
    failed_tasks: 0,
  },
  {
    id: "run-20261211-0800",
    label: "定时运行 · 7 个任务",
    started_at: at(-2, 8, 0),
    finished_at: at(-2, 8, 0),
    done: true,
    saved_total: 14,
    failed_tasks: 0,
  },
  {
    id: "run-20261210-2000",
    label: "手动运行 · 三体",
    started_at: at(-3, 20, 12),
    finished_at: at(-3, 20, 12),
    done: true,
    saved_total: 9,
    failed_tasks: 0,
  },
  {
    id: "run-20261209-0800",
    label: "定时运行 · 7 个任务",
    started_at: at(-4, 8, 0),
    finished_at: at(-4, 8, 0),
    done: true,
    saved_total: 3,
    failed_tasks: 0,
  },
  {
    id: "run-20261208-0800",
    label: "定时运行 · 7 个任务",
    started_at: at(-5, 8, 0),
    finished_at: at(-5, 8, 0),
    done: true,
    saved_total: 12,
    failed_tasks: 0,
  },
  {
    id: "run-20261207-0800",
    label: "定时运行 · 7 个任务",
    started_at: at(-6, 8, 0),
    finished_at: at(-6, 8, 0),
    done: true,
    saved_total: 6,
    failed_tasks: 0,
  },
];

// 每个 run 收尾 1.4 秒，让「最近运行 1.4 秒」有出处。
for (const run of RECENT_RUNS) {
  const start = new Date(run.started_at).getTime();
  run.finished_at = new Date(start + 1400).toISOString();
}

const CONFIG = {
  cookie: ["__pus=demo0000d3m0t0k3n"],
  crontab: "0 8 * * *",
  next_runs: [`每天 08:00`],
  version: "0.5.3",
  api_token: "",
  plugin_status: {},
  webui: { username: "demo" },
  push_config: { events: ["run_failed", "link_banned"] },
  plugins: {},
  magic_regex: [
    {
      id: "magic-tv",
      name: "标准剧集 · SxxExx",
      pattern: "^(?<taskname>.+?)\\.(?<season>S\\d+)(?<episode>E\\d+)\\..*\\.(?<ext>mkv|mp4)$",
      replace: "{TASKNAME}/{SXX}/{E}.{EXT}",
    },
    {
      id: "magic-movie",
      name: "电影原盘 · 不重命名",
      pattern: "^(?<taskname>.+?)\\.(?<ext>mkv|mp4|iso)$",
      replace: "{TASKNAME}/{EXT}",
    },
    {
      id: "magic-anime",
      name: "番剧 · 只保留集号",
      pattern: "^\\[(?<group>[^\\]]+)\\]\\s*(?<taskname>.+?)\\s*-\\s*(?<episode>\\d+)\\..*\\.(?<ext>mkv|mp4)$",
      replace: "{TASKNAME}/$EPISODE$",
    },
  ],
  source: {
    cloudsaver: { enable: false, server: "", username: "", password: "", token: "" },
    pansou: {
      enable: true,
      // 内置模式下这个地址不参与检索，但前端用它判断「盘搜是否可用」，留空会退回引导页。
      server: "http://pansou.lan:8888",
      servers: [],
      mode: "embedded",
      embedded: {
        cache_max_size_mb: 64,
        outbound_concurrency: 8,
        background_workers: 8,
        async_response_timeout_seconds: 8,
      },
      notices: [],
    },
  },
  local_download: { dir: "/影视/下载", concurrency: 3, min_free_gb: 10 },
  run_logs: { keep: 30 },
};

const PLUGIN_NAMES = [
  "emby",
  "plex",
  "fnv",
  "fnv_refresh_v2",
  "alist",
  "alist_strm_gen",
  "alist_strm",
  "alist_sync",
  "aria2",
  "auto_unarchive",
  "smartstrm",
];

const PANSOU_CHANNELS = [
  "tgsou",
  "pansou",
  "hunhepan",
  "qupansou",
  "pansearch",
  "tgbot",
];

const SEARCH_RESULTS = [
  {
    shareurl: share("1a4b7c9d2e35"),
    taskname: "流浪地球3 4K 杜比视界 国语中字 2026",
    content:
      "流浪地球3.The.Wandering.Earth.III.2026.2160p.WEB-DL.H265.DV.DDP5.1-OurTV.mkv｜38.2 GB",
    datetime: "2026-12-13 09:12",
    channel: "tgsou",
    source: "TG 频道",
    disk_type: "quark",
    state: "ok",
    tags: ["4K", "杜比视界", "国语中字"],
  },
  {
    shareurl: share("7d2e5f81a4c6"),
    taskname: "流浪地球3 2160p 高码率 简繁字幕",
    content: "The.Wandering.Earth.III.2026.2160p.BluRay.x265.10bit-OurTV ｜ 52.7 GB",
    datetime: "2026-12-13 08:40",
    channel: "hunhepan",
    source: "插件 · hunhepan",
    disk_type: "quark",
    state: "ok",
    tags: ["BluRay", "x265"],
  },
  {
    shareurl: share("c930b6d4e18f"),
    taskname: "流浪地球 1-3 合集 4K 收藏版",
    content: "含 流浪地球(2019) / 流浪地球2(2023) / 流浪地球3(2026)，共 3 部 156 GB",
    datetime: "2026-12-12 22:05",
    channel: "qupansou",
    source: "插件 · qupansou",
    disk_type: "quark",
    state: "ok",
    tags: ["合集", "4K", "收藏版"],
  },
  {
    shareurl: share("4f18a2b70d93"),
    taskname: "流浪地球3 1080p 内嵌中字 小体积",
    content: "流浪地球3.2026.1080p.WEB-DL.H264.AAC-OurTV.mp4 ｜ 6.4 GB",
    datetime: "2026-12-12 19:33",
    channel: "pansou",
    source: "插件 · pansou",
    disk_type: "quark",
    state: "ok",
    tags: ["1080p", "小体积"],
  },
  {
    shareurl: share("8b6d31f0c25a"),
    taskname: "流浪地球3 原盘 ISO 双碟版",
    content: "The.Wandering.Earth.III.2026.2160p.UHD.BluRay.REMUX.HDR.iso ｜ 88.1 GB",
    datetime: "2026-12-12 14:20",
    channel: "pansearch",
    source: "插件 · pansearch",
    disk_type: "quark",
    state: "ok",
    tags: ["原盘", "REMUX", "HDR"],
  },
  {
    shareurl: share("e5a7c9d02b64"),
    taskname: "流浪地球3 4K 60fps 高帧率",
    content: "The.Wandering.Earth.III.2026.2160p.60fps.WEB-DL.H265.mkv ｜ 44.6 GB",
    datetime: "2026-12-11 21:47",
    channel: "tgsou",
    source: "TG 频道",
    disk_type: "quark",
    state: "ok",
    tags: ["60fps", "4K"],
  },
];

function send(res, status, body, type = "application/json; charset=utf-8") {
  res.writeHead(status, {
    "content-type": type,
    "cache-control": "no-store",
  });
  res.end(body);
}

const ok = (res, data) => send(res, 200, JSON.stringify({ success: true, data }));
/** 返回 true：让 api() 的调用方知道这次请求已经被接住。 */
const done = (res, data) => {
  ok(res, data);
  return true;
};

function api(path, res) {
  if (path === "/api/session") {
    return done(res, { authenticated: true, username: "demo", version: "0.5.3" });
  }
  if (path === "/api/config") return done(res, CONFIG);
  if (path === "/api/tasks") {
    return done(res, {
      tasks: TASKS,
      task_plugins_default: {},
      plugin_status: Object.fromEntries(PLUGIN_NAMES.map((name) => [name, false])),
      version: "0.5.3",
      crontab: CONFIG.crontab,
      running: "",
    });
  }
  if (path === "/api/runs") return done(res, { runs: RECENT_RUNS });
  if (path === "/api/runs/latest") return done(res, RECENT_RUNS[0]);
  if (path === "/api/search") {
    return done(res, {
      keyword: "流浪地球",
      results: SEARCH_RESULTS,
      messages: [],
      verify: true,
      verify_available: true,
      filtered: 0,
      mode: "embedded",
    });
  }
  if (path === "/api/pansou/health") {
    return done(res, {
      mode: "embedded",
      effective_mode: "embedded",
      reachable: true,
      auth_disabled: true,
      warnings: [],
      embedded: {
        ready: true,
        initialized: true,
        plugin_count: 21,
        imported_count: 21,
        available_plugins: PLUGIN_NAMES,
        plugins: PLUGIN_NAMES,
        whitelist: [],
        missing: [],
        channels: PANSOU_CHANNELS,
        appdata: "/appdata/pansou",
        cache_max_mb: 64,
        proxy_source: "",
        outbound_concurrency: 8,
        background_workers: 8,
        batch_timeout_seconds: 30,
        plugin_timeout_seconds: 20,
        async_response_timeout_seconds: 8,
        auth_enabled: false,
      },
    });
  }
  if (path === "/api/quark/account") {
    return done(res, {
      ok: true,
      nickname: "QAS Demo",
      checked_at: new Date().toISOString(),
      message: "账号状态正常",
    });
  }
  if (path === "/api/local/authorized") return done(res, { paths: [] });
  if (path === "/api/sources/detect") {
    return done(res, {
      cloudsaver: { online: false },
      pansou: { online: true, server: "embedded" },
      alist: { online: false },
    });
  }
  if (path === "/api/downloads") return done(res, { jobs: [] });
  if (path === "/api/browse") {
    return done(res, { path: "/", entries: [] });
  }
  if (path === "/api/share/summary") {
    // 摘要按分享链接区分（合集 / 单片），由 readBody 分支处理后回包。
    return true;
  }
  return null;
}

/** 分享摘要 mock：合集返回子目录清单，单片返回单文件体积。 */
function summaryFor(shareurl) {
  if (shareurl.includes("c930b6d4e18f")) {
    return {
      size_distribution: {
        min: 41e9,
        max: 60e9,
        median: 50e9,
        total: 167.5e9,
      },
      size_basis: "files",
      file_count: 3,
      has_archive: false,
      archives: [],
      dirs: ["流浪地球 (2019)", "流浪地球2 (2023)", "流浪地球3 (2026)"],
      junk_files: [],
      warnings: [],
      truncated: false,
    };
  }
  return {
    size_distribution: { min: 41e9, max: 41e9, median: 41e9, total: 41e9 },
    size_basis: "files",
    file_count: 1,
    has_archive: false,
    archives: [],
    dirs: [],
    junk_files: [],
    warnings: [],
    truncated: false,
  };
}

function readBody(req) {
  return new Promise((resolveBody) => {
    let body = "";
    req.on("data", (chunk) => {
      body += chunk;
    });
    req.on("end", () => resolveBody(body));
    req.on("error", () => resolveBody(""));
  });
}

const TYPES = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".mjs": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".svg": "image/svg+xml",
  ".woff2": "font/woff2",
  ".jpg": "image/jpeg",
  ".png": "image/png",
  ".ico": "image/x-icon",
};

async function serveStatic(pathname, res) {
  const rel = normalize(decodeURIComponent(pathname)).replace(/^[\\/]+/, "");
  const target = join(DIST, rel);
  if (!target.startsWith(DIST)) return send(res, 403, "forbidden", "text/plain");
  try {
    const info = await stat(target);
    if (info.isDirectory()) throw new Error("dir");
    const body = await readFile(target);
    return send(res, 200, body, TYPES[extname(target)] ?? "application/octet-stream");
  } catch {
    // SPA：任何无扩展名的路径都回 index.html，hash 路由才不会 404。
    if (extname(rel)) return send(res, 404, "not found", "text/plain");
    const body = await readFile(join(DIST, "index.html"));
    return send(res, 200, body, TYPES[".html"]);
  }
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", `http://127.0.0.1:${PORT}`);
  const pathname = url.pathname;
  if (pathname.startsWith("/api/")) {
  if (pathname === "/api/share/summary") {
    let shareurl = "";
    try {
      shareurl = JSON.parse(await readBody(req)).shareurl ?? "";
    } catch {
      shareurl = "";
    }
    return done(res, summaryFor(shareurl));
  }
  if (pathname === "/api/rename/preview") {
    let payload = {};
    try {
      payload = JSON.parse(await readBody(req));
    } catch {
      payload = {};
    }
    const files = Array.isArray(payload.files) ? payload.files : [];
    const renamed = {
      "magic-tv": "示例任务/S01/E01.mkv",
      "magic-movie": "示例任务.mkv",
      "magic-anime": "示例任务/01.mkv",
    }[payload.magic_id] ?? "示例任务/未命名.mkv";
    return done(res, {
      pattern: payload.pattern ?? "",
      replace: payload.replace ?? "",
      files: files.map((file) => ({ file, matched: true, renamed })),
    });
  }
    if (api(pathname, res)) return;
    // 没实现的接口也回成功，页面不会因为 mock 缺接口而弹错误条。
    console.log(`[mock] 未实现 ${req.method} ${pathname}${url.search}`);
    return done(res, null);
  }
  return serveStatic(pathname, res);
});

server.listen(PORT, "127.0.0.1", () => {
  console.log(`[mock] http://127.0.0.1:${PORT}  (dist: ${DIST})`);
});
