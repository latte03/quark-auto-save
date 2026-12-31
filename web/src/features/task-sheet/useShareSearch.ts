import { useCallback, useEffect, useState } from "react";
import type { SearchResult } from "../../lib/types";
import {
  searchResultKey,
  supportsQuarkTaskActions,
} from "../search/model";
import { useSearchRunner } from "../search/useSearchPage";
import {
  resolutionErrorMessage,
  resolveSearchHit,
} from "../search/useSearchResolution";

/**
 * 任务面板里的搜索：输入停顿 350ms 后自动搜，其余取数逻辑（seq 守卫、
 * 错误与提示文案）和盘搜页共用 `useSearchRunner`，不另写一套。
 */
export function useShareSearch(
  open: boolean,
  searchReady: boolean,
  initialShow = false,
) {
  const [show, setShow] = useState(false);
  const [query, setQuery] = useState("");
  const [previewHit, setPreviewHit] = useState<SearchResult | null>(null);
  const [resolvingKey, setResolvingKey] = useState("");
  const [resolveError, setResolveError] = useState("");
  const { hits, messages, searching, run, reset } = useSearchRunner();

  useEffect(() => {
    if (!open) return;
    setShow(initialShow);
    setQuery("");
    setPreviewHit(null);
    setResolvingKey("");
    setResolveError("");
    reset();
  }, [open, initialShow, reset]);

  useEffect(() => {
    if (!show) return;
    const keyword = query.trim();
    if (!searchReady || !keyword) {
      reset();
      return;
    }
    const timer = window.setTimeout(() => {
      void run(keyword, {});
    }, 350);
    return () => window.clearTimeout(timer);
  }, [query, show, searchReady, run, reset]);

  const openPreview = useCallback(async (hit: SearchResult) => {
    if (!supportsQuarkTaskActions(hit)) {
      setResolveError("下歌吧当前仅支持复制非夸克链接，不能用于创建任务");
      return;
    }
    const key = searchResultKey(hit);
    setResolveError("");
    setResolvingKey(key);
    try {
      const resolved = await resolveSearchHit(hit);
      setPreviewHit(resolved);
    } catch (cause) {
      setResolveError(resolutionErrorMessage(cause));
    } finally {
      setResolvingKey((current) => (current === key ? "" : current));
    }
  }, []);

  return {
    show,
    setShow,
    query,
    setQuery,
    hits,
    messages,
    searching,
    previewHit,
    setPreviewHit,
    resolvingKey,
    resolveError,
    openPreview,
  };
}

export type ShareSearch = ReturnType<typeof useShareSearch>;
