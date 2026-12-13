import { Badge } from "../../components/ui/badge";

export type QueuePriorityLevel = "high" | "low";

/** 徽标档位：只有高/低需要在队列里标出来；normal、缺失、未知值都不画。 */
export function queuePriorityLevel(
  value?: string | null,
): QueuePriorityLevel | null {
  const normalized = typeof value === "string" ? value.trim().toLowerCase() : "";
  return normalized === "high" || normalized === "low" ? normalized : null;
}

const labels: Record<QueuePriorityLevel, { text: string; title: string }> = {
  high: { text: "高", title: "队列优先级：高（优先出队）" },
  low: { text: "低", title: "队列优先级：低（让位给追更）" },
};

/**
 * 队列里的优先级小徽标。后端（task-20）没暴露 `priority` 时返回空，
 * 队列面板照旧渲染，不加占位。
 */
export function PriorityBadge({ priority }: { priority?: string | null }) {
  const level = queuePriorityLevel(priority);
  if (!level) return null;
  return (
    <Badge variant={level === "high" ? "info" : "neutral"} title={labels[level].title}>
      {labels[level].text}
    </Badge>
  );
}
