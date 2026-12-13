import { useState } from "react";
import {
  Check,
  Copy,
  Loader2,
  Plus,
  Search,
  SearchX,
  ShieldCheck,
  Telescope,
} from "lucide-react";
import type { LinkState, SearchResult, TaskSeed } from "../lib/types";
import { checkLinks, shareSummary, type ShareSummary } from "../lib/api";
import { canCopyText } from "../lib/clipboard";
import { cn } from "../lib/utils";
import { formatBytes } from "../lib/mock";
import { AlertStrip } from "../components/AlertStrip";
import { EmptyState } from "../components/EmptyState";
import { PageHeader } from "../components/PageHeader";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { Skeleton } from "../components/ui/skeleton";
import { useToast } from "../components/ToastProvider";
import { ResultCard } from "./search/ResultCard";
import { SearchGuide } from "./search/SearchGuide";
import {
  diskTypeLabel,
  diskTypeOptions,
  seedFromResult,
  shareUrlWithPassword,
} from "./search/model";
import {
  useSearchPage,
  type SearchPageState,
  type SearchSource,
} from "./search/useSearchPage";

type ProbeState = {
  open: boolean;
  loading: boolean;
  error: string;
  data: ShareSummary | null;
};

type CheckState = { loading: boolean; state?: LinkState; error: string };

type SearchPageProps = {
  /** 与任务面板相同的判定：CloudSaver 或 PanSou 至少一个可用。 */
  searchReady: boolean;
  /** 打开任务页同一个 TaskSheet，只预填 shareurl / taskname。 */
  onNewTask: (seed: TaskSeed) => void;
  onOpenSettings: () => void;
};

const SOURCE_OPTIONS: { value: SearchSource; label: string }[] = [
  { value: "all", label: "全部" },
  { value: "tg", label: "TG" },
  { value: "plugin", label: "插件" },
];

/** 筛选条上的胶囊按钮，与任务页的筛选按钮同一套观感。 */
function FilterChip({
  active,
  onClick,
  children,
}: {
  active: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        "flex h-7 items-center gap-1.5 rounded-md px-2 text-[12px] transition-[background-color,color] duration-150 ease-out",
        active
          ? "bg-brand-soft font-medium text-brand-ink"
          : "text-muted-ink hover:bg-line-soft hover:text-ink",
      )}
    >
      {children}
    </button>
  );
}

function ProbePanel({ probe }: { probe: ProbeState }) {
  const data = probe.data;
  const rows: { label: string; value: string }[] = [];
  if (data?.episode_count !== undefined) {
    rows.push({ label: "集数", value: `${data.episode_count} 集` });
  }
  const dist = data?.size_distribution;
  if (dist) {
    // 没解析出集号时后端按文件统计（size_basis="files"），标题就别写「单集」。
    const per = data?.size_basis === "files" ? "单文件" : "单集";
    rows.push({
      label: `${per}大小`,
      value: `${formatBytes(dist.min)} – ${formatBytes(dist.max)}`,
    });
    rows.push({ label: `${per}中位`, value: formatBytes(dist.median) });
    rows.push({ label: "合计", value: formatBytes(dist.total) });
  }
  if (data?.has_archive !== undefined) {
    const names = data.archives?.length
      ? `（${data.archives.slice(0, 2).join("、")}${data.archives.length > 2 ? " 等" : ""}）`
      : "";
    rows.push({
      label: "压缩包",
      value: data.has_archive ? `含压缩包${names}` : "无压缩包",
    });
  }
  if (data?.missing_episodes?.length) {
    const shown = data.missing_episodes.slice(0, 12).join("、");
    const more = data.missing_episodes.length > 12 ? " 等" : "";
    rows.push({
      label: "缺失集号",
      value: `${shown}${more}（共 ${data.missing_episodes.length} 集）`,
    });
  }
  if (data?.dirs?.length) {
    rows.push({
      label: "子目录",
      value: data.dirs.slice(0, 4).join("、") + (data.dirs.length > 4 ? " 等" : ""),
    });
  }
  if (data?.junk_files?.length) {
    rows.push({ label: "杂项文件", value: `${data.junk_files.length} 个` });
  }
  if (data?.file_count !== undefined) {
    rows.push({ label: "文件数", value: `${data.file_count} 个` });
  }

  return (
    <div className="mt-2.5 space-y-1 rounded-md border border-line bg-line-soft/40 px-2.5 py-2 text-[12px]">
      {probe.loading ? (
        <div className="flex items-center gap-2 text-subtle">
          <Loader2 className="h-3 w-3 animate-spin" />
          正在读取分享摘要…
        </div>
      ) : null}
      {probe.error ? <div className="text-warn">{probe.error}</div> : null}
      {data?.warnings?.length ? (
        <div className="text-warn">{data.warnings.join("；")}</div>
      ) : null}
      {data?.truncated ? (
        <div className="text-subtle">分享内容较多，摘要按前部节点统计。</div>
      ) : null}
      {!probe.loading && !probe.error && rows.length === 0 ? (
        <div className="text-subtle">服务端暂未返回可用的分享摘要。</div>
      ) : null}
      {rows.map((row) => (
        <div key={row.label} className="flex items-baseline gap-2">
          <span className="w-[64px] shrink-0 text-muted-ink">{row.label}</span>
          <span className="min-w-0 flex-1 text-ink">{row.value}</span>
        </div>
      ))}
    </div>
  );
}

