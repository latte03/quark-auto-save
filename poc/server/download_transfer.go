package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qas-poc/quark"
)

type transferResult int

const (
	transferDone transferResult = iota
	transferSkipped
	transferFailed
	transferInterrupted
)

func (q *downloadQueue) transfer(job *downloadJob, ctx context.Context, item downloadItem) transferResult {
	logRel := item.RelPath
	rel := item.TargetRel
	if rel == "" {
		rel = item.RelPath
	}
	rel, ok := safeRelPath(rel)
	if !ok {
		job.addFailed(fmt.Sprintf("非法路径 %q", logRel))
		return transferFailed
	}
	root := filepath.Clean(job.Root)
	target := filepath.Join(root, rel)
	if target != root && !strings.HasPrefix(target, root+string(os.PathSeparator)) {
		job.addFailed(fmt.Sprintf("路径越界 %q", logRel))
		return transferFailed
	}
	policy := q.currentDownloadPolicy()
	mode := effectiveSameName(job, item, policy)

	// A task-driven batch arrives already judged by judgeLocalCopy (see
	// download_collect.go). Item.Replace carries verify=size decisions while
	// keep still wins over that task-level replacement hint.
	if info, err := os.Stat(target); err == nil && !info.IsDir() && mode != "overwrite" {
		job.addSkipped()
		return transferSkipped
	}
	// A space that gets unmounted while the job runs would send the rest of the
	// batch to the system disk; stopping here keeps the partial files on the
	// real storage space.
	if message := checkStorageMounted(job.Root); message != "" {
		job.fail(message)
		q.logf("✗ %s：%s", logRel, message)
		return transferFailed
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		job.addFailed(fmt.Sprintf("创建目录失败: %v", err))
		return transferFailed
	}
	space, message := q.reserveDownloadSpace(job.Root, item.Size)
	if message != "" {
		job.fail(message)
		q.logf("✗ %s：%s", logRel, message)
		return transferFailed
	}
	defer space.release()
	if ctx.Err() != nil {
		return transferInterrupted
	}

	var size int64
	var err error
	sessionRecovered := false
	for attempt := 0; ; attempt++ {
		var recovered bool
		size, recovered, err = q.downloadWithSessionRecovery(
			job, ctx, item, target, !sessionRecovered,
		)
		sessionRecovered = sessionRecovered || recovered
		if err == nil {
			break
		}
		if ctx.Err() != nil || job.isPaused() || job.isCanceled() || job.aborted.Load() {
			return transferInterrupted
		}
		if isGoneInCloud(err) {
			job.addSkipped()
			q.logf("⤵ 云端条目已不存在，跳过 %s: %v", logRel, err)
			return transferSkipped
		}
		if attempt >= policy.Retries || !isRetryableDownloadError(err, ctx.Err()) {
			break
		}
		delay := downloadRetryDelay(
			err,
			time.Duration(policy.RetryIntervalSeconds)*time.Second,
		)
		q.logf("↻ %s 将在 %s 后重试（%d/%d）：%v",
			logRel, delay.Round(time.Second), attempt+1, policy.Retries, err)
		if waitErr := downloadRetryWait(ctx, delay); waitErr != nil {
			return transferInterrupted
		}
	}
	if err != nil {
		job.addFailed(fmt.Sprintf("%s: %v", logRel, err))
		q.logf("✗ %s：%v", logRel, err)
		return transferFailed
	}
	q.logf("✓ %s（%s）", logRel, formatBytes(size))
	return transferDone
}

// fetchFile downloads into <target>.part with Range resume and renames on
// success. Interrupted transfers keep the .part file for the next attempt.
// onProgress receives the bytes written by this attempt (resumed bytes are
// not counted).
func (q *downloadQueue) fetchFile(ctx context.Context, url, cookie, ua, target string, onProgress func(int64)) (int64, error) {
	part := target + ".part"
	var offset int64
	if info, err := os.Stat(part); err == nil && info.Size() > 0 {
		offset = info.Size()
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("构造请求失败: %w", err)
	}
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	if ua != "" {
		request.Header.Set("User-Agent", ua)
	}
	if offset > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	release, err := q.acquireRequest(ctx)
	if err != nil {
		return 0, fmt.Errorf("等待下载请求预算: %w", err)
	}
	defer release()
	response, err := q.http.Do(request)
	if err != nil {
		return 0, fmt.Errorf("下载失败: %w", sanitizeDownloadRequestError(err))
	}
	defer response.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY
	switch response.StatusCode {
	case http.StatusPartialContent:
		flags |= os.O_APPEND
	case http.StatusOK:
		offset = 0
		flags |= os.O_TRUNC
	case http.StatusRequestedRangeNotSatisfiable:
		if info, statErr := os.Stat(part); statErr == nil && info.Size() > 0 {
			if err := os.Rename(part, target); err == nil {
				return info.Size(), nil
			}
		}
		return 0, fmt.Errorf("下载地址拒绝续传")
	default:
		return 0, &downloadStatusError{
			Op: "下载请求", HTTPStatus: response.StatusCode,
			RetryAfter: retryAfterDuration(response.Header.Get("Retry-After")),
		}
	}

	file, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return 0, fmt.Errorf("写入失败: %w", err)
	}
	body := io.Reader(response.Body)
	body = &throttledReader{ctx: ctx, gate: q.rateGate, reader: body}
	if onProgress != nil {
		body = &progressReader{reader: body, report: onProgress}
	}
	written, copyErr := io.CopyBuffer(file, body, make([]byte, 256*1024))
	closeErr := file.Close()
	if copyErr != nil {
		return offset + written, fmt.Errorf("传输中断，可续传: %w", copyErr)
	}
	if closeErr != nil {
		return offset + written, fmt.Errorf("写入失败: %w", closeErr)
	}
	if err := os.Rename(part, target); err != nil {
		return offset + written, fmt.Errorf("重命名失败: %w", err)
	}
	return offset + written, nil
}

func (q *downloadQueue) logf(format string, args ...any) {
	if q.logger != nil {
		q.logger.Printf(format, args...)
	}
}

// isGoneInCloud reports the Quark answer for a fid that no longer exists
// (code 21001 / HTTP 404), which is what a queue entry looks like once the file
// it points at was replaced or removed.
func isGoneInCloud(err error) bool {
	var apiErr *quark.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == 21001 || apiErr.Status == http.StatusNotFound ||
			apiErr.HTTPStatus == http.StatusNotFound
	}
	return false
}

// progressReader reports bytes as the copy loop consumes them.
type progressReader struct {
	reader io.Reader
	report func(int64)
}

func (p *progressReader) Read(buffer []byte) (int, error) {
	n, err := p.reader.Read(buffer)
	if n > 0 {
		p.report(int64(n))
	}
	return n, err
}
