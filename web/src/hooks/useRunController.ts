import { useCallback, useEffect, useRef, useState } from "react";
import {
  ApiError,
  getLatestRun,
  getRunLog,
  runStreamUrl,
  startRun,
  startSignin,
} from "../lib/api";
import type { RunView, Task, TasksPayload } from "../lib/types";
import type { Notify } from "../components/ToastProvider";
import { RunLogBuffer, type LogLine } from "../lib/runLogBuffer";

/** SSE 日志的合并发布间隔：把一阵连续输出压成一次 setState。 */
const LOG_FLUSH_INTERVAL_MS = 60;

type RunControllerParams = {
  notify: Notify;
  refreshTasks: () => Promise<TasksPayload>;
  revalidate: () => void;
};

export function useRunController({
  notify,
  refreshTasks,
  revalidate,
}: RunControllerParams) {
  const [running, setRunning] = useState(false);
  const [log, setLog] = useState<LogLine[]>([]);
  const [logLoading, setLogLoading] = useState(false);
  const [logOpen, setLogOpenState] = useState(false);
  const [dryRun, setDryRun] = useState(false);
  const [latestRun, setLatestRun] = useState<RunView | null>(null);

  const streamRef = useRef<EventSource | null>(null);
  const bufferRef = useRef<RunLogBuffer | null>(null);
  const logBuffer = (bufferRef.current ??= new RunLogBuffer());
  const flushTimerRef = useRef<number | null>(null);
  // state 要等渲染后才更新，SSE 回调和 openLog 都需要同步读弹窗状态。
  const logOpenRef = useRef(false);
  // state 要等渲染后才更新，连点两下会同时通过 running 判断，用 ref 做同步锁。
  const runningRef = useRef(false);
  const lastRunRef = useRef<{
    indices: number[];
    write: boolean;
    task?: Task;
    sign?: boolean;
  }>({ indices: [], write: true });

  const cancelFlush = useCallback(() => {
    if (flushTimerRef.current !== null) {
      window.clearTimeout(flushTimerRef.current);
      flushTimerRef.current = null;
    }
  }, []);

  const flushLog = useCallback(() => {
    cancelFlush();
    const next = logBuffer.flush();
    if (next) setLog(next);
  }, [cancelFlush, logBuffer]);

  const scheduleFlush = useCallback(() => {
    // 弹窗关着时不发布，行继续留在 pending 里，打开时由 flushLog 一次放出。
    if (flushTimerRef.current !== null || !logOpenRef.current) return;
    flushTimerRef.current = window.setTimeout(() => {
      flushTimerRef.current = null;
      if (logOpenRef.current) flushLog();
    }, LOG_FLUSH_INTERVAL_MS);
  }, [flushLog]);

  const setLogOpen = useCallback(
    (open: boolean) => {
      logOpenRef.current = open;
      if (open) {
        // 重新打开时立刻显示缓冲里尚未发布的全部行（含 running 时提前 return 的路径）。
        flushLog();
      } else {
        cancelFlush();
      }
      setLogOpenState(open);
    },
    [cancelFlush, flushLog],
  );

  const closeStream = useCallback(() => {
    streamRef.current?.close();
    streamRef.current = null;
    cancelFlush();
  }, [cancelFlush]);

  const releaseRun = useCallback(() => {
    runningRef.current = false;
    setRunning(false);
  }, []);

  const claimRun = useCallback(() => {
    if (runningRef.current) {
      notify("已有任务在运行，等这轮结束", "warn");
      return false;
    }
    runningRef.current = true;
    setRunning(true);
    return true;
  }, [notify]);

  const loadLatest = useCallback(async () => {
    try {
      setLatestRun(await getLatestRun());
    } catch {
      // The list can stay as-is; the next run refresh will reconcile it.
    }
  }, []);

  const attach = useCallback(
    (id: string): boolean => {
      closeStream();
      logBuffer.reset();
      setLog([]);
      runningRef.current = true;
      setRunning(true);
      setLogOpen(true);
      let source: EventSource;
      try {
        source = new EventSource(runStreamUrl(id));
      } catch (cause) {
        releaseRun();
        notify(cause instanceof Error ? cause.message : "无法连接运行日志", "error");
        return false;
      }
      streamRef.current = source;
      source.onmessage = (event) => {
        // 重复 attach 后旧连接即使还有排队事件，也不能写进新一轮的缓冲。
        if (streamRef.current !== source) return;
        if (event.data === "[DONE]") {
          // 先把定时器里攒着的行全部发布，再释放 running / 刷新任务。
          flushLog();
          source.close();
          streamRef.current = null;
          releaseRun();
          void refreshTasks()
            .catch(() => undefined)
            .finally(() => {
              void loadLatest();
            });
          return;
        }
        logBuffer.push(event.data);
        scheduleFlush();
      };
      source.onerror = () => {
        // EventSource reconnects on its own with Last-Event-ID; only a closed
        // stream means it gave up (e.g. 401).
        if (streamRef.current !== source) return;
        if (source.readyState === EventSource.CLOSED) {
          flushLog();
          streamRef.current = null;
          releaseRun();
          revalidate();
        }
      };
      return true;
    },
    [
      closeStream,
      flushLog,
      loadLatest,
      logBuffer,
      notify,
      refreshTasks,
      releaseRun,
      revalidate,
      scheduleFlush,
      setLogOpen,
    ],
  );

  // 409 表示后端已经有一轮在跑：刷新任务并接管那轮的日志。
  const attachRunning = useCallback(() => {
    void refreshTasks()
      .then((payload) => {
        if (payload.running) attach(payload.running);
      })
      .catch(() => undefined);
  }, [attach, refreshTasks]);

  const reset = useCallback(() => {
    closeStream();
    logBuffer.reset();
    logOpenRef.current = false;
    releaseRun();
    setLog([]);
    setLogLoading(false);
    setLogOpenState(false);
    setDryRun(false);
    setLatestRun(null);
  }, [closeStream, logBuffer, releaseRun]);

  const runTasks = useCallback(
    async (indices: number[], write: boolean) => {
      if (!claimRun()) return;
      lastRunRef.current = { indices, write };
      try {
        setDryRun(!write);
        const { run_id } = await startRun(indices, write);
        attach(run_id);
      } catch (cause) {
        releaseRun();
        if (cause instanceof ApiError) {
          notify(cause.message, "error");
          if (cause.status === 409) attachRunning();
          return;
        }
        notify(cause instanceof Error ? cause.message : "启动失败", "error");
      }
    },
    [attach, attachRunning, claimRun, notify, releaseRun],
  );

  const runInline = useCallback(
    async (task: Task): Promise<boolean> => {
      if (!claimRun()) return false;
      try {
        lastRunRef.current = { indices: [], write: false, task };
        setDryRun(true);
        const { run_id } = await startRun([], false, task);
        return attach(run_id);
      } catch (cause) {
        releaseRun();
        if (cause instanceof ApiError) {
          notify(cause.message, "error");
          if (cause.status === 409) attachRunning();
          return false;
        }
        notify(cause instanceof Error ? cause.message : "试运行启动失败", "error");
        return false;
      }
    },
    [attach, attachRunning, claimRun, notify, releaseRun],
  );

  const runSign = useCallback(async () => {
    if (!claimRun()) return;
    try {
      lastRunRef.current = { indices: [], write: true, sign: true };
      setDryRun(false);
      const { run_id } = await startSignin();
      attach(run_id);
    } catch (cause) {
      releaseRun();
      if (cause instanceof ApiError) {
        notify(cause.message, "error");
        if (cause.status === 409) attachRunning();
        return;
      }
      notify(cause instanceof Error ? cause.message : "签到启动失败", "error");
    }
  }, [attach, attachRunning, claimRun, notify, releaseRun]);

  const rerun = useCallback(() => {
    const last = lastRunRef.current;
    if (last.sign) {
      void runSign();
      return;
    }
    if (last.task) {
      void runInline(last.task);
      return;
    }
    void runTasks(last.indices, last.write);
  }, [runInline, runSign, runTasks]);

  const openLog = useCallback(async () => {
    setLogOpen(true);
    // running 时上面已经同步 flush 了缓冲，这里直接显示即可。
    if (runningRef.current) return;
    closeStream();
    logBuffer.reset();
    setLog([]);
    setLogLoading(true);
    try {
      const run = await getLatestRun();
      if (runningRef.current) return;
      setLatestRun(run);
      setDryRun(Boolean(run?.dry));
      if (!run) return;
      if (!run.done) {
        attach(run.id);
        return;
      }
      // 已结束的运行没有 SSE 流可订阅，直接读落盘日志。
      const { lines } = await getRunLog(run.id);
      // 期间可能又起了新运行并接管了日志，别把它的输出覆盖掉。
      if (!runningRef.current) {
        logBuffer.replace(lines);
        setLog(logBuffer.snapshot());
      }
    } catch (cause) {
      if (!runningRef.current) {
        notify(cause instanceof Error ? cause.message : "读取运行记录失败", "error");
      }
    } finally {
      setLogLoading(false);
    }
  }, [attach, closeStream, logBuffer, notify, setLogOpen]);

  useEffect(() => () => closeStream(), [closeStream]);

  return {
    running,
    log,
    logLoading,
    logOpen,
    setLogOpen,
    dryRun,
    latestRun,
    attach,
    reset,
    loadLatest,
    runTasks,
    runInline,
    runSign,
    rerun,
    openLog,
  };
}
