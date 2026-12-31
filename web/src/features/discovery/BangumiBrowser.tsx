import { useEffect, useMemo, useState } from "react";
import {
  getDiscoveryBangumi,
  type DiscoveryBangumiDay,
} from "../../lib/api/discovery";
import {
  EmptyNotice,
  ErrorNotice,
  FilterChip,
  FilterRow,
  LoadingGrid,
} from "./DiscoveryShared";
import {
  currentWeekday,
  discoveryError,
  weekdayLabel,
} from "./model";
import { PosterCard } from "./PosterCard";

export function BangumiBrowser({
  onSearch,
}: {
  onSearch: (keyword: string) => void;
}) {
  const [days, setDays] = useState<DiscoveryBangumiDay[]>([]);
  const [activeDay, setActiveDay] = useState(() => currentWeekday());
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    getDiscoveryBangumi(controller.signal)
      .then((response) => {
        if (controller.signal.aborted) return;
        const nextDays = Array.isArray(response.days) ? response.days : [];
        setDays(nextDays);
        if (
          nextDays.length > 0 &&
          !nextDays.some((day) => day.id === currentWeekday())
        ) {
          setActiveDay(nextDays[0].id);
        }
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

  const selectedDay = useMemo(
    () => days.find((day) => day.id === activeDay) ?? days[0],
    [activeDay, days],
  );
  const items = selectedDay?.items ?? [];

  if (loading && days.length === 0) {
    return <LoadingGrid />;
  }
  if (error && days.length === 0) {
    return (
      <ErrorNotice
        message={error}
        onRetry={() => setReload((value) => value + 1)}
      />
    );
  }
  if (days.length === 0) {
    return <EmptyNotice>暂无番组放送数据</EmptyNotice>;
  }

  return (
    <div className="space-y-3">
      {error ? (
        <ErrorNotice
          message={error}
          onRetry={() => setReload((value) => value + 1)}
        />
      ) : null}
      <FilterRow label="放送">
        {days.map((day) => (
          <FilterChip
            key={day.id}
            active={activeDay === day.id}
            onClick={() => setActiveDay(day.id)}
          >
            {weekdayLabel(day.id)}
            <span className="ml-1 font-mono text-[10px] opacity-60">
              {day.items?.length ?? 0}
            </span>
          </FilterChip>
        ))}
      </FilterRow>

      {items.length === 0 ? (
        <EmptyNotice>该日暂无放送番组</EmptyNotice>
      ) : (
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 md:gap-3">
          {items.map((item) => (
            <PosterCard
              key={item.id}
              title={item.name}
              subtitle={item.airDate ? `${item.airDate} 开播` : undefined}
              image={item.image}
              score={item.score}
              onSelect={() => onSearch(item.name)}
            />
          ))}
        </div>
      )}
    </div>
  );
}
