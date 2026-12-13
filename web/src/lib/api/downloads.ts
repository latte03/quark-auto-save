import type { DownloadJob } from "../types";
import { post, request } from "./client";

/** `detail` 为真时额外取回 `items[]`（逐文件状态），体积更大。 */
export function getDownloads(detail = false) {
  return request<{ jobs: DownloadJob[] }>(
    `/api/downloads${detail ? "?detail=1" : ""}`,
  );
}

export function pauseDownload(id: string) {
  return post<{ success: boolean }>(
    `/api/downloads/${encodeURIComponent(id)}/pause`,
    {},
  );
}

export function resumeDownload(id: string) {
  return post<{ success: boolean }>(
    `/api/downloads/${encodeURIComponent(id)}/resume`,
    {},
  );
}

export function cancelDownload(id: string) {
  return post<{ success: boolean }>(
    `/api/downloads/${encodeURIComponent(id)}/cancel`,
    {},
  );
}

export function clearDownloads() {
  return post<{ removed: number }>("/api/downloads/clear", {});
}
