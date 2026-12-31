package server

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"qas-poc/quark"
)

type downloadAttemptOutcome struct {
	Size     int64
	NewBytes int64
	Cookie   string
}

var errTransferInterrupted = errors.New("下载已被暂停或取消")

// downloadWithSessionRecovery performs the preflight __puus completion and at
// most one recovery after typed 401/403/412 responses. A recovery re-resolves
// the direct URL and continues from the existing .part/sidecar files.
func (q *downloadQueue) downloadWithSessionRecovery(job *downloadJob, ctx context.Context, item downloadItem, target string, allowRecovery bool) (int64, bool, error) {
	cookie := q.currentSessionCookie(job)
	if job.Client != nil && job.Client.RequiresWebSession() &&
		cookie != "" && !quark.HasPuus(cookie) {
		refreshed, err := q.refreshSession(ctx, cookie)
		if err != nil {
			q.logf("⚠ 网页会话预续签告警: %v", err)
		}
		if !quark.HasPuus(refreshed) {
			if err != nil {
				return 0, false, fmt.Errorf("网页会话续签失败: %w", err)
			}
			return 0, false, errors.New("网页会话续签失败：未取得 __puus")
		}
		cookie = refreshed
	}

	usedRecovery := false
	for recovery := 0; recovery < 2; recovery++ {
		before := cookie
		outcome, err := q.downloadAttempt(job, ctx, item, target, cookie)
		cookie = outcome.Cookie
		if err == nil {
			job.addDone(outcome.Size, outcome.NewBytes)
			return outcome.Size, usedRecovery, nil
		}
		job.dropProgress(outcome.NewBytes)
		if ctx.Err() != nil || job.isPaused() || job.isCanceled() || job.aborted.Load() {
			if ctx.Err() != nil {
				return 0, usedRecovery, ctx.Err()
			}
			return 0, usedRecovery, errTransferInterrupted
		}
		if recovery > 0 || !isSessionStatusError(err) || !allowRecovery {
			return 0, usedRecovery, err
		}

		// A failed file/download response may already rotate __puus, or another
		// concurrent recovery may have installed a newer session. Reuse it
		// without issuing a redundant refresh.
		if cookie != before && quark.HasPuus(cookie) {
			usedRecovery = true
			continue
		}
		usedRecovery = true
		refreshed, refreshErr := q.refreshSession(ctx, cookie)
		if refreshErr != nil {
			q.logf("⚠ 网页会话续签告警: %v", refreshErr)
		}
		if !quark.HasPuus(refreshed) || refreshed == cookie {
			if refreshErr != nil {
				return 0, usedRecovery, fmt.Errorf("%v；网页会话续签失败: %w", err, refreshErr)
			}
			return 0, usedRecovery, fmt.Errorf("%v；网页会话续签未产生新 Cookie", err)
		}
		cookie = refreshed
	}
	return 0, usedRecovery, errors.New("网页会话恢复次数已用尽")
}

func (q *downloadQueue) downloadAttempt(job *downloadJob, ctx context.Context, item downloadItem, target, cookie string) (downloadAttemptOutcome, error) {
	outcome := downloadAttemptOutcome{Cookie: cookie}
	if job.Client == nil {
		return outcome, errors.New("下载客户端未配置")
	}
	attemptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	client := job.Client
	if cookie != "" {
		client = client.WithCookie(cookie)
	}
	links, updates, err := client.DownloadContext(attemptCtx, []string{item.FID})
	if updates != "" {
		cookie = q.adoptSessionUpdate(cookie, updates)
	}
	if latest := q.currentSessionCookie(job); latest != "" {
		cookie = latest
	}
	outcome.Cookie = cookie
	if err != nil {
		return outcome, fmt.Errorf("获取下载地址失败: %w", err)
	}
	if len(links) == 0 || links[0].DownloadURL == "" {
		return outcome, errors.New("未返回下载地址")
	}

	url := links[0].DownloadURL
	ua := client.UserAgent()
	var fileBytes atomic.Int64
	onProgress := func(delta int64) {
		fileBytes.Add(delta)
		job.addProgress(delta)
	}

	var size int64
	if item.Size >= segmentThreshold {
		err = q.fetchSegmented(attemptCtx, url, cookie, ua, target, item.Size, onProgress)
		if errors.Is(err, errRangeUnsupported) {
			removePartialFiles(target)
			size, err = q.fetchFile(attemptCtx, url, cookie, ua, target, onProgress)
		} else if err == nil {
			size = item.Size
		}
	} else {
		size, err = q.fetchFile(attemptCtx, url, cookie, ua, target, onProgress)
	}
	outcome.Size = size
	outcome.NewBytes = fileBytes.Load()
	outcome.Cookie = cookie
	return outcome, err
}
