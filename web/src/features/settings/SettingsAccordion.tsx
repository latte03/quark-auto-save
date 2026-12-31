import { useId, type ReactNode } from "react";
import { ChevronDown, type LucideIcon } from "lucide-react";
import { cn } from "../../lib/utils";
import { Disclosure } from "../../components/ui/disclosure";

type AccordionTone = "neutral" | "info" | "ok";

const statusTone: Record<AccordionTone, string> = {
  neutral: "bg-panel text-subtle",
  info: "bg-brand-soft text-brand-ink",
  ok: "bg-ok-soft text-ok",
};

const iconTone: Record<"neutral" | "ok", string> = {
  neutral:
    "border border-line bg-panel text-muted-ink group-hover:text-brand-ink",
  ok: "bg-ok-soft text-ok",
};

export function SettingsAccordion({
  title,
  description,
  icon: Icon,
  iconTone: iconAppearance = "neutral",
  status,
  open,
  onToggle,
  trailing,
  children,
}: {
  title: string;
  description: ReactNode;
  icon: LucideIcon;
  iconTone?: "neutral" | "ok";
  status?: {
    label: string;
    tone?: AccordionTone;
    dot?: boolean;
  };
  open: boolean;
  onToggle: () => void;
  trailing?: ReactNode;
  children: ReactNode;
}) {
  const id = useId();
  const triggerId = `${id}-trigger`;
  const panelId = `${id}-panel`;

  return (
    <section
      className={cn(
        "px-3 transition-colors duration-200",
        open ? "bg-line-soft/30" : "bg-transparent",
      )}
    >
      <div className="flex items-center gap-2 py-2.5">
        <button
          id={triggerId}
          type="button"
          aria-expanded={open}
          aria-controls={panelId}
          onClick={onToggle}
          className="group flex min-w-0 flex-1 items-center gap-2.5 rounded-md text-left outline-none focus-visible:ring-2 focus-visible:ring-brand/35"
        >
          <span
            className={cn(
              "flex h-7 w-7 shrink-0 items-center justify-center rounded-md transition-colors",
              iconTone[iconAppearance],
            )}
          >
            <Icon className="h-3.5 w-3.5" strokeWidth={1.8} />
          </span>
          <span className="min-w-0 flex-1">
            <span className="flex flex-wrap items-center gap-1.5">
              <span className="truncate text-[13px] font-medium text-ink">
                {title}
              </span>
              {status ? (
                <span
                  className={cn(
                    "inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-medium",
                    statusTone[status.tone ?? "neutral"],
                    status.dot &&
                      "before:size-1.5 before:rounded-full before:bg-current",
                  )}
                >
                  {status.label}
                </span>
              ) : null}
            </span>
            <span className="mt-0.5 block text-[12px] leading-4 text-muted-ink">
              {description}
            </span>
          </span>
          <ChevronDown
            aria-hidden="true"
            className={cn(
              "h-4 w-4 shrink-0 text-subtle transition-transform duration-[350ms] ease-[cubic-bezier(0.215,0.61,0.355,1)]",
              open && "rotate-180",
            )}
          />
        </button>
        {trailing}
      </div>
      <Disclosure
        open={open}
        id={panelId}
        labelledBy={triggerId}
        className="pb-3"
      >
        <div className="border-t border-line/70 px-0.5 pt-3">{children}</div>
      </Disclosure>
    </section>
  );
}
