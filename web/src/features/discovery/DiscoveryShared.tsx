import { createContext, useContext, useId, type ReactNode } from "react";
import { Loader2, RefreshCw } from "lucide-react";
import { motion, useReducedMotion } from "motion/react";
import { Button } from "../../components/ui/button";
import {
  CHOICE_SCALE,
  SPRING_LAYOUT,
  SPRING_PRESS,
} from "../../lib/ease";
import { cn } from "../../lib/utils";

const FilterRowContext = createContext<string | null>(null);

export function FilterChip({
  active,
  children,
  onClick,
}: {
  active: boolean;
  children: ReactNode;
  onClick: () => void;
}) {
  const rowId = useContext(FilterRowContext);
  const reduce = useReducedMotion();

  return (
    <motion.button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      initial={{ transform: "scale(1)" }}
      whileTap={{
        transform: `scale(${reduce ? 1 : CHOICE_SCALE})`,
      }}
      transition={SPRING_PRESS}
      className={cn(
        "relative isolate h-7 shrink-0 whitespace-nowrap rounded-lg border border-transparent px-2.5 text-[12px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand/35",
        active
          ? "border-brand/20 font-medium text-brand-ink"
          : "border-transparent text-muted-ink hover:bg-panel/70 hover:text-ink",
      )}
    >
      {active && rowId ? (
        <motion.span
          aria-hidden="true"
          layoutId={`filter-indicator-${rowId}`}
          transition={reduce ? { duration: 0 } : SPRING_LAYOUT}
          className="absolute inset-0 -z-10 rounded-lg border border-brand/20 bg-panel shadow-sm"
        />
      ) : null}
      <span className="relative z-10 inline-flex items-center">{children}</span>
    </motion.button>
  );
}

export function FilterRow({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  const rowId = useId();

  return (
    <FilterRowContext.Provider value={rowId}>
      <div className="flex min-w-0 items-start gap-2">
        <span className="mt-1.5 w-8 shrink-0 text-[12px] text-subtle">
          {label}
        </span>
        <div className="flex min-w-0 flex-1 gap-1 overflow-x-auto pb-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
          {children}
        </div>
      </div>
    </FilterRowContext.Provider>
  );
}

export function LoadingGrid({ count = 10 }: { count?: number }) {
  return (
    <div
      aria-busy="true"
      className="grid grid-cols-2 gap-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 md:gap-3"
    >
      {Array.from({ length: count }, (_, index) => (
        <div
          key={index}
          className="aspect-[2/3] animate-pulse rounded-xl border border-line bg-line-soft"
        />
      ))}
    </div>
  );
}

export function InlineLoading({ label }: { label: string }) {
  return (
    <div className="flex items-center justify-center gap-2 py-7 text-[12px] text-subtle">
      <Loader2 className="h-3.5 w-3.5 animate-spin" />
      {label}
    </div>
  );
}

export function ErrorNotice({
  message,
  onRetry,
}: {
  message: string;
  onRetry?: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn/25 bg-warn-soft px-3 py-2 text-[12px] text-warn">
      <span>{message}</span>
      {onRetry ? (
        <Button variant="ghost" size="sm" onClick={onRetry}>
          <RefreshCw className="h-3.5 w-3.5" />
          重试
        </Button>
      ) : null}
    </div>
  );
}

export function EmptyNotice({ children }: { children: ReactNode }) {
  return (
    <div className="rounded-lg border border-dashed border-line px-3 py-9 text-center text-[12px] text-subtle">
      {children}
    </div>
  );
}
