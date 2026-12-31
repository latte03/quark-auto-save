import type { LinkState, SearchResult, TaskSeed } from "../../lib/types";

/** 网盘类型 → 中文名；未知类型原样展示，不要丢掉结果。 */
export const diskTypeLabels: Record<string, string> = {
  quark: "夸克网盘",
  aliyun: "阿里云盘",
  baidu: "百度网盘",
  uc: "UC 网盘",
  xunlei: "迅雷网盘",
  "123": "123 网盘",
  tianyi: "天翼云盘",
  "115": "115 网盘",
  mobile: "移动云盘",
  guangya: "光鸭云盘",
};

/** 盘搜页的网盘类型筛选项，默认只勾 `quark`。 */
export const diskTypeOptions: { value: string; label: string }[] = [
  { value: "quark", label: "夸克" },
  { value: "aliyun", label: "阿里" },
  { value: "uc", label: "UC" },
  { value: "baidu", label: "百度" },
  { value: "123", label: "123" },
  { value: "xunlei", label: "迅雷" },
  { value: "tianyi", label: "天翼" },
  { value: "115", label: "115" },
  { value: "mobile", label: "移动" },
  { value: "guangya", label: "光鸭" },
];

const stateLabels: Record<LinkState, string> = {
  ok: "链接有效",
  bad: "链接失效",
  locked: "需要提取码",
  unsupported: "不支持校验",
  uncertain: "待确认",
};

const stateTones: Record<LinkState, BadgeTone> = {
  ok: "ok",
  bad: "danger",
  locked: "warn",
  unsupported: "neutral",
  uncertain: "neutral",
};

export type BadgeTone = "neutral" | "info" | "ok" | "warn" | "danger";

export type ResultBadge = { key: string; label: string; tone: BadgeTone };

export type SearchViewPhase =
  | "idle"
  | "searching"
  | "error"
  | "empty"
  | "results";

/**
 * 盘搜页只由一套阶段驱动内容显隐：提交搜索后立即离开 idle，因此发现区
 * 不需要等请求返回；请求成功但 0 条则进入 empty，而不是退回初始态。
 */
export function searchViewPhase(input: {
  searching: boolean;
  submitted: string;
  error: string;
  hits: unknown[];
}): SearchViewPhase {
  if (input.searching) return "searching";
  if (!input.submitted.trim()) return "idle";
  if (input.error) return "error";
  if (input.hits.length === 0) return "empty";
  return "results";
}

export function diskTypeLabel(diskType?: string): string {
  if (!diskType) return "";
  return diskTypeLabels[diskType] ?? diskType;
}

export function searchResultKey(hit: SearchResult): string {
  const shareurl = hit.shareurl?.trim();
  if (shareurl) return `url:${shareurl}`;
  const resultID = hit.result_id?.trim();
  if (resultID) return `result:${hit.source?.trim() || "unknown"}:${resultID}`;
  return `fallback:${hit.source?.trim() || "unknown"}:${hit.taskname}:${hit.datetime}`;
}

export function needsSearchResolution(hit: SearchResult): boolean {
  return Boolean(
    hit.resolve_required && hit.result_id?.trim() && !hit.shareurl?.trim(),
  );
}

export function supportsQuarkTaskActions(hit: SearchResult): boolean {
  return !hit.disk_type || hit.disk_type === "quark";
}

export function stateLabel(state?: LinkState): string {
  return state ? (stateLabels[state] ?? state) : "";
}

/** 结果卡片上的徽标集合：来源、盘类型、校验状态，缺字段就少一个。 */
export function resultBadges(hit: SearchResult): ResultBadge[] {
  const badges: ResultBadge[] = [
    { key: "source", label: hit.source?.trim() || "搜索结果", tone: "info" },
  ];
  const disk = diskTypeLabel(hit.disk_type);
  if (disk) badges.push({ key: "disk", label: disk, tone: "neutral" });
  if (hit.state) {
    badges.push({
      key: "state",
      label: stateLabel(hit.state),
      tone: stateTones[hit.state] ?? "neutral",
    });
  }
  if (needsSearchResolution(hit)) {
    badges.push({ key: "resolve", label: "待获取链接", tone: "warn" });
  }
  return badges;
}

/** 服务端判定的失效链接；没有 `state` 就无从判断，不当作失效。 */
export function isInvalidLink(hit: SearchResult): boolean {
  return hit.state === "bad";
}

/**
 * `只显示有效链接` 的兜底：服务端还没做校验时（没有 `state` 字段）这里是空集，
 * 有 `state` 就先在本地把失效项剔掉，保证开关打开后失效项一定不出现。
 */