function ResultList({
  search,
  onNewTask,
}: {
  search: SearchPageState;
  onNewTask: (seed: TaskSeed) => void;
}) {
  const notify = useToast();
  const [probes, setProbes] = useState<Record<string, ProbeState>>({});
  const [checks, setChecks] = useState<Record<string, CheckState>>({});
  const canCopy = canCopyText();

  const openProbe = (hit: SearchResult) => {
    const current = probes[hit.shareurl];
    if (current?.open) {
      setProbes((prev) => ({ ...prev, [hit.shareurl]: { ...current, open: false } }));
      return;
    }
    if (current?.data) {
      setProbes((prev) => ({ ...prev, [hit.shareurl]: { ...current, open: true } }));
      return;
    }
    setProbes((prev) => ({
      ...prev,
      [hit.shareurl]: { open: true, loading: true, error: "", data: null },
    }));
    shareSummary({ shareurl: hit.shareurl })
      .then((data) => {
        setProbes((prev) => ({
          ...prev,
          [hit.shareurl]: { open: true, loading: false, error: "", data },
        }));
      })
      .catch((cause: unknown) => {
        setProbes((prev) => ({
          ...prev,
          [hit.shareurl]: {
            open: true,
            loading: false,
            error:
              cause instanceof Error
                ? `探查失败：${cause.message}`
                : "探查失败",
            data: null,
          },
        }));
      });
  };

  const runCheck = (hit: SearchResult) => {
    setChecks((prev) => ({
      ...prev,
      [hit.shareurl]: { loading: true, error: "" },
    }));
    // 校验接口尚未落地时这里会拿到 404/405，按「未启用校验」提示，不当错误。
    checkLinks([
      { disk_type: hit.disk_type, url: hit.shareurl, password: hit.password },
    ])
      .then((result) => {
        const found = result.results?.find(
          (item) => item.url === hit.shareurl,
        );
        setChecks((prev) => ({
          ...prev,
          [hit.shareurl]: {
            loading: false,
            state: found?.state,
            error: found?.state ? "" : "服务端未返回校验结果，视为未启用校验",
          },
        }));
      })
      .catch((cause: unknown) => {
        setChecks((prev) => ({
          ...prev,
          [hit.shareurl]: {
            loading: false,
            error:
              cause instanceof Error
                ? `校验未启用：${cause.message}`
                : "服务端未启用链接校验",
          },
        }));
      });
  };

  const copyLink = (hit: SearchResult) => {
    if (!canCopy) {
      notify("当前环境不支持一键复制，请手动选中链接", "warn");
      return;
    }
    void navigator.clipboard
      .writeText(shareUrlWithPassword(hit.shareurl, hit.password))
      .then(() => notify("链接已复制", "ok"))
      .catch(() => notify("复制失败，请手动选中链接", "error"));
  };

  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between px-1">
        <span className="font-mono text-[12px] text-subtle">
          共 {search.hits.length} 条 · 关键词「{search.submitted}」
        </span>
        <span className="text-[12px] text-subtle">
          点「新建任务」打开的是任务页同一个面板
        </span>
      </div>

      {search.hits.map((hit) => {
        const check = checks[hit.shareurl];
        const probe = probes[hit.shareurl];
        const effective: SearchResult = check?.state
          ? { ...hit, state: check.state }
          : hit;
        return (
          <ResultCard
            key={hit.shareurl}
            hit={effective}
            actions={
              <>
                <Button
                  size="sm"
                  onClick={() => onNewTask(seedFromResult(effective))}
                >
                  <Plus className="h-3.5 w-3.5" />
                  新建任务
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => openProbe(effective)}
                >
                  <Telescope className="h-3.5 w-3.5" />
                  {probe?.open ? "收起摘要" : "探查"}
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={check?.loading}
                  onClick={() => runCheck(effective)}
                >
                  {check?.loading ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : check?.state === "ok" ? (
                    <Check className="h-3.5 w-3.5" />
                  ) : (
                    <ShieldCheck className="h-3.5 w-3.5" />
                  )}
                  校验
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={!canCopy}
                  onClick={() => copyLink(effective)}
                >
                  <Copy className="h-3.5 w-3.5" />
                  复制链接
                </Button>
                {check?.error ? (
                  <span className="text-[12px] text-warn">{check.error}</span>
                ) : null}
              </>
            }
            expanded={probe?.open ? <ProbePanel probe={probe} /> : null}
          />
        );
      })}
    </div>
  );
}

