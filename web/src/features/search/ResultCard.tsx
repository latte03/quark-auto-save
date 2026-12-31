import type { ReactNode } from "react";
import { Link2 } from "lucide-react";
import type { SearchResult } from "../../lib/types";
import { cn } from "../../lib/utils";
import { Badge } from "../../components/ui/badge";
import { Disclosure } from "../../components/ui/disclosure";
import { needsSearchResolution, resultBadges } from "./model";

type ResultCardProps = {
  hit: SearchResult;
  /**
   * `card`：盘搜页里的完整卡片（标题、正文、链接、标签、动作）。
   * `summary`：任务面板弹窗里的摘要行，只保留徽标与来源时间——弹窗的
   * 标题由 `DialogTitle` 负责，这里不重复，保持原有观感。
   */
  variant?: "card" | "summary";
  /** 卡片底部动作区（新建任务 / 探查 / 校验 / 复制链接）。 */
  actions?: ReactNode;
  /** 就地展开的内容（探查摘要、校验结果）。 */
  expanded?: ReactNode;
  /** 就地展开区域的显示状态；关闭时保留内容以获得连续折叠动画。 */
  expandedOpen?: boolean;
  /** 摘要行右侧信息，例如弹窗里的文件数。 */
  trailing?: ReactNode;
  className?: string;
};

/** 徽标 + 来源频道 + 时间；两种形态共用同一份，别在别处再写一遍。 */
function ResultMeta({ hit, trailing }: { hit: SearchResult; trailing?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      {resultBadges(hit).map((badge) => (
        <Badge key={badge.key} variant={badge.tone}>
          {badge.label}
        </Badge>
      ))}
      {hit.channel ? (
        <span className="font-mono text-[12px] text-subtle">{hit.channel}</span>
      ) : null}
      {hit.datetime ? (
        <span className="font-mono text-[12px] text-subtle">{hit.datetime}</span>
      ) : null}
      {trailing}
    </div>
  );
}

export function ResultCard({
  hit,
  variant = "card",
  actions,
  expanded,
  expandedOpen = true,
  trailing,
  className,
}: ResultCardProps) {
  if (variant === "summary") {
    return (
      <div className={cn("flex flex-wrap items-center gap-2", className)}>
        <ResultMeta hit={hit} trailing={trailing} />
      </div>
    );
  }

  const tags = hit.tags ?? [];
  const password = hit.password?.trim();

  return (
    <article
      className={cn(
        "rounded-panel bg-panel px-3.5 py-3 shadow-panel",
        className,
      )}
    >
      <h3 className="line-clamp-2 text-[13px] font-medium text-ink">
        {hit.taskname || "未命名分享"}
      </h3>
      {hit.content ? (
        <p className="mt-1 line-clamp-2 text-[12px] leading-5 text-muted-ink">
          {hit.content}
        </p>
      ) : null}

      <div className="mt-2">
        <ResultMeta hit={hit} />
      </div>

      <div className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1">
        <Link2 className="h-3 w-3 shrink-0 text-subtle" />
        {hit.shareurl ? (
          <a
            href={hit.shareurl}
            target="_blank"
            rel="noreferrer"
            className="min-w-0 max-w-full truncate font-mono text-[12px] text-brand-ink hover:underline"
          >
            {hit.shareurl}
          </a>
        ) : needsSearchResolution(hit) ? (
          <span className="text-[12px] text-muted-ink">
            点击操作后获取真实分享链接
          </span>
        ) : null}
        {password ? (
          <span className="font-mono text-[12px] text-subtle">
            提取码 {password}
          </span>
        ) : null}
      </div>

      {tags.length > 0 ? (
        <div className="mt-1.5 flex flex-wrap gap-1">
          {tags.map((tag) => (
            <span
              key={tag}
              className="rounded bg-line-soft px-1.5 py-0.5 text-[11px] text-muted-ink"
            >
              {tag}
            </span>
          ))}
        </div>
      ) : null}

      {actions ? (
        <div className="mt-2.5 flex flex-wrap items-center gap-1.5">{actions}</div>
      ) : null}

      {expanded ? (
        <Disclosure
          open={expandedOpen}
          label={`${hit.taskname || "分享"}详细信息`}
        >
          {expanded}
        </Disclosure>
      ) : null}
    </article>
  );
}
