import { useCallback, useEffect, useRef, useState } from "react";
import {
  cancelDownload,
  clearDownloads,
  getDownloads,
  pauseDownload,
  resumeDownload,
} from "../../lib/api";
import {
  mergeDownloadDetails,
  sameDownloadJobs,
} from "../../lib/liveSnapshots";
import type { DownloadItem, DownloadJob } from "../../lib/types";
import { useToast } from "../../components/ToastProvider";

const ACTIVE_POLL_MS = 1000;
const IDLE_POLL_MS = 5000;

function isActive(job: DownloadJob) {
  return job.status === "queued" || job.status === "running";
}

function shownInActiveSection(job: DownloadJob) {
  return (
    job.status === "queued" ||
    job.status === "running" ||
    job.status === "paused"
  );
}

export function useDownloadQueue(
  openDetailIds: readonly string[] = [],
  showFinished = false,
) {
  const notify = useToast();
  const [jobs, setJobs] = useState<DownloadJob[]>([]);
  /** 仅 `?detail=1` 才有的逐文件明细，按 job id 缓存，轮询不会冲掉。 */
  const [details, setDetails] = useState<Record<string, DownloadItem[]>>({});
  const [detailBusy, setDetailBusy] = useState<Record<string, boolean>>({});
  const requestSeq = useRef(0);
  // 只有当前确实有展开且可见的明细面板时，轮询才带 `?detail=1`。
  const hasOpenDetail =
    openDetailIds.length > 0 &&
    jobs.some(
      (job) =>
        openDetailIds.includes(job.id) &&
        (showFinished || shownInActiveSection(job)),
    );
  const detailOpenRef = useRef(false);
  detailOpenRef.current = hasOpenDetail;

  const activeJobs = jobs.filter(
    (job) =>
      job.status === "queued" ||
      job.status === "running" ||
      job.status === "paused",
  );
  const finishedJobs = jobs.filter(
    (job) =>
      job.status !== "queued" &&
      job.status !== "running" &&
      job.status !== "paused",
  );
  const running = activeJobs.filter(isActive).length;
  const finishedFailed = finishedJobs.filter(
    (job) => job.status === "failed",
  ).length;
  const finishedCanceled = finishedJobs.filter(
    (job) => job.status === "canceled",
  ).length;

  // 只接受最新一次请求的结果，避免慢响应把新状态（如暂停/继续）覆盖回去；
  // 请求失败或被更新请求取代时返回 null，保留上一次的队列。
  const load = useCallback(async (forceDetail = false) => {
    const requestId = ++requestSeq.current;
    const withDetail = forceDetail || detailOpenRef.current;
    try {
      const result = await getDownloads(withDetail);
      if (requestId !== requestSeq.current) return null;
      const next = result.jobs ?? [];
      setJobs((prev) => (sameDownloadJobs(prev, next) ? prev : next));
      if (withDetail) {
        setDetails((prev) => mergeDownloadDetails(prev, next));
      }
      return next;
    } catch {
      return null;
    }
  }, []);

  // Poll fast while a job is running so the progress bar and speed move,
  // and back off once the queue is idle. Hidden tabs pause; returning to the
  // tab pulls immediately before resuming the serial timeout chain.
  useEffect(() => {
    let timer = 0;
    let stopped = false;
    let ticking = false;
    let pullAgain = false;
    const hidden = () => document.visibilityState === "hidden";
    const clearTimer = () => {
      if (!timer) return;
      window.clearTimeout(timer);
      timer = 0;
    };
    const tick = async () => {
      clearTimer();
      if (stopped || hidden()) return;
      if (ticking) {
        pullAgain = true;
        return;
      }
      ticking = true;
      let next: DownloadJob[] | null = null;
      try {
        do {
          pullAgain = false;
          next = await load();
        } while (
          pullAgain &&
          !stopped &&
          !hidden()
        );
      } finally {
        ticking = false;
      }
      if (stopped || hidden()) return;
      const active = (next ?? []).some(isActive);
      timer = window.setTimeout(
        () => void tick(),
        active ? ACTIVE_POLL_MS : IDLE_POLL_MS,
      );
    };
    const onVisibility = () => {
      if (hidden()) {
        clearTimer();
        return;
      }
      void tick();
    };

    document.addEventListener("visibilitychange", onVisibility);
    void tick();
    return () => {
      stopped = true;
      clearTimer();
      document.removeEventListener("visibilitychange", onVisibility);
      // 卸载后仍在飞的请求不再落状态。
      requestSeq.current += 1;
    };
  }, [load]);

  const control = useCallback(
    async (action: (id: string) => Promise<unknown>, id: string) => {
      try {
        await action(id);
        await load();
      } catch (cause) {
        notify(cause instanceof Error ? cause.message : "操作失败", "error");
      }
    },
    [load, notify],
  );

  const clearFinished = useCallback(async () => {
    try {
      await clearDownloads();
      await load();
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "清空失败", "error");
    }
  }, [load, notify]);

  /**
   * 第一次展开明细时按 `?detail=1` 取一次，之后由轮询续更。服务端还没实现
   * 这个字段时拿不到 `items`，界面按「未提供明细」降级，不报错。
   */
  const loadDetail = useCallback(
    async (id: string) => {
      setDetailBusy((prev) => (prev[id] ? prev : { ...prev, [id]: true }));
      // 展开动作发生在 render 提交之前，强制本次明细请求带 detail=1。
      await load(true);
      setDetails((prev) => (prev[id] ? prev : { ...prev, [id]: [] }));
      setDetailBusy((prev) => {
        if (!prev[id]) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      });
    },
    [load],
  );

  const pause = useCallback(
    (id: string) => control(pauseDownload, id),
    [control],
  );
  const resume = useCallback(
    (id: string) => control(resumeDownload, id),
    [control],
  );
  const cancel = useCallback(
    (id: string) => control(cancelDownload, id),
    [control],
  );

  return {
    jobs,
    details,
    detailBusy,
    loadDetail,
    activeJobs,
    finishedJobs,
    running,
    finishedFailed,
    finishedCanceled,
    pause,
    resume,
    cancel,
    clearFinished,
  };
}
