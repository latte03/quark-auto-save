import { useCallback, useRef, useState } from "react";
import { searchShares, type SearchOptions } from "../../lib/api";
import type { SearchResult } from "../../lib/types";
import { filterValidResults, filterNotices } from "./model";

export type SearchSource = "all" | "tg" | "plugin";

export type SearchFilters = {
  cloudTypes: string[];
  source: SearchSource;
  onlyValid: boolean;
  refresh: boolean;
  channels: string;
  plugins: string;
};

/** 筛选项 → `/api/search` 的扩展参数：没选的内容不进 query，保持旧行为。 */
export function searchOptionsFrom(filters: SearchFilters): SearchOptions {
  const cloud = filters.cloudTypes.join(",");
  const channels = filters.channels.trim();
  const plugins = filters.plugins.trim();
  return {
    verify: filters.onlyValid,
    refresh: filters.refresh,
    ...(cloud ? { cloud_types: cloud } : {}),
    ...(channels ? { channels } : {}),
    ...(plugins ? { plugins } : {}),
    ...(filters.source === "all" ? {} : { src: filters.source }),
  };
}

export type SearchRunnerState = {
  hits: SearchResult[];
  messages: string[];
  /** 单独的错误文案：页面要区分「0 结果」与「上游 502」。 */
  error: string;
  searching: boolean;
  /** 被过滤掉的失效链接数；null 表示说不清（服务端没给、本地也没剔除）。 */
  filtered: number | null;
  /** 服务端是否真的执行了校验；false 时界面提示「未启用校验」。 */
  verifyActive: boolean;
};

const INITIAL: SearchRunnerState = {
  hits: [],
  messages: [],
  error: "",
  searching: false,
  filtered: null,
  verifyActive: false,
};

/**
 * 搜索请求的唯一入口：`seq` 守卫保证旧响应不会覆盖新结果，
 * 盘搜页与任务面板的搜索弹窗都走这里，避免两套取数逻辑。
 */
export function useSearchRunner() {
  const [state, setState] = useState<SearchRunnerState>(INITIAL);
  const seq = useRef(0);

  /** 清空结果并让在飞的请求作废（关键词为空、搜索源未就绪时用）。 */
  const reset = useCallback(() => {
    seq.current += 1;
    setState(INITIAL);
  }, []);

  const run = useCallback(async (keyword: string, options: SearchOptions) => {
    const current = (seq.current += 1);
    const word = keyword.trim();
    if (!word) {
      setState(INITIAL);
      return;
    }
    setState((prev) => ({ ...prev, searching: true, error: "", messages: [] }));
    try {
      const result = await searchShares(word, options);
      if (seq.current !== current) return;
      const { kept, removedCount } = filterValidResults(
        result.results ?? [],
        options.verify === true,
      );
      const filtered =
        typeof result.filtered === "number"
          ? result.filtered
          : removedCount > 0
            ? removedCount
            : null;
      setState({
        hits: kept,
        messages: result.messages ?? [],
        error: "",
        searching: false,
        filtered,
        verifyActive: result.verify === true,
      });
    } catch (cause) {
      if (seq.current !== current) return;
      const message = cause instanceof Error ? cause.message : "搜索失败";
      setState({
        hits: [],
        messages: [message],
        error: message,
        searching: false,
        filtered: null,
        verifyActive: false,
      });
    }
  }, []);

  return { ...state, run, reset };
}

const DEFAULT_FILTERS: SearchFilters = {
  cloudTypes: ["quark"],
  source: "all",
  onlyValid: true,
  refresh: false,
  channels: "",
  plugins: "",
};

/**
 * 盘搜页的状态：关键词回车触发搜索（不做防抖），筛选变更在已搜过之后
 * 立刻按新条件重搜，省一次手动回车。
 */
export function useSearchPage(searchReady: boolean) {
  const [keyword, setKeyword] = useState("");
  const [submitted, setSubmitted] = useState("");
  const [filters, setFilters] = useState<SearchFilters>(DEFAULT_FILTERS);
  const runner = useSearchRunner();
  const { run, reset } = runner;

  const search = useCallback(
    (rawKeyword: string, nextFilters: SearchFilters) => {
      const word = rawKeyword.trim();
      if (!searchReady || !word) {
        reset();
        return;
      }
      setSubmitted(word);
      void run(word, searchOptionsFrom(nextFilters));
    },
    [reset, run, searchReady],
  );

  /** 回车 / 点「搜索」。 */
  const submit = useCallback(
    (rawKeyword?: string) => {
      search(rawKeyword ?? keyword, filters);
    },
    [filters, keyword, search],
  );

  /** 筛选变更：更新界面状态；已经搜过就按新条件重搜。 */
  const updateFilters = useCallback(
    (next: SearchFilters) => {
      setFilters(next);
      if (submitted) search(submitted, next);
    },
    [search, submitted],
  );

  const toggleCloudType = useCallback(
    (value: string) => {
      const cloudTypes = filters.cloudTypes.includes(value)
        ? filters.cloudTypes.filter((item) => item !== value)
        : [...filters.cloudTypes, value];
      updateFilters({ ...filters, cloudTypes });
    },
    [filters, updateFilters],
  );

  const setSource = useCallback(
    (source: SearchSource) => updateFilters({ ...filters, source }),
    [filters, updateFilters],
  );

  const setOnlyValid = useCallback(
    (onlyValid: boolean) => updateFilters({ ...filters, onlyValid }),
    [filters, updateFilters],
  );

  const setRefresh = useCallback(
    (refresh: boolean) => updateFilters({ ...filters, refresh }),
    [filters, updateFilters],
  );

  const setChannels = useCallback(
    (channels: string) => setFilters((prev) => ({ ...prev, channels })),
    [],
  );

  const setPlugins = useCallback(
    (plugins: string) => setFilters((prev) => ({ ...prev, plugins })),
    [],
  );

  const notices = filterNotices({
    onlyValid: filters.onlyValid,
    filtered: runner.filtered,
    verifyActive: runner.verifyActive,
  });

  return {
    keyword,
    setKeyword,
    submitted,
    filters,
    toggleCloudType,
    setSource,
    setOnlyValid,
    setRefresh,
    setChannels,
    setPlugins,
    submit,
    ...runner,
    notices,
  };
}

export type SearchPageState = ReturnType<typeof useSearchPage>;
