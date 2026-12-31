import { useCallback, useEffect, useMemo, useState } from "react";
import { resolveSearchResult } from "../../lib/api";
import type { SearchResult } from "../../lib/types";
import {
  needsSearchResolution,
  searchResultKey,
} from "./model";

type ResolutionCacheEntry = {
  value: SearchResult;
  expiresAt: number;
};

const RESOLUTION_TTL_MS = 5 * 60 * 1000;
const resolvedCache = new Map<string, ResolutionCacheEntry>();
const inFlight = new Map<string, Promise<SearchResult>>();

function cachedResolution(hit: SearchResult): SearchResult | null {
  const cached = resolvedCache.get(searchResultKey(hit));
  if (!cached) return null;
  if (cached.expiresAt <= Date.now()) {
    resolvedCache.delete(searchResultKey(hit));
    return null;
  }
  return { ...hit, ...cached.value };
}

export function clearSearchResolutionCache() {
  resolvedCache.clear();
  inFlight.clear();
}

export async function resolveSearchHit(hit: SearchResult): Promise<SearchResult> {
  if (!needsSearchResolution(hit)) return hit;
  const cached = cachedResolution(hit);
  if (cached) return cached;

  const key = searchResultKey(hit);
  const active = inFlight.get(key);
  if (active) return active;

  const request = resolveSearchResult({
    source: "xiageba",
    result_id: hit.result_id!.trim(),
    disk_type: hit.disk_type,
  })
    .then((resolved) => {
      const shareurl = resolved.shareurl?.trim();
      if (!shareurl) throw new Error("下歌吧未返回有效分享链接");
      const merged: SearchResult = {
        ...hit,
        shareurl,
        disk_type: resolved.disk_type || hit.disk_type,
        password: resolved.password || hit.password,
        state: hit.state ?? "ok",
        resolve_required: false,
      };
      resolvedCache.set(key, {
        value: merged,
        expiresAt: Date.now() + RESOLUTION_TTL_MS,
      });
      return merged;
    })
    .finally(() => {
      if (inFlight.get(key) === request) inFlight.delete(key);
    });

  inFlight.set(key, request);
  return request;
}

export function resolutionErrorMessage(cause: unknown): string {
  return cause instanceof Error ? cause.message : "获取分享链接失败";
}

export function useSearchResolver(hit: SearchResult) {
  const key = searchResultKey(hit);
  const [resolved, setResolved] = useState<SearchResult | null>(() =>
    cachedResolution(hit),
  );
  const [resolving, setResolving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setResolved(cachedResolution(hit));
    setError("");
    setResolving(false);
  }, [key]);

  const effective = useMemo<SearchResult>(
    () => (resolved ? { ...hit, ...resolved, resolve_required: false } : hit),
    [hit, resolved],
  );

  const ensureResolved = useCallback(async () => {
    if (!needsSearchResolution(effective)) return effective;
    setResolving(true);
    setError("");
    try {
      const next = await resolveSearchHit(effective);
      setResolved(next);
      return next;
    } catch (cause) {
      setError(resolutionErrorMessage(cause));
      throw cause;
    } finally {
      setResolving(false);
    }
  }, [effective]);

  return { effective, resolving, error, ensureResolved };
}
