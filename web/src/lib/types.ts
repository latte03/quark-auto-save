export type Page =
  | "overview"
  | "tasks"
  | "search"
  | "files"
  | "runs"
  | "settings";

/**
 * 从盘搜结果带进新建面板的预填。只允许这两个字段：保存路径、排期、插件
 * 一律由面板自己的默认值决定，否则「普通新建」就变成了「另一种新建」。
 */
export type TaskSeed = { shareurl: string; taskname?: string };

/** 队列优先级（task-20）；空值/不认识的值都按 `normal` 处理。 */
export type TaskPriority = "high" | "normal" | "low";

export type TaskStatus =
  | "tracking"
  | "waiting"
  | "done"
  | "banned"
  | "once"
  | "once_done"
  | "paused"
  | "archived";

export type TaskProgress = {
  saved: number;
  expected: number;
  days: number[];
};

export type Task = {
  /** 服务端为追更任务生成的稳定 ID；新建时不提交。 */
  id?: string;

  watch?: WatchSpec;
  watch_state?: WatchSummary;
  index?: number;
  taskname: string;
  shareurl: string;
  savepath: string;
  pattern: string;
  replace: string;
  magic_id?: string;
  magic_name?: string;
  update_subdir?: string;
  update_subdir_resave_mode?: boolean;
  ignore_extension?: boolean;
  /**
   * 只处理这些集，例 `11,17,18,24-51`。留空＝pattern 命中的全部集；
   * 服务端只有非空时才落盘，提交时空值不写这个键。
   */
  episodes?: string;
  /** 同名重存：目标目录已有同名文件时先删除再重存（不可撤销），默认关。 */
  resave?: boolean;
  /** 队列优先级：「普通」是缺省值，后端空值同样按 normal 处理。 */
  priority?: TaskPriority;
  /** 仅下载任务：savepath 是网盘源目录，跳过分享转存，直接增量下载到本地。 */
  download_only?: boolean;
  /** 已停用：不参与定时调度与「运行全部」，仍可手动运行。 */
  disabled?: boolean;
  startfid?: string;
  enddate?: string;
  runweek: number[];
  runtime?: string[];
  mode?: "scheduled" | "once";
  once_done_at?: string;
  /** 归档时间；非空表示已归档（只读，不进默认列表与调度）。 */
  archived_at?: string;
  addition: Record<string, Record<string, string | number | boolean>>;
  shareurl_ban?: string;
  local_download?: TaskDownload;
  latest: string;
  next_run: string;
  /** Absolute instant behind `next_run`; absent for one-off or unscheduled tasks. */
  next_run_at?: string;
  status: TaskStatus;
  progress: TaskProgress;
};

export type WatchSpec = {
  kind?: "tv" | "movie" | "anime" | "";
  title?: string;
  year?: string;
  season?: number;
  keywords?: string;
  aliases?: string;
  include_words?: string;
  exclude_words?: string;
  quality_pref?: "auto" | "4k" | "1080p" | "";
  expected_episodes?: number;
  duration_minutes?: number;
  pubdate?: string;
  cadence_days?: number;
  skip_units?: string;
  max_candidates?: number;
  max_saves?: number;
  auto_save?: boolean;
};

export type WatchSummary = {
  at?: string;
  status?: "preview" | "running" | "ok" | "failed" | "canceled" | string;
  existing?: string[];
  available?: string[];
  missing?: string[];
  planned?: string[];
  unaligned?: string[];
  notes?: string[];
};

export type TaskDownload = {
  enable: boolean;
  dir?: string;
  overwrite?: boolean;
};

export type DownloadJob = {
  id: string;
  task_name: string;
  root: string;
  status: "queued" | "running" | "paused" | "done" | "failed" | "canceled";
  total: number;
  done: number;
  failed: number;
  skipped: number;
  bytes: number;
  total_bytes?: number;
  speed?: number;
  /** 剩余秒数；后端拿不到速度（暂停、5 秒内无数据）时不返回。 */
  eta_seconds?: number;
  /** 排队优先级（task-20）；未按优先级排队的旧后端不返回。 */
  priority?: string;
  /** 未终结批次在队列里的 1 基位次；后端未实现时不返回。 */
  queue_pos?: number;
  /** 逐文件明细，仅 `?detail=1` 时返回；缺失表示服务端没给。 */
  items?: DownloadItem[];
  message?: string;
  started_at?: string;
  finished_at?: string;
};

export type DownloadItemState = "pending" | "done" | "skipped" | "failed";

export type DownloadItem = {
  rel: string;
  fid?: string;
  size?: number;
  state: DownloadItemState;
};

export type MagicRegex = {
  id: string;
  name: string;
  pattern: string;
  replace: string;
};

export type PluginConfig = {
  [key: string]: string | number | boolean;
};

export type SearchResult = {
  shareurl: string;
  taskname: string;
  content: string;
  datetime: string;
  channel: string;
  source: string;
  tags?: string[];
  verify?: boolean;
  /** 以下字段随 P3（3.7 / 3.6）落地；缺失时界面按「未启用校验」降级。 */
  disk_type?: string;
  password?: string;
  state?: LinkState;
  /** 下歌吧等两阶段搜索源：搜索只给内部 id，点击操作后再换取真实链接。 */
  result_id?: string;
  resolve_required?: boolean;
};

