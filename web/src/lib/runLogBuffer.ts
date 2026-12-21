/** 运行日志在界面里最多保留的行数，超出时淘汰最旧的行。 */
export const MAX_LOG_LINES = 2000;

export type LogLine = {
  /** 单调递增的行 id；淘汰最旧行后仍然不变，直接用作 React key。 */
  id: number;
  text: string;
};

export function toLogLines(texts: readonly string[], startId = 1): LogLine[] {
  return texts.map((text, index) => ({ id: startId + index, text }));
}

/**
 * 运行日志的双缓冲：
 * - pending 接收 SSE 推来的行，但还没发布到 React state；
 * - lines 是最近一次发布给界面的快照（最多 {@link MAX_LOG_LINES} 行）。
 *
 * 弹窗关着时只往 pending 里攒，不触发根组件重渲染；打开时 flush 一次发布，
 * 既能把成串日志合并成一次 setState，也不会丢掉最后几行。
 */
export class RunLogBuffer {
  private lines: LogLine[] = [];
  private pending: LogLine[] = [];
  private nextId = 1;

  /** 开始新一轮 / 退出登录：清空快照与缓冲，行 id 从 1 重新开始。 */
  reset(): void {
    this.lines = [];
    this.pending = [];
    this.nextId = 1;
  }

  /**
   * 用已落盘的历史日志替换内容（已结束的运行没有 SSE 可订阅）。
   * 历史日志保持原样全量展示，不套用实时流的 MAX_LOG_LINES 截断。
   */
  replace(texts: readonly string[]): void {
    this.pending = [];
    this.nextId = 1;
    this.lines = toLogLines(texts, this.nextId);
    this.nextId += this.lines.length;
  }

  /** 接收一行 SSE 文本；只进 pending，不触发渲染。 */
  push(text: string): void {
    this.pending.push({ id: this.nextId++, text });
    // 弹窗一直关着时 pending 也不能无限上涨：只有最后 MAX 行可能被看到。
    if (this.pending.length > MAX_LOG_LINES) {
      this.pending.splice(0, this.pending.length - MAX_LOG_LINES);
    }
  }

  /** 把 pending 合并进已发布快照；没有新行返回 null，否则返回新的不可变数组。 */
  flush(): LogLine[] | null {
    if (this.pending.length === 0) return null;
    const batch = this.pending;
    this.pending = [];
    const overflow = this.lines.length + batch.length - MAX_LOG_LINES;
    const kept = overflow > 0 ? this.lines.slice(overflow) : this.lines;
    this.lines = kept.concat(batch);
    return this.lines;
  }

  /** 当前已发布的不可变快照（历史日志 replace 后用于初始化 state）。 */
  snapshot(): LogLine[] {
    return this.lines;
  }
}
