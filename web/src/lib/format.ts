const DATE_TIME: Intl.DateTimeFormatOptions = {
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
};

const TIME: Intl.DateTimeFormatOptions = {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
};

function parse(value?: string): Date | null {
  if (!value) return null;
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

/** Local date and time for API timestamps; empty or malformed input renders as "—". */
export function formatDateTime(value?: string): string {
  const date = parse(value);
  return date ? date.toLocaleString("zh-CN", DATE_TIME) : "—";
}

/** Clock-only variant for the same timestamps. */
export function formatTime(value?: string): string {
  const date = parse(value);
  return date ? date.toLocaleTimeString("zh-CN", TIME) : "—";
}

/**
 * 剩余时长的中文写法；后端拿不到速度时（暂停、5 秒内无数据）不给 ETA，
 * 这里返回空串让调用方直接不渲染。
 */
export function formatEta(seconds?: number): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds <= 0) {
    return "";
  }
  const total = Math.max(1, Math.round(seconds));
  if (total < 60) return `${total} 秒`;
  const minutes = Math.floor(total / 60);
  if (minutes < 60) {
    const rest = total % 60;
    return rest > 0 ? `${minutes} 分 ${rest} 秒` : `${minutes} 分`;
  }
  const hours = Math.floor(minutes / 60);
  const restMinutes = minutes % 60;
  return restMinutes > 0 ? `${hours} 小时 ${restMinutes} 分` : `${hours} 小时`;
}