/** 链接校验状态，对齐 pansou 的 check 状态机。 */
export type LinkState = "ok" | "bad" | "locked" | "unsupported" | "uncertain";

export type SearchResponse = {
  keyword: string;
  results: SearchResult[];
  messages: string[];
  /** `verify=1` 时被过滤掉的失效链接数；字段缺失表示服务端没做校验。 */
  filtered?: number;
  /** 服务端是否真的执行了链接校验。 */
  verify?: boolean;
  /**
   * 服务端自报"是否支持校验"：false = 这个版本没接线，界面就别再声称已校验。
   * 缺键表示服务端没实现这个字段（老版本），前端不做任何推断。
   */
  verify_available?: boolean;
  /**
   * 校验退化时的服务端说明（没有可用校验器 / 只校验了前 N 条）。
   * 它不走 `messages`，因为客户端会把 messages 当错误展示。
   */
  verify_note?: string;
  /**
   * 这次搜索实际走的后端：embedded / remote，空串 = 没有可用后端
   * （`/api/search` 不会返回 failed，那种情况直接报 400）。
   */
  mode?: "embedded" | "remote" | "";
};

export type ShareFile = {
  name: string;
  fid: string;
  isDir: boolean;
  size?: number;
  category?: string;
  saved?: boolean;
  renamed?: string;
};

export type DirEntry = {
  name: string;
  fid: string;
  isDir: boolean;
  count?: number;
};

export type SourceConfig = {
  cloudsaver: {
    enable: boolean;
    server: string;
    username: string;
    password: string;
    token: string;
  };
  xiageba: {
    enable: boolean;
    server: string;
  };
  pansou: {
    enable: boolean;
    server: string;
    /** 多个远程实例，server 视为第一个；只在远程模式下显示。 */
    servers?: string[];
    /** 运行模式：自动 / 内置 / 远程。缺键（老配置）＝自动。 */
    mode?: PansouMode | "";
    /** 内置模式的参数；留空的项由服务端用自己的默认档。 */
    embedded?: PansouEmbeddedConfig;
    /** 服务端下发的提示行（内置模式缺能力、插件被裁剪之类）。 */
    notices?: string[] | string;
  };
};

export type PansouMode = "auto" | "embedded" | "remote";

/**
 * 内置 pansou 的可调参数。字段名与后端契约一致（`search.pansou.embedded.*`
 * / `source.pansou.embedded.*` 两种落位都兼容，见 features/settings/pansouConfig.ts）。
 * 缺省即"用服务端默认"。
 */
export type PansouEmbeddedConfig = {
  cache_max_size_mb?: number;
  outbound_concurrency?: number;
  background_workers?: number;
  background_tasks?: number;
  batch_timeout_seconds?: number;
  plugin_timeout_seconds?: number;
  async_response_timeout_seconds?: number;
  channels?: string[];
  /**
   * 启用的插件白名单。**空数组/缺键 = 全部启用**，所以"一个都不要"没法表达，
   * 界面上最后一个勾选项不允许取消（见 features/settings/pansouConfig.ts）。
   */
  plugins?: string[];
};

export type LocalDownload = {
  dir: string;
  concurrency: number;
  min_free_gb: number;
  rate_limit_mibps?: number;
  download_window?: string;
  retries?: number;
  retry_interval_seconds?: number;
  same_name?: "skip" | "overwrite" | "keep";
};

export type RunLogSettings = {
  keep: number;
};

export type TaskArchiveSettings = {
  /** 一次性任务成功完成后自动归档。 */
  auto_once: boolean;
};

export type NetworkSettings = {
  /** 是否显式开启双栈（含 IPv6）监听；默认关闭，保存后需重启生效。 */
  listen_ipv6: boolean;
};

export type AppConfig = {
  cookie: string[];
  crontab: string;
  next_runs: string[];
  version: string;
  api_token: string;
  plugin_status: Record<string, boolean>;
  webui: { username: string };
  /** 渠道参数是标量；`events` 是事件订阅名单，值为 `string[]`。 */
  push_config: Record<string, string | number | boolean | string[]>;
  plugins: Record<string, PluginConfig>;
  magic_regex: MagicRegex[];
  source: SourceConfig;
  local_download: LocalDownload;
  run_logs: RunLogSettings;
  task_archive: TaskArchiveSettings;
  network: NetworkSettings;
  download_timezone?: string;
};

export type TasksPayload = {
  tasks: Task[];
  task_plugins_default: Record<string, PluginConfig>;
  plugin_status: Record<string, boolean>;
  version: string;
  crontab: string;
  running: string;
};

export type RunView = {
  id: string;
  label: string;
  started_at: string;
  finished_at?: string;
  done: boolean;
  dry?: boolean;
  error?: string;
  saved_total: number;
  /** 本次运行中任务级失败（转存失败、分享失效等）的数量。 */
  failed_tasks?: number;
  tasks?: Record<string, number>;
};

export type TaskPluginDefaults = Record<string, PluginConfig>;
