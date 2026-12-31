import { useCallback, useEffect, useRef, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  CircleAlert,
  FolderOpen,
  HardDrive,
  Loader2,
  Plus,
} from "lucide-react";
import { getAuthorizedDirs, validateLocalDir, type LocalDirCheck } from "../../lib/api";
import { pickSharedDirectory } from "../../lib/trim";
import { cn } from "../../lib/utils";
import { Button } from "../../components/ui/button";
import { Field, FieldDescription, FieldLabel } from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../../components/ui/select";
import { PageSection } from "../../components/PageSection";
import { useToast } from "../../components/ToastProvider";
import { LocalDirDialog } from "../LocalDirDialog";
import { formatFree } from "./constants";
import { useSettingsSelector } from "./SettingsContext";

export function DownloadSection() {
  const localDownload = useSettingsSelector(
    (value) => value.config.local_download,
  );
  const setConfig = useSettingsSelector((value) => value.setConfig);
  const updateLocalDownload = useSettingsSelector(
    (value) => value.updateLocalDownload,
  );
  const downloadTimezone = useSettingsSelector(
    (value) => value.config.download_timezone,
  );
  const onAdoptDefaults = useSettingsSelector(
    (value) => value.onAdoptDefaults,
  );
  const notify = useToast();
  const [pickingDir, setPickingDir] = useState(false);
  const [checkingDir, setCheckingDir] = useState(false);
  const [dirCheck, setDirCheck] = useState<LocalDirCheck | null>(null);
  const [authorizedDirs, setAuthorizedDirs] = useState<string[]>([]);
  const [authorizedError, setAuthorizedError] = useState("");
  const [loadingAuthorized, setLoadingAuthorized] = useState(false);
  const [dirPickerOpen, setDirPickerOpen] = useState(false);
  const checkSeq = useRef(0);
  // 数字输入保留本地草稿，只在失焦/回车时写回配置，避免每次按键都钳制。
  const [concurrencyText, setConcurrencyText] = useState(
    String(localDownload.concurrency),
  );
  const [minFreeText, setMinFreeText] = useState(
    String(localDownload.min_free_gb),
  );
  const [rateText, setRateText] = useState(
    String(localDownload.rate_limit_mibps ?? 0),
  );
  const [windowText, setWindowText] = useState(
    localDownload.download_window ?? "",
  );
  const [retriesText, setRetriesText] = useState(
    String(localDownload.retries ?? 0),
  );
  const [retryIntervalText, setRetryIntervalText] = useState(
    String(localDownload.retry_interval_seconds ?? 15),
  );
  useEffect(() => {
    setConcurrencyText(String(localDownload.concurrency));
  }, [localDownload.concurrency]);
  useEffect(() => {
    setMinFreeText(String(localDownload.min_free_gb));
  }, [localDownload.min_free_gb]);
  useEffect(() => {
    setRateText(String(localDownload.rate_limit_mibps ?? 0));
  }, [localDownload.rate_limit_mibps]);
  useEffect(() => {
    setWindowText(localDownload.download_window ?? "");
  }, [localDownload.download_window]);
  useEffect(() => {
    setRetriesText(String(localDownload.retries ?? 0));
  }, [localDownload.retries]);
  useEffect(() => {
    setRetryIntervalText(
      String(localDownload.retry_interval_seconds ?? 15),
    );
  }, [localDownload.retry_interval_seconds]);
  // 授权列表回调要读「当前」目录，但 setConfig 的 updater 到下次渲染才执行，
  // 所以在副作用里同步一份 ref，避免拿旧闭包里的值做判断。
  const dirRef = useRef(localDownload.dir);
  useEffect(() => {
    dirRef.current = localDownload.dir;
  }, [localDownload.dir]);

  // 多次校验可能同时在飞（失焦、点授权目录、选目录），只认最新一次的结果。
  const checkDirectory = useCallback(
    async (path: string) => {
      const requestId = ++checkSeq.current;
      const target = path.trim();
      if (!target) {
        setCheckingDir(false);
        setDirCheck(null);
        return;
      }
      setCheckingDir(true);
      try {
        const next = await validateLocalDir(target);
        if (requestId === checkSeq.current) setDirCheck(next);
      } catch (cause) {
        if (requestId === checkSeq.current) {
          setDirCheck(null);
          notify(cause instanceof Error ? cause.message : "目录检查失败", "error");
        }
      } finally {
        if (requestId === checkSeq.current) setCheckingDir(false);
      }
    },
    [notify],
  );

  // adoptIfEmpty 只在初次挂载时使用：之后用户手动选的目录不能被授权列表覆盖。
  const loadAuthorizedDirs = useCallback(
    async (adoptIfEmpty = false) => {
      setLoadingAuthorized(true);
      setAuthorizedError("");
      try {
        const result = await getAuthorizedDirs();
        const paths = result.paths ?? [];
        setAuthorizedDirs(paths);
        if (!adoptIfEmpty || paths.length === 0) return;
        // 已经有目录（手填或之前自动填过）就不再覆盖。
        if (dirRef.current.trim()) return;
        setConfig((prev) => ({
          ...prev,
          local_download: { ...prev.local_download, dir: paths[0] },
        }));
        void checkDirectory(paths[0]);
        onAdoptDefaults();
      } catch (cause) {
        setAuthorizedDirs([]);
        setAuthorizedError(
          cause instanceof Error ? cause.message : "无法读取飞牛授权目录",
        );
      } finally {
        setLoadingAuthorized(false);
      }
    },
    [checkDirectory, onAdoptDefaults, setConfig],
  );

  const handleDirChange = (value: string) => {
    updateLocalDownload("dir", value);
    checkSeq.current += 1;
    setCheckingDir(false);
    setDirCheck(null);
  };

  const commitConcurrency = () => {
    const next = Number.parseInt(concurrencyText, 10);
    if (!Number.isFinite(next)) {
      setConcurrencyText(String(localDownload.concurrency));
      return;
    }
    const clamped = Math.min(8, Math.max(1, next));
    setConcurrencyText(String(clamped));
    updateLocalDownload("concurrency", clamped);
  };

  const commitMinFree = () => {
    const raw = minFreeText.trim();
    const next = raw === "" ? 0 : Number.parseInt(raw, 10);
    if (!Number.isFinite(next)) {
      setMinFreeText(String(localDownload.min_free_gb));
      return;
    }
    const clamped = Math.max(0, next);
    setMinFreeText(String(clamped));
    updateLocalDownload("min_free_gb", clamped);
  };

  const invalidNumber = (message: string, reset: () => void) => {
    notify(message, "warn");
    reset();
  };

  const commitRate = () => {
    const next = Number(rateText.trim());
    if (
      rateText.trim() === "" ||
      !Number.isFinite(next) ||
      next < 0 ||
      next > 10000
    ) {
      invalidNumber(
        "总限速须为 0–10000 的有限数字",
        () => setRateText(String(localDownload.rate_limit_mibps ?? 0)),
      );
      return;
    }
    updateLocalDownload("rate_limit_mibps", next);
  };

  const commitRetries = () => {
    const next = Number(retriesText.trim());
    if (
      retriesText.trim() === "" ||
      !Number.isInteger(next) ||
      next < 0 ||
      next > 20
    ) {
      invalidNumber(
        "重试次数须为 0–20 的整数",
        () => setRetriesText(String(localDownload.retries ?? 0)),
      );
      return;
    }
    updateLocalDownload("retries", next);
  };

  const commitRetryInterval = () => {
    const next = Number(retryIntervalText.trim());
    if (
      retryIntervalText.trim() === "" ||
      !Number.isInteger(next) ||
      next < 1 ||
      next > 600
    ) {
      invalidNumber(
        "重试间隔须为 1–600 的整数",
        () =>
          setRetryIntervalText(
            String(localDownload.retry_interval_seconds ?? 15),
          ),
      );
      return;
    }
    updateLocalDownload("retry_interval_seconds", next);
  };

  const commitWindow = () => {
    const next = windowText.trim();
    if (
      next !== "" &&
      !/^(?:[01]\d|2[0-3]):[0-5]\d-(?:[01]\d|2[0-3]):[0-5]\d$/.test(next)
    ) {
      invalidNumber(
        "下载时段格式应为 HH:MM-HH:MM",
        () => setWindowText(localDownload.download_window ?? ""),
      );
      return;
    }
    setWindowText(next);
    updateLocalDownload("download_window", next);
  };

  const pickDirectory = async () => {
    setPickingDir(true);
    try {
      const dir = await pickSharedDirectory();
      if (!dir) return;
      handleDirChange(dir);
      await checkDirectory(dir);
      void loadAuthorizedDirs();
    } catch (cause) {
      notify(
        cause instanceof Error ? cause.message : "无法打开飞牛目录选择器",
        "warn",
      );
    } finally {
      setPickingDir(false);
    }
  };

  useEffect(() => {
    void loadAuthorizedDirs(true);
  }, [loadAuthorizedDirs]);

  return (
    <PageSection
      id="settings-download"
      title="下载"
      description="任务开启「下载到 NAS」后，云端保存目录里本地没有的文件会拉取到这里；目录须位于存储空间下，且应用用户可写。"
    >
      <div className="space-y-3">
        <div>
          {authorizedError ? (
            <div
              role="alert"
              className="mb-2 flex flex-wrap items-center gap-2 rounded-md bg-danger-soft/60 px-2.5 py-2 text-[12px] text-danger"
            >
              <CircleAlert className="h-3.5 w-3.5 shrink-0" />
              <span className="min-w-0 flex-1">{authorizedError}</span>
              <Button
                variant="ghost"
                size="sm"
                className="h-6 px-1.5 text-[12px] hover:bg-danger-soft hover:text-danger"
                onClick={() => void loadAuthorizedDirs(true)}
              >
                重试
              </Button>
            </div>
          ) : null}
          {loadingAuthorized || authorizedDirs.length > 0 ? (
            <div
              aria-busy={loadingAuthorized}
              className="mb-2 flex flex-wrap items-center gap-1.5 text-[12px] text-muted-ink"
            >
              <span>飞牛已授权</span>
              {loadingAuthorized ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : null}
              {authorizedDirs.map((path) => (
                <button
                  key={path}
                  type="button"
                  aria-pressed={localDownload.dir === path}
                  onClick={() => {
                    handleDirChange(path);
                    void checkDirectory(path);
                  }}
                  className={cn(
                    "max-w-full truncate rounded border px-1.5 py-0.5 font-mono text-[11px] transition-colors",
                    localDownload.dir === path
                      ? "border-brand-ink/30 bg-brand-soft text-brand-ink"
                      : "border-line text-subtle hover:bg-line-soft hover:text-ink",
                  )}
                >
                  {path}
                </button>
              ))}
            </div>
          ) : null}
          <Field>
            <FieldLabel htmlFor="download-dir">默认下载目录</FieldLabel>
            <div className="flex flex-wrap items-center gap-2">
              <Input
                id="download-dir"
                value={localDownload.dir}
                onChange={(event) => handleDirChange(event.target.value)}
                onBlur={() => void checkDirectory(localDownload.dir)}
                className="min-w-0 flex-1 font-mono text-[12px]"
                placeholder="/vol1/1000/Media"
                aria-label="默认下载目录"
              />
              <Button
                variant="secondary"
                size="sm"
                onClick={() => setDirPickerOpen(true)}
              >
                <FolderOpen className="h-3.5 w-3.5" />
                选择目录
              </Button>
              <Button
                variant="ghost"
                size="sm"
                disabled={pickingDir}
                onClick={() => void pickDirectory()}
              >
                {pickingDir ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Plus className="h-3.5 w-3.5" />
                )}
                新增授权
              </Button>
              <Button
                variant="ghost"
                size="sm"
                disabled={checkingDir || !localDownload.dir.trim()}
                onClick={() => void checkDirectory(localDownload.dir)}
              >
                {checkingDir ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <HardDrive className="h-3.5 w-3.5" />
                )}
                检查
              </Button>
            </div>
          </Field>
          {dirCheck ? (
            <div
              className={cn(
                "mt-2 flex items-center gap-1.5 rounded border px-2.5 py-1.5 text-[12px]",
                dirCheck.ok
                  ? "border-ok/30 bg-ok-soft/40 text-ok"
                  : "border-danger/30 bg-danger-soft/40 text-danger",
              )}
            >
              {dirCheck.ok ? (
                <CheckCircle2 className="h-3.5 w-3.5" />
              ) : (
                <AlertTriangle className="h-3.5 w-3.5" />
              )}
              {dirCheck.ok
                ? `目录可写，剩余 ${formatFree(dirCheck.free_bytes)}`
                : dirCheck.message || "目录不可写"}
            </div>
          ) : null}
        </div>
        <div className="grid gap-3 md:grid-cols-2">
          <Field>
            <FieldLabel htmlFor="download-concurrency">并发下载数</FieldLabel>
            <Input
              id="download-concurrency"
              type="number"
              min={1}
              max={8}
              value={concurrencyText}
              onChange={(event) => setConcurrencyText(event.target.value)}
              onBlur={commitConcurrency}
              onKeyDown={(event) => {
                if (event.key === "Enter") event.currentTarget.blur();
              }}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor="download-min-free">最小可用空间 (GB)</FieldLabel>
            <Input
              id="download-min-free"
              type="number"
              min={0}
              value={minFreeText}
              onChange={(event) => setMinFreeText(event.target.value)}
              onBlur={commitMinFree}
              onKeyDown={(event) => {
                if (event.key === "Enter") event.currentTarget.blur();
              }}
            />
            <FieldDescription>低于该值时跳过下载，填 0 表示不检查</FieldDescription>
          </Field>
        </div>
        <div className="grid gap-3 md:grid-cols-3">
          <Field>
            <FieldLabel htmlFor="download-rate">总限速 (MiB/s)</FieldLabel>
            <Input
              id="download-rate"
              type="number"
              min={0}
              max={10000}
              step="any"
              value={rateText}
              onChange={(event) => setRateText(event.target.value)}
              onBlur={commitRate}
              onKeyDown={(event) => {
                if (event.key === "Enter") event.currentTarget.blur();
              }}
            />
            <FieldDescription>所有批次与连接共享；填 0 表示不限速</FieldDescription>
          </Field>
          <Field>
            <FieldLabel htmlFor="download-retries">失败重试次数</FieldLabel>
            <Input
              id="download-retries"
              type="number"
              min={0}
              max={20}
              value={retriesText}
              onChange={(event) => setRetriesText(event.target.value)}
              onBlur={commitRetries}
              onKeyDown={(event) => {
                if (event.key === "Enter") event.currentTarget.blur();
              }}
            />
            <FieldDescription>初次尝试之外额外重试的次数</FieldDescription>
          </Field>
          <Field>
            <FieldLabel htmlFor="download-retry-interval">
              重试间隔 (秒)
            </FieldLabel>
            <Input
              id="download-retry-interval"
              type="number"
              min={1}
              max={600}
              value={retryIntervalText}
              onChange={(event) => setRetryIntervalText(event.target.value)}
              onBlur={commitRetryInterval}
              onKeyDown={(event) => {
                if (event.key === "Enter") event.currentTarget.blur();
              }}
            />
            <FieldDescription>仅普通网络或服务端错误使用</FieldDescription>
          </Field>
        </div>
        <div className="grid gap-3 md:grid-cols-2">
          <Field>
            <FieldLabel htmlFor="download-window">下载时段</FieldLabel>
            <Input
              id="download-window"
              value={windowText}
              placeholder="例如 23:00-07:00；留空表示全天"
              onChange={(event) => setWindowText(event.target.value)}
              onBlur={commitWindow}
              onKeyDown={(event) => {
                if (event.key === "Enter") event.currentTarget.blur();
              }}
            />
            <FieldDescription>
              HH:MM-HH:MM，支持跨午夜，左闭右开；按{" "}
              {downloadTimezone ?? "服务进程本地时区"} 解释。批次开始后不会在时段关闭时中途停止。
            </FieldDescription>
          </Field>
          <Field>
            <FieldLabel htmlFor="download-same-name">同名文件处理</FieldLabel>
            <Select
              value={localDownload.same_name ?? "skip"}
              onValueChange={(value) =>
                updateLocalDownload(
                  "same_name",
                  value as "skip" | "overwrite" | "keep",
                )
              }
            >
              <SelectTrigger id="download-same-name">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="skip">跳过已有文件</SelectItem>
                <SelectItem value="overwrite">覆盖已有文件</SelectItem>
                <SelectItem value="keep">保留并另存为 (N)</SelectItem>
              </SelectContent>
            </Select>
            <FieldDescription>
              保留模式永不覆盖；“同名同大小视为已有”仅是首版启发式，不证明文件内容一致。
            </FieldDescription>
          </Field>
        </div>
      </div>

      <LocalDirDialog
        open={dirPickerOpen}
        initial={localDownload.dir}
        onOpenChange={setDirPickerOpen}
        onSelect={(path) => {
          handleDirChange(path);
          void checkDirectory(path);
          notify(`下载目录已设为 ${path}`, "ok");
        }}
      />
    </PageSection>
  );
}
