import { useEffect, useState } from "react";
import type { SearchResult } from "../../lib/types";
import { useSearchRunner } from "../search/useSearchPage";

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
  const { hits, messages, searching, run, reset } = useSearchRunner();

  useEffect(() => {
    if (!open) return;
    setShow(initialShow);
    setQuery("");
    setPreviewHit(null);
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
  };
}

export type ShareSearch = ReturnType<typeof useShareSearch>;
