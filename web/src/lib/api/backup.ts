import type { AppConfig } from "../types";
import { ApiError, post, request } from "./client";

export type BackupSource = "internal" | "external";

export type BackupSnapshot = {
  source: BackupSource;
  name: string;
  size: number;
  created_at: string;
  redacted: boolean;
  valid: boolean;
  reason?: string;
};

export type BackupStatus = {
  internal_dir: string;
  download_root: string;
  external_dir: string;
  external_available: boolean;
  snapshots: BackupSnapshot[];
  last_auto_restore: BackupSnapshot | null;
};

export type BackupRunResult = {
  snapshots: BackupSnapshot[];
  skipped?: string[];
};

export type BackupRestoreResult = AppConfig & {
  relogin_required?: boolean;
  restart_required?: boolean;
  note?: string;
};

export function getBackupStatus() {
  return request<BackupStatus>("/api/backup");
}

export function runBackup() {
  return post<BackupRunResult>("/api/backup/run", {});
}

export function restoreBackup(source: BackupSource, name: string) {
  return post<BackupRestoreResult>("/api/backup/restore", { source, name });
}

export function importBackup(content: string) {
  return request<BackupRestoreResult>("/api/backup/import", {
    method: "POST",
    body: content,
  });
}

export async function exportBackup() {
  let response: Response;
  try {
    response = await fetch("/api/backup/export", { credentials: "include" });
  } catch {
    throw new ApiError("无法连接服务端，确认后端已启动");
  }
  if (!response.ok) {
    let message = `导出失败 (${response.status})`;
    try {
      const payload = (await response.json()) as { message?: string };
      if (payload.message) message = payload.message;
    } catch {
      // Keep the status-based message when the server did not return JSON.
    }
    throw new ApiError(message, response.status);
  }
  const disposition = response.headers.get("Content-Disposition") ?? "";
  const match = disposition.match(/filename="([^"]+)"/i);
  const filename = match?.[1] ?? "qas-config-backup.json";
  return { blob: await response.blob(), filename };
}