export function SearchPage({
  searchReady,
  onNewTask,
  onOpenSettings,
}: SearchPageProps) {
  const search = useSearchPage(searchReady);
  const [advanced, setAdvanced] = useState(false);

  if (!searchReady) {
    return (
      <div className="space-y-4">
        <PageHeader
          title="盘搜"
          description="手动搜索网盘分享，挑到合适的直接建任务。"
        />
        <SearchGuide onOpenSettings={onOpenSettings} />
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <PageHeader
        title="盘搜"
        description="手动搜索网盘分享，挑到合适的直接建任务；建任务仍走任务页同一个面板。"
      />

      <section className="overflow-hidden rounded-panel bg-panel shadow-panel">
        <form
          className="space-y-2.5 px-3 py-3"
          onSubmit={(event) => {
            event.preventDefault();
            search.submit();
          }}
        >
          <div className="flex items-center gap-2">
            <div className="relative min-w-0 flex-1">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-subtle" />
              <Input
                id="search-keyword"
                name="search-keyword"
                type="search"
                autoComplete="off"
                value={search.keyword}
                onChange={(event) => search.setKeyword(event.target.value)}
                placeholder="搜索资源，例如：沧元图"
                aria-label="搜索关键词"
                className="h-8 pl-8"
              />
            </div>
            <Button type="submit" size="sm" disabled={search.searching}>
              {search.searching ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Search className="h-3.5 w-3.5" />
              )}
              搜索
            </Button>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[12px] text-subtle">网盘</span>
            {diskTypeOptions.map((option) => (
              <FilterChip
                key={option.value}
                active={search.filters.cloudTypes.includes(option.value)}
                onClick={() => search.toggleCloudType(option.value)}
              >
                {option.label}
              </FilterChip>
            ))}
            <span className="mx-1 h-3 w-px bg-line" />
            <span className="text-[12px] text-subtle">来源</span>
            {SOURCE_OPTIONS.map((option) => (
              <FilterChip
                key={option.value}
                active={search.filters.source === option.value}
                onClick={() => search.setSource(option.value)}
              >
                {option.label}
              </FilterChip>
            ))}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <FilterChip
              active={search.filters.onlyValid}
              onClick={() => search.setOnlyValid(!search.filters.onlyValid)}
            >
              只显示有效链接
            </FilterChip>
            <FilterChip
              active={search.filters.refresh}
              onClick={() => search.setRefresh(!search.filters.refresh)}
            >
              强制刷新
            </FilterChip>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="ml-auto text-muted-ink"
              aria-expanded={advanced}
              onClick={() => setAdvanced((value) => !value)}
            >
              {advanced ? "收起高级" : "高级"}
            </Button>
          </div>

          {advanced ? (
            <div className="grid gap-2 rounded-md bg-line-soft/40 p-2 sm:grid-cols-2">
              <label className="flex items-center gap-2 text-[12px] text-muted-ink">
                <span className="shrink-0">频道</span>
                <Input
                  value={search.filters.channels}
                  onChange={(event) => search.setChannels(event.target.value)}
                  placeholder="如 tgsou，逗号分隔"
                  className="h-7 font-mono text-[12px]"
                  aria-label="限定来源频道"
                />
              </label>
              <label className="flex items-center gap-2 text-[12px] text-muted-ink">
                <span className="shrink-0">插件</span>
                <Input
                  value={search.filters.plugins}
                  onChange={(event) => search.setPlugins(event.target.value)}
                  placeholder="如 pansou，逗号分隔"
                  className="h-7 font-mono text-[12px]"
                  aria-label="限定来源插件"
                />
              </label>
              <p className="text-[12px] text-subtle sm:col-span-2">
                频道与插件按回车或点「搜索」生效。来源、频道、插件都是服务端参数，
                服务端还没实现的项会被忽略（结果里可能仍混有其他来源）。
              </p>
            </div>
          ) : null}
        </form>
      </section>

      {/* 过滤提示与结果条数分开：0 结果时也要说清是「没搜到」还是「被过滤了」。 */}
      {!search.searching &&
      search.submitted !== "" &&
      search.notices.filteredText ? (
        <AlertStrip tone="ok" title={search.notices.filteredText} />
      ) : null}
      {!search.searching &&
      search.submitted !== "" &&
      search.notices.verifyNotice ? (
        <AlertStrip
          tone="warn"
          title="链接校验未启用"
          description={search.notices.verifyNotice}
        />
      ) : null}

      {search.searching ? (
        <div className="space-y-2">
          {[0, 1, 2].map((index) => (
            <Skeleton key={index} className="h-[92px] w-full rounded-panel" />
          ))}
        </div>
      ) : null}

      {!search.searching && search.error ? (
        <AlertStrip
          tone="danger"
          title="搜索失败"
          description={search.error}
          actionLabel="重试"
          onAction={() => search.submit()}
        />
      ) : null}

      {!search.searching && !search.error && search.submitted && search.hits.length === 0 ? (
        <section className="overflow-hidden rounded-panel bg-panel shadow-panel">
          <EmptyState
            icon={SearchX}
            title="没有找到相关分享"
            description={
              search.filters.onlyValid
                ? "换个关键词试试；也可以先关掉「只显示有效链接」看看上游是否只有失效结果。"
                : "换个关键词，或放宽网盘类型与来源筛选。"
            }
            action={
              search.filters.onlyValid ? (
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => search.setOnlyValid(false)}
                >
                  关闭只显示有效链接
                </Button>
              ) : null
            }
          />
        </section>
      ) : null}

      {!search.searching && !search.submitted ? (
        <section className="overflow-hidden rounded-panel bg-panel shadow-panel">
          <EmptyState
            icon={Search}
            title="输入关键词开始搜索"
            description="盘搜只是入口：搜到结果后点「新建任务」，打开的仍是任务页那个面板，只有链接与任务名会被预填。"
          />
        </section>
      ) : null}

      {!search.searching && search.hits.length > 0 ? (
        <ResultList search={search} onNewTask={onNewTask} />
      ) : null}

      <footer className="flex flex-col gap-1 pb-2 font-mono text-[12px] text-subtle sm:flex-row sm:items-center sm:justify-between">
        <span>
          {search.filters.cloudTypes.length > 0
            ? `网盘 ${search.filters.cloudTypes.map(diskTypeLabel).join(" / ")}`
            : "网盘 全部"}
          {" · "}
          {search.filters.onlyValid ? "只显示有效链接" : "显示全部结果"}
        </span>
        <span>quark-auto-save · 盘搜</span>
      </footer>
    </div>
  );
}
