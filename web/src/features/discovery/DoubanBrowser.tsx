import { useCallback, useEffect, useRef, useState } from "react";
import { ChevronDown, Loader2 } from "lucide-react";
import {
  getDiscoveryDouban,
  type DiscoveryClass,
  type DiscoveryDoubanHome,
  type DiscoveryDoubanList,
  type DiscoveryFilter,
  type DiscoveryPosterItem,
} from "../../lib/api/discovery";
import { Button } from "../../components/ui/button";
import {
  EmptyNotice,
  ErrorNotice,
  FilterChip,
  FilterRow,
  LoadingGrid,
} from "./DiscoveryShared";
import {
  defaultFiltersFor,
  discoveryError,
  preferredCategoryId,
} from "./model";
import { PosterCard } from "./PosterCard";

function isDoubanHome(
  response: DiscoveryDoubanHome | DiscoveryDoubanList,
): response is DiscoveryDoubanHome {
  return "class" in response || "filters" in response;
}

export function DoubanBrowser({
  onSearch,
}: {
  onSearch: (keyword: string) => void;
}) {
  const [classes, setClasses] = useState<DiscoveryClass[]>([]);
  const [filterDefs, setFilterDefs] = useState<
    Record<string, DiscoveryFilter[]>
  >({});
  const [categoryId, setCategoryId] = useState("tv");
  const [filters, setFilters] = useState<Record<string, string>>({});
  const [items, setItems] = useState<DiscoveryPosterItem[]>([]);
  const [page, setPage] = useState(1);
  const [pageCount, setPageCount] = useState(0);
  const [loadingHome, setLoadingHome] = useState(true);
  const [loadingList, setLoadingList] = useState(false);
  const [error, setError] = useState("");
  const [homeReload, setHomeReload] = useState(0);
  const listSeq = useRef(0);
  const listAbort = useRef<AbortController | null>(null);

  const loadList = useCallback(
    async (
      targetCategory: string,
      targetFilters: Record<string, string>,
      targetPage: number,
      append: boolean,
    ) => {
      listAbort.current?.abort();
      const controller = new AbortController();
      listAbort.current = controller;
      const current = (listSeq.current += 1);
      setLoadingList(true);
      setError("");
      if (!append) setItems([]);
      try {
        const response = (await getDiscoveryDouban(
          {
            categoryId: targetCategory,
            page: targetPage,
            filters: targetFilters,
          },
          controller.signal,
        )) as DiscoveryDoubanList;
        if (listSeq.current !== current) return;
        const next = Array.isArray(response.list) ? response.list : [];
        setItems((previous) => (append ? [...previous, ...next] : next));
        setPage(response.page || targetPage);
        setPageCount(response.pagecount || 0);
      } catch (cause) {
        if (controller.signal.aborted || listSeq.current !== current) return;
        setError(discoveryError(cause));
      } finally {
        if (listSeq.current === current) setLoadingList(false);
      }
    },
    [],
  );

  useEffect(() => {
    const controller = new AbortController();
    let alive = true;
    setLoadingHome(true);
    setError("");
    getDiscoveryDouban({}, controller.signal)
      .then((response) => {
        if (!alive || !isDoubanHome(response)) return;
        const nextClasses = Array.isArray(response.class) ? response.class : [];
        const nextCategory = preferredCategoryId(nextClasses);
        const nextFilters = defaultFiltersFor(
          response.filters,
          nextCategory,
        );
        setClasses(nextClasses);
        setFilterDefs(response.filters ?? {});
        setCategoryId(nextCategory);
        setFilters(nextFilters);
        void loadList(nextCategory, nextFilters, 1, false);
      })
      .catch((cause) => {
        if (!alive || controller.signal.aborted) return;
        setError(discoveryError(cause));
      })
      .finally(() => {
        if (alive) setLoadingHome(false);
      });
    return () => {
      alive = false;
      controller.abort();
      listAbort.current?.abort();
    };
  }, [homeReload, loadList]);

  const selectCategory = (nextCategory: string) => {
    const nextFilters = defaultFiltersFor(filterDefs, nextCategory);
    setCategoryId(nextCategory);
    setFilters(nextFilters);
    setPage(1);
    setPageCount(0);
    void loadList(nextCategory, nextFilters, 1, false);
  };

  const selectFilter = (key: string, value: string) => {
    const nextFilters = { ...filters, [key]: value };
    setFilters(nextFilters);
    setPage(1);
    setPageCount(0);
    void loadList(categoryId, nextFilters, 1, false);
  };

  const loadMore = () => {
    if (loadingList || page >= pageCount) return;
    void loadList(categoryId, filters, page + 1, true);
  };

  const retry = () => {
    if (classes.length === 0) {
      setHomeReload((value) => value + 1);
      return;
    }
    void loadList(categoryId, filters, 1, false);
  };

  const currentFilters = filterDefs[categoryId] ?? [];

  if (loadingHome && classes.length === 0) {
    return <LoadingGrid />;
  }

  return (
    <div className="space-y-3">
      {classes.length > 0 ? (
        <div className="space-y-1.5">
          <FilterRow label="分类">
            {classes.map((item) => (
              <FilterChip
                key={item.type_id}
                active={categoryId === item.type_id}
                onClick={() => selectCategory(item.type_id)}
              >
                {item.type_name}
              </FilterChip>
            ))}
          </FilterRow>
          {currentFilters.map((filter) => {
            const active = filters[filter.key] ?? filter.init;
            return (
              <FilterRow key={filter.key} label={filter.name}>
                {filter.value.map((option) => (
                  <FilterChip
                    key={option.value}
                    active={active === option.value}
                    onClick={() => selectFilter(filter.key, option.value)}
                  >
                    {option.name}
                  </FilterChip>
                ))}
              </FilterRow>
            );
          })}
        </div>
      ) : null}

      {error ? <ErrorNotice message={error} onRetry={retry} /> : null}

      {loadingList && items.length === 0 ? (
        <LoadingGrid />
      ) : items.length === 0 && !error ? (
        <EmptyNotice>暂无影视推荐数据</EmptyNotice>
      ) : (
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 md:gap-3">
          {items.map((item, index) => (
            <PosterCard
              key={
                item.vod_id ||
                `${item.vod_name}:${item.vod_pic}:${index}`
              }
              title={item.vod_name}
              subtitle={item.vod_subtitle}
              image={item.vod_pic}
              score={item.vod_douban_score}
              onSelect={() => onSearch(item.vod_name)}
            />
          ))}
        </div>
      )}

      {items.length > 0 && page < pageCount ? (
        <div className="flex justify-center pt-1">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="text-muted-ink"
            disabled={loadingList}
            onClick={loadMore}
          >
            {loadingList ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <ChevronDown className="h-3.5 w-3.5" />
            )}
            {loadingList ? "加载中" : `加载更多（${page}/${pageCount}）`}
          </Button>
        </div>
      ) : null}

      {items.length > 0 && page >= pageCount ? (
        <p className="text-center text-[11px] text-subtle">已显示全部推荐</p>
      ) : null}
    </div>
  );
}
