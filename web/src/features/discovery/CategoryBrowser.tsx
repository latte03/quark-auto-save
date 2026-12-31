import { useCallback, useEffect, useState } from "react";
import { ArrowUpRight, Search } from "lucide-react";
import {
  getDiscoveryCategories,
  type DiscoveryCategory,
} from "../../lib/api/discovery";
import {
  EmptyNotice,
  ErrorNotice,
  LoadingGrid,
} from "./DiscoveryShared";
import { discoveryError } from "./model";

export function CategoryBrowser({
  onSearch,
}: {
  onSearch: (keyword: string) => void;
}) {
  const [categories, setCategories] = useState<DiscoveryCategory[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    getDiscoveryCategories(controller.signal)
      .then((response) => {
        if (controller.signal.aborted) return;
        setCategories(Array.isArray(response.data) ? response.data : []);
      })
      .catch((cause) => {
        if (controller.signal.aborted) return;
        setError(discoveryError(cause));
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [reload]);

  const retry = useCallback(() => setReload((value) => value + 1), []);

  if (loading && categories.length === 0) {
    return <LoadingGrid count={6} />;
  }
  if (error && categories.length === 0) {
    return <ErrorNotice message={error} onRetry={retry} />;
  }
  if (categories.length === 0) {
    return <EmptyNotice>暂无资源分类</EmptyNotice>;
  }

  return (
    <div className="space-y-2">
      {error ? <ErrorNotice message={error} onRetry={retry} /> : null}
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
        {categories.map((category) => {
          const latest = category.latest ?? [];
          return (
            <section
              key={String(category.id)}
              className="min-w-0 rounded-xl border border-line bg-line-soft/30 p-3"
            >
              <div className="mb-2 flex items-center justify-between gap-2">
                <h3 className="truncate text-[13px] font-medium text-ink">
                  {category.name}
                </h3>
                {latest.length > 0 ? (
                  <span className="shrink-0 font-mono text-[11px] text-subtle">
                    {latest.length} 条
                  </span>
                ) : null}
              </div>
              {latest.length > 0 ? (
                <div className="space-y-0.5">
                  {latest.map((item) => (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => onSearch(item.title)}
                      className="flex w-full items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-[12px] text-muted-ink transition-colors hover:bg-panel hover:text-brand-ink"
                      title={item.title}
                    >
                      <Search className="h-3 w-3 shrink-0 text-subtle" />
                      <span className="min-w-0 flex-1 truncate">{item.title}</span>
                    </button>
                  ))}
                </div>
              ) : (
                <p className="py-2 text-[12px] text-subtle">该分类暂无可搜索资源</p>
              )}
              {category.name === "最新资源" ? null : (
                <button
                  type="button"
                  onClick={() => onSearch(category.name)}
                  className="mt-2 inline-flex items-center gap-1 text-[12px] font-medium text-brand-ink hover:underline"
                >
                  搜索此分类
                  <ArrowUpRight className="h-3 w-3" />
                </button>
              )}
            </section>
          );
        })}
      </div>
    </div>
  );
}
