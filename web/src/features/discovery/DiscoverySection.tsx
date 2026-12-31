import { useState } from "react";
import {
  CalendarDays,
  ExternalLink,
  Flame,
  FolderKanban,
} from "lucide-react";
import { motion, useReducedMotion } from "motion/react";
import { SPRING_LAYOUT } from "../../lib/ease";
import { cn } from "../../lib/utils";
import { BangumiBrowser } from "./BangumiBrowser";
import { CategoryBrowser } from "./CategoryBrowser";
import { DoubanBrowser } from "./DoubanBrowser";
import { DISCOVERY_TABS, type DiscoveryTab } from "./model";

type DiscoverySectionProps = {
  enabled: boolean;
  onSearch: (keyword: string) => void;
};

const TAB_ICONS = {
  category: FolderKanban,
  douban: Flame,
  bangumi: CalendarDays,
} satisfies Record<DiscoveryTab, typeof FolderKanban>;

export function DiscoverySection({
  enabled,
  onSearch,
}: DiscoverySectionProps) {
  const [active, setActive] = useState<DiscoveryTab>("douban");
  const [visited, setVisited] = useState<Set<DiscoveryTab>>(
    () => new Set(["douban"]),
  );
  const reduce = useReducedMotion();

  if (!enabled) return null;

  const selectTab = (tab: DiscoveryTab) => {
    setActive(tab);
    setVisited((previous) => {
      if (previous.has(tab)) return previous;
      const next = new Set(previous);
      next.add(tab);
      return next;
    });
  };

  return (
    <section aria-labelledby="discovery-title">
      <div className="border-b border-line px-3 py-3">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div>
            <h2 id="discovery-title" className="text-[13px] font-semibold text-ink">
              影视发现
            </h2>
            <p className="mt-0.5 text-[12px] text-subtle">
              发现影视与番组后，点击海报会用标题发起网盘搜索。
            </p>
          </div>
          <a
            href="https://so.liumingye.cn"
            target="_blank"
            rel="noreferrer"
            className="inline-flex items-center gap-1 text-[11px] text-subtle transition-colors hover:text-brand-ink"
          >
            数据来自下歌吧
            <ExternalLink className="h-3 w-3" />
          </a>
        </div>

        <div
          role="tablist"
          aria-label="影视发现内容"
          className="mt-3 flex gap-1 overflow-x-auto pb-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
        >
          {DISCOVERY_TABS.map((tab) => {
            const Icon = TAB_ICONS[tab.value];
            const selected = active === tab.value;
            return (
              <button
                key={tab.value}
                id={`discovery-tab-${tab.value}`}
                type="button"
                role="tab"
                aria-selected={selected}
                aria-controls={`discovery-panel-${tab.value}`}
                onClick={() => selectTab(tab.value)}
                className={cn(
                  "relative isolate inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg border border-transparent px-2.5 text-[12px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand/35",
                  selected
                    ? "border-brand/20 font-medium text-brand-ink"
                    : "border-transparent text-muted-ink hover:bg-panel/70 hover:text-ink",
                )}
              >
                {selected ? (
                  <motion.span
                    aria-hidden="true"
                    layoutId="discovery-tab-indicator"
                    transition={reduce ? { duration: 0 } : SPRING_LAYOUT}
                    className="absolute inset-0 -z-10 rounded-lg border border-brand/20 bg-panel shadow-sm"
                  />
                ) : null}
                <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                {tab.label}
              </button>
            );
          })}
        </div>
      </div>

      <div className="p-3">
        {visited.has("douban") ? (
          <div
            id="discovery-panel-douban"
            role="tabpanel"
            aria-labelledby="discovery-tab-douban"
            hidden={active !== "douban"}
          >
            <DoubanBrowser onSearch={onSearch} />
          </div>
        ) : null}
        {visited.has("category") ? (
          <div
            id="discovery-panel-category"
            role="tabpanel"
            aria-labelledby="discovery-tab-category"
            hidden={active !== "category"}
          >
            <CategoryBrowser onSearch={onSearch} />
          </div>
        ) : null}
        {visited.has("bangumi") ? (
          <div
            id="discovery-panel-bangumi"
            role="tabpanel"
            aria-labelledby="discovery-tab-bangumi"
            hidden={active !== "bangumi"}
          >
            <BangumiBrowser onSearch={onSearch} />
          </div>
        ) : null}
      </div>
    </section>
  );
}