export function filterValidResults(
  results: SearchResult[],
  onlyValid: boolean,
): { kept: SearchResult[]; removedCount: number } {
  if (!onlyValid) return { kept: results, removedCount: 0 };
  const kept = results.filter((hit) => !isInvalidLink(hit));
  return { kept, removedCount: results.length - kept.length };
}

/**
 * 过滤提示两行：一行说"被丢掉了多少条"，一行说"这个服务端到底会不会校验"。
 * 两者都必须由响应驱动（`filtered` / `verify_available`），缺字段时宁可不显示，
 * 也不替服务端下结论。本地按 `state` 兜底剔除的条数单独计。
 */
export function filterNotices(input: {
  onlyValid: boolean;
  /** 服务端 `filtered`；null = 没给（老后端或本次没开校验）。 */
  serverFiltered: number | null;
  /** 服务端 `verify_available`；null = 没给这个字段。 */
  verifyAvailable: boolean | null;
  /** 服务端 `verify_note`：没有可用校验器 / 只校验了前 N 条等服务端原话。 */
  verifyNote?: string | null;
  /** 本地按 `state` 兜底丢掉了几条。 */
  localRemoved: number;
}): { filteredText: string | null; verifyNotice: string | null } {
  if (!input.onlyValid) return { filteredText: null, verifyNotice: null };
  const filteredText =
    input.serverFiltered !== null && input.serverFiltered > 0
      ? `服务端已过滤 ${input.serverFiltered} 条失效链接`
      : input.localRemoved > 0
        ? `已过滤 ${input.localRemoved} 条失效链接`
        : null;
  // 服务端给了原话就用原话（"只校验了前 N 条"这种也说清楚了），否则退回默认文案。
  const note = input.verifyNote?.trim() ?? "";
  const verifyNotice =
    note !== ""
      ? note
      : input.verifyAvailable === false
        ? "服务端未启用链接校验，当前结果未做有效性过滤"
        : null;
  return { filteredText, verifyNotice };
}

/** Quark 认 `?pwd=xxxx` 的写法；链接里已经带提取码时不重复拼。 */
export function shareUrlWithPassword(
  shareurl: string,
  password?: string,
): string {
  const url = shareurl.trim();
  const code = password?.trim();
  if (!url || !code || /[?&]pwd=/i.test(url)) return url;
  const joiner = url.includes("?") ? "&" : "?";
  return `${url}${joiner}pwd=${encodeURIComponent(code)}`;
}

const EMOJI =
  /[\u{1F000}-\u{1FAFF}\u{2600}-\u{27BF}\u{2B00}-\u{2BFF}\u{FE0F}\u{200D}\u{1F1E6}-\u{1F1FF}]/gu;
// 分享标题里常见的噪声：网盘前缀、提取码话术、集数外的标点。
const DRIVE_PREFIX =
  /^\s*(夸克网盘|夸克|百度网盘|百度|阿里云盘|阿里|UC网盘|UC|迅雷网盘|迅雷|天翼云盘|天翼|115网盘|123网盘|网盘)\s*[|｜:：·•\-–—]?\s*/i;
const PASSWORD_NOTE =
  /(提取码|访问码|密码|提取密码|pwd)\s*[:：]?\s*[a-zA-Z0-9]{4,8}/gi;

/**
 * 结果标题 → 任务名：去表情、网盘前缀、提取码话术与多余标点，截断 64 字。
 * 只是省一次打字，用户可以在面板里改。
 */
export function cleanTaskName(title: string, fallback = ""): string {
  let text = (title ?? "").replace(EMOJI, " ");
  // 先拆括号再删前缀：`【夸克网盘】标题` 这类写法前缀在括号里面。
  text = text.replace(/[【】\[\]()（）《》<>「」『』“”‘’"']/g, " ");
  text = text.replace(DRIVE_PREFIX, " ");
  text = text.replace(PASSWORD_NOTE, " ");
  text = text.replace(/[，,。.、;；!！?？:：|｜/\\~]+/g, " ");
  text = text.replace(/\s+/g, " ").trim();
  if (!text) text = fallback.trim();
  return text.slice(0, 64).trim();
}

/**
 * 盘搜结果 → 新建面板的预填。**只允许 `shareurl` 与 `taskname` 两个字段**：
 * 保存路径、排期、插件全部交给面板默认值（docs/qas-next.md 3.9）。
 */
export function seedFromResult(hit: SearchResult): TaskSeed {
  const taskname = cleanTaskName(hit.taskname) || cleanTaskName(hit.content);
  return {
    shareurl: shareUrlWithPassword(hit.shareurl, hit.password),
    ...(taskname ? { taskname } : {}),
  };
}
