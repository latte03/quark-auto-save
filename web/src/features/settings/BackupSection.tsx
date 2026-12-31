import { useEffect, useRef, useState } from "react";
import {
  ArchiveRestore,
  Download,
  Save,
  Upload,
} from "lucide-react";
import { AlertStrip } from "../../components/AlertStrip";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { PageSection } from "../../components/PageSection";
import { useToast } from "../../components/ToastProvider";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import {
  exportBackup,
  getBackupStatus,
  importBackup,
  restoreBackup,
  runBackup,
  type BackupRestoreResult,
  type BackupSnapshot,
  type BackupStatus,
} from "../../lib/api";

type PendingAction =
  | { kind: "restore"; snapshot: BackupSnapshot }
  | { kind: "import"; filename: string; content: string };

const MAX_IMPORT_BYTES = 2 * 1024 * 1024;

function formatTime(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  }).format(date);
}

function formatSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MiB`;
}

function snapshotTime(snapshot: BackupSnapshot) {
  return formatTime(snapshot.created_at);
}

function SnapshotGroup({
  title,
  hint,
  snapshots,
  busy,
  onRestore,
}: {
  title: string;
  hint: string;
  snapshots: BackupSnapshot[];
  busy: string | null;
  onRestore: (snapshot: BackupSnapshot) => void;
}) {
  return (
    <section className="space-y-2">
      <div>
        <h3 className="text-[13px] font-semibold text-ink">{title}</h3>
        <p className="mt-0.5 text-[12px] text-muted-ink">{hint}</p>
      </div>
      {snapshots.length === 0 ? (
        <div className="rounded-panel border border-dashed border-line px-3 py-5 text-center text-[12px] text-subtle">
          暂无快照
        </div>
      ) : (
        <div className="overflow-hidden rounded-panel border border-line">
          {snapshots.map((snapshot, index) => (
            <div
              key={`${snapshot.source}-${snapshot.name}`}
              className={[
                "flex flex-wrap items-center gap-x-3 gap-y-1.5 px-3 py-2.5",
                index ? "border-t border-line" : "",
              ].join(" ")}
            >
              <div className="min-w-0 flex-1 basis-56">
                <div className="truncate font-mono text-[12px] text-ink">
                  {snapshot.name}
                </div>
                <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-ink">
                  <span>{snapshotTime(snapshot)}</span>
                  <span>{formatSize(snapshot.size)}</span>
                  <Badge variant={snapshot.redacted ? "info" : "neutral"}>
                    {snapshot.redacted ? "已脱敏" : "完整内部"}
                  </Badge>
                  <Badge variant={snapshot.valid ? "ok" : "danger"}>
                    {snapshot.valid ? "可恢复" : "无效"}
                  </Badge>
                </div>
                {!snapshot.valid && snapshot.reason ? (
                  <div className="mt-1 text-[11px] text-danger">
                    {snapshot.reason}
                  </div>
                ) : null}
              </div>
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={!snapshot.valid || busy !== null}
                onClick={() => onRestore(snapshot)}
              >
                <ArchiveRestore />
                {busy === `restore:${snapshot.source}:${snapshot.name}`
                  ? "恢复中"
                  : "恢复"}
              </Button>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

export function BackupSection() {
  const notify = useToast();
  const inputRef = useRef<HTMLInputElement>(null);
  const [status, setStatus] = useState<BackupStatus | null>(null);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [pending, setPending] = useState<PendingAction | null>(null);

  const refresh = async (reportError = false) => {
    try {
      const next = await getBackupStatus();
      setStatus(next);
      setLoadError("");
    } catch (cause) {
      const message = cause instanceof Error ? cause.message : "加载备份状态失败";
      setLoadError(message);
      if (reportError) notify(message, "error");
    }
  };

  useEffect(() => {
    let active = true;
    void getBackupStatus()
      .then((next) => {
        if (!active) return;
        setStatus(next);
        setLoadError("");
      })
      .catch((cause) => {
        if (!active) return;
        setLoadError(
          cause instanceof Error ? cause.message : "加载备份状态失败",
        );
      });
    return () => {
      active = false;
    };
  }, []);

  const backupNow = async () => {
    setBusy("run");
    try {
      const result = await runBackup();
      await refresh();
      if (result.skipped?.length) {
        notify(`备份完成（${result.skipped.join("；")}）`, "ok");
      } else {
        notify("已创建新的配置快照", "ok");
      }
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "备份失败", "error");
    } finally {
      setBusy(null);
    }
  };

  const download = async () => {
    setBusy("export");
    try {
      const { blob, filename } = await exportBackup();
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = filename;
      anchor.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 0);
      notify("已导出脱敏配置", "ok");
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "导出失败", "error");
    } finally {
      setBusy(null);
    }
  };

  const chooseImport = async (file: File | undefined) => {
    if (!file) return;
    if (!file.name.toLowerCase().endsWith(".json")) {
      notify("只支持导入 .json 备份文件", "error");
      return;
    }
    if (file.size > MAX_IMPORT_BYTES) {
      notify("导入文件不能超过 2 MiB", "error");
      return;
    }
    try {
      setPending({
        kind: "import",
        filename: file.name,
        content: await file.text(),
      });
    } catch {
      notify("读取导入文件失败", "error");
    }
  };

  const finishRestore = (result: BackupRestoreResult) => {
    if (result.relogin_required) {
      notify("配置已恢复，登录凭据已变更，请重新登录", "ok");
    } else if (result.restart_required) {
      notify(
        result.note ?? "配置已恢复；搜索源或插件需要重启应用后生效",
        "ok",
      );
    } else {
      notify("配置已恢复，调度器已重载", "ok");
    }
    // A restore is an exceptional full-configuration change. Reloading fetches
    // the new version, plugin status, next runs, API token and theme baseline.
    window.setTimeout(() => window.location.reload(), 450);
  };

  const confirmPending = async () => {
    if (!pending) return;
    const action = pending;
    if (action.kind === "restore") {
      setBusy(`restore:${action.snapshot.source}:${action.snapshot.name}`);
      try {
        finishRestore(
          await restoreBackup(action.snapshot.source, action.snapshot.name),
        );
      } catch (cause) {
        notify(cause instanceof Error ? cause.message : "恢复失败", "error");
        setBusy(null);
      }
      return;
    }
    setBusy("import");
    try {
      finishRestore(await importBackup(action.content));
    } catch (cause) {
      notify(cause instanceof Error ? cause.message : "导入失败", "error");
      setBusy(null);
    }
  };

  const internal =
    status?.snapshots.filter((item) => item.source === "internal") ?? [];
  const external =
    status?.snapshots.filter((item) => item.source === "external") ?? [];
  const latest = status?.snapshots[0];
  const redactedPending =
    pending?.kind === "import" ||
    (pending?.kind === "restore" && pending.snapshot.redacted);
  const confirmation = pending
    ? {
        title:
          pending.kind === "import"
            ? `导入 ${pending.filename}？`
            : `恢复 ${pending.snapshot.name}？`,
        description: redactedPending
          ? "将用备份替换当前任务与规则。脱敏备份会保留当前 WebUI 登录账号、密码与 Cookie，但搜索源、通知和插件密钥需要重新填写。恢复前会自动创建回退快照。"
          : "将用完整内部备份替换当前配置，包括 WebUI 登录账号、密码与 Cookie。当前会话会立即失效，需要使用快照中的账号重新登录。恢复前会自动创建回退快照。",
      }
    : null;

  return (
    <PageSection
      id="settings-backup"
      title="备份与恢复"
      description="保存和恢复配置快照。外置备份只含 schema 脱敏后的内容；任务分享链接仍属于敏感数据，请妥善保管。"
      action={
        <>
          <Button
            type="button"
            size="sm"
            disabled={busy !== null || !status}
            onClick={() => void backupNow()}
          >
            <Save />
            {busy === "run" ? "备份中" : "立即备份"}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy !== null || !status}
            onClick={() => void download()}
          >
            <Download />
            {busy === "export" ? "导出中" : "导出配置"}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy !== null}
            onClick={() => inputRef.current?.click()}
          >
            <Upload />
            {busy === "import" ? "导入中" : "导入备份"}
          </Button>
          <input
            ref={inputRef}
            className="hidden"
            type="file"
            accept=".json,application/json"
            onChange={(event) => {
              const file = event.currentTarget.files?.[0];
              event.currentTarget.value = "";
              void chooseImport(file);
            }}
          />
        </>
      }
    >
      <div className="space-y-4">
        {loadError ? (
          <AlertStrip
            tone="danger"
            title="无法读取备份状态"
            description={loadError}
            actionLabel="重试"
            onAction={() => void refresh(true)}
          />
        ) : null}

        {status?.last_auto_restore ? (
          <AlertStrip
            tone="ok"
            title="启动时已自动接回配置"
            description={`来源 ${status.last_auto_restore.name}，本次安装的 WebUI 账号密码保持不变。`}
          />
        ) : null}

        {status && !status.external_available ? (
          <AlertStrip
            tone="warn"
            title="外置备份尚不可用"
            description={
              status.download_root
                ? `默认下载目录 ${status.download_root} 当前不可访问，修复挂载后再试。`
                : "先在「下载」里设置默认下载目录；QAS 只会在该真实目录的 .qas/backup 下写入脱敏快照。"
            }
          />
        ) : null}

        <div className="grid gap-3 rounded-panel bg-line-soft px-3.5 py-3 sm:grid-cols-3">
          <div>
            <div className="text-[11px] text-muted-ink">快照数量</div>
            <div className="mt-0.5 text-[14px] font-semibold text-ink">
              {status ? status.snapshots.length : "—"}
            </div>
          </div>
          <div>
            <div className="text-[11px] text-muted-ink">最近快照</div>
            <div className="mt-0.5 text-[13px] font-medium text-ink">
              {latest ? snapshotTime(latest) : "尚无"}
            </div>
          </div>
          <div className="min-w-0">
            <div className="text-[11px] text-muted-ink">外置目录</div>
            <div className="mt-0.5 truncate font-mono text-[12px] text-ink">
              {status?.external_dir || "未配置默认下载目录"}
            </div>
          </div>
        </div>

        <div className="grid gap-4 xl:grid-cols-2">
          <SnapshotGroup
            title="内部完整快照"
            hint="位于数据目录，保留最近 5 份；含完整凭据，仅用于本机回退。"
            snapshots={internal}
            busy={busy}
            onRestore={(snapshot) => setPending({ kind: "restore", snapshot })}
          />
          <SnapshotGroup
            title="外置脱敏快照"
            hint="位于下载根目录的 .qas/backup，保留最近 5 份；适合重装后手动接回任务与规则。"
            snapshots={external}
            busy={busy}
            onRestore={(snapshot) => setPending({ kind: "restore", snapshot })}
          />
        </div>
      </div>

      <ConfirmDialog
        open={pending !== null}
        onOpenChange={(open) => {
          if (!open && busy === null) setPending(null);
        }}
        title={confirmation?.title ?? ""}
        description={confirmation?.description}
        confirmLabel={redactedPending ? "确认恢复" : "替换并恢复"}
        confirmVariant={redactedPending ? "default" : "destructive"}
        onConfirm={confirmPending}
      />
    </PageSection>
  );
}
