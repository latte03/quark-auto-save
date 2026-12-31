package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"qas-poc/quark"
)

// downloadsFileName is the queue file inside the app data directory. It holds
// only the batches that still have work to do: a restart can put those back in
// the queue, while finished batches stay history the UI already showed.
const downloadsFileName = "downloads.json"

// persistInterval is the least time between two writes. A burst of state
// changes must not turn into a burst of disk writes on the NAS storage space,
// and the information an interrupted process loses is only "a few seconds of
// counters" - the partial files on disk are the real progress.
const persistInterval = 5 * time.Second

// downloadPersistFile is the on-disk shape of <appdata>/downloads.json.
// Counters and per-file states are deliberately absent: after a restart the
// .part files are the truth and every item is checked again by the transfer.
type downloadPersistFile struct {
	Jobs []downloadPersistJob `json:"jobs"`
}

type downloadPersistJob struct {
	ID          string                `json:"id"`
	TaskName    string                `json:"task_name"`
	Root        string                `json:"root"`
	Items       []downloadPersistItem `json:"items"`
	Status      string                `json:"status"`
	Overwrite   bool                  `json:"overwrite"`
	Concurrency int                   `json:"concurrency"`
	MinFreeGB   int64                 `json:"min_free_gb"`
	QueuedAt    string                `json:"queued_at"`
	// Priority is always written, unlike the config file where an unset value
	// stays absent: this file is a runtime snapshot, so "what the queue looked
	// like" is worth spelling out. A file from before P1-1 simply lacks the key
	// and loads as normal.
	Priority string `json:"priority"`
	// Done lists the files that were already on disk when the snapshot was
	// taken. A restored batch keeps them in Items so the UI keeps its total, but
	// it must not queue them again: an overwrite batch (refresh=update) would
	// otherwise download everything that finished before the reboot a second
	// time, which after one power loss can be tens of gigabytes.
	Done []string `json:"done,omitempty"`
}

type downloadPersistItem struct {
	Rel     string `json:"rel"`
	Target  string `json:"target,omitempty"`
	FID     string `json:"fid"`
	Size    int64  `json:"size"`
	Replace bool   `json:"replace,omitempty"`
}

// restoreStatus maps a stored status onto the status a restarted process may
// resume from. "running" becomes "queued" because a restart always interrupted
// the transfers; their .part files let them continue. Finished and canceled
// batches are history and return "", meaning "do not restore".
func restoreStatus(status string) string {
	switch status {
	case "queued", "paused":
		return status
	case "running":
		return "queued"
	}
	return ""
}

// attachPersistence binds the queue to path: it restores the batches of the
// previous process and keeps the file in sync afterwards. clientFor builds the
// cloud client of a restored batch, which carries no client of its own.
func (q *downloadQueue) attachPersistence(path string, clientFor func() *quark.Client) {
	if path == "" {
		return
	}
	q.mu.Lock()
	q.persistPath = path
	q.clientFor = clientFor
	if q.persistWake == nil {
		q.persistWake = make(chan struct{}, 1)
	}
	if q.persistStop == nil {
		q.persistStop = make(chan struct{})
	}
	if q.persistDone == nil {
		q.persistDone = make(chan struct{})
	}
	wake, stop, done := q.persistWake, q.persistStop, q.persistDone
	q.mu.Unlock()

	q.restore()
	go q.persistLoop(wake, stop, done)
}

// detachPersistence stops the writer and stores whatever was still pending, so
// a caller that leaves - a test, or a shutdown that is about to return - does
// not keep a goroutine writing into a directory that is already being removed.
// Calling it twice is safe, and a detached queue simply ignores later changes.
func (q *downloadQueue) detachPersistence() {
	q.mu.Lock()
	stop, done := q.persistStop, q.persistDone
	q.persistStop, q.persistDone, q.persistWake = nil, nil, nil
	q.mu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	if done != nil {
		<-done
	}
	q.persistNow()
}

// restore loads the stored batches. Every restored batch goes through the
// normal worker path, which re-runs prepare() (mounted storage space, free
// space) before the first transfer.
func (q *downloadQueue) restore() {
	q.mu.Lock()
	path := q.persistPath
	q.mu.Unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			q.logf("✗ 读取下载队列失败（%s）：%v", path, err)
		}
		return
	}
	var file downloadPersistFile
	if err := json.Unmarshal(data, &file); err != nil {
		// A truncated file must not keep the console from starting.
		q.logf("✗ 解析下载队列失败（%s）：%v，本次从空队列开始", path, err)
		return
	}

	waiting := make([]*downloadJob, 0, len(file.Jobs))
	paused := 0
	now := time.Now()
	q.mu.Lock()
	for _, entry := range file.Jobs {
		if entry.ID == "" {
			continue
		}
		status := restoreStatus(entry.Status)
		if status == "" {
			continue
		}
		if _, exists := q.jobs[entry.ID]; exists {
			continue
		}
		items := make([]downloadItem, 0, len(entry.Items))
		for _, item := range entry.Items {
			items = append(items, downloadItem{
				RelPath: item.Rel, TargetRel: item.Target,
				FID: item.FID, Size: item.Size, Replace: item.Replace,
			})
		}
		if len(items) == 0 {
			continue
		}
		finished := make(map[string]struct{}, len(entry.Done))
		for _, rel := range entry.Done {
			finished[rel] = struct{}{}
		}
		// A file written before P1-1 has no priority: normal, like a task that
		// never chose one.
		priority, _ := quark.NormalizePriority(entry.Priority)
		job := &downloadJob{
			ID:          entry.ID,
			TaskName:    entry.TaskName,
			Root:        entry.Root,
			Items:       items,
			TotalBytes:  batchBytes(items),
			Concurrency: entry.Concurrency,
			MinFreeGB:   entry.MinFreeGB,
			Overwrite:   entry.Overwrite,
			Priority:    priority,
			status:      status,
			queuedAt:    parseQueuedAt(entry.QueuedAt, now),
			restored:    true,
		}
		// Items stays complete (the UI keeps its total), only the pending list is
		// filtered: files the previous process already put on disk are not queued
		// again. The trade-off is deliberate - if the user deleted one of those
		// files while the console was down, this restored batch will not fetch it
		// again; the next task run re-judges it by the task's verify/refresh rule,
		// because the queue's truth is what a task run collected, not the disk.
		job.itemStates = make(map[string]string, len(finished))
		job.pendingItems = make([]downloadItem, 0, len(items))
		// The counters continue where the previous process stopped: files that
		// are already on disk count as done and as transferred bytes. Otherwise
		// a restored batch would restart its progress bar at 0/N and its ETA
		// would pretend the whole batch is still ahead.
		var restoredBytes int64
		for _, item := range items {
			if _, ok := finished[item.RelPath]; ok {
				job.itemStates[item.RelPath] = itemDone
				job.done++
				if item.Size > 0 {
					restoredBytes += item.Size
				}
				continue
			}
			job.pendingItems = append(job.pendingItems, item)
		}
		job.bytes = restoredBytes
		if status == "paused" {
			job.paused.Store(true)
			paused++
		}
		q.jobs[job.ID] = job
		q.order = append(q.order, job.ID)
		if status == "queued" {
			waiting = append(waiting, job)
		}
	}
	q.mu.Unlock()

	for _, job := range waiting {
		q.handToWorker(job)
	}
	if len(waiting) > 0 || paused > 0 {
		q.logf("↻ 已恢复下载队列：重新入队 %d 个批次，暂停 %d 个（%s）", len(waiting), paused, path)
	}
}

func parseQueuedAt(value string, fallback time.Time) time.Time {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed
	}
	return fallback
}

// handToWorker hands a restored batch to the worker. The wake-up never blocks,
// so restoring a file with more batches than the buffer holds cannot stall
// startup; the worker also re-scans the queue state on every pass.
func (q *downloadQueue) handToWorker(job *downloadJob) {
	if job.inQueue.CompareAndSwap(false, true) {
		q.wakeWorker(job)
	}
}

// persistSoon asks the writer to store the queue state. It never blocks the
// caller and it is safe to call on a queue without persistence.
func (q *downloadQueue) persistSoon() {
	q.mu.Lock()
	enabled := q.persistPath != ""
	wake := q.persistWake
	q.mu.Unlock()
	if !enabled || wake == nil {
		return
	}
	q.persistDirty.Store(true)
	select {
	case wake <- struct{}{}:
	default:
	}
}

// persistLoop coalesces changes into at most one write per persistInterval.
// The first write after an idle period happens immediately, so a batch that is
// queued and then killed by a restart is still in the file.
func (q *downloadQueue) persistLoop(wake <-chan struct{}, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(persistInterval)
	defer ticker.Stop()
	var last time.Time
	for {
		select {
		case <-wake:
		case <-ticker.C:
		case <-stop:
			return
		}
		if !q.persistDirty.Swap(false) {
			continue
		}
		// The throttle waits on its own timer instead of sleeping: a caller that
		// detaches must not be held up for up to a full interval.
		if wait := persistInterval - time.Since(last); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-stop:
				timer.Stop()
				return
			}
		}
		q.persistNow()
		last = time.Now()
	}
}

// persistNow writes the queue state. A failed write only costs the next restart
// the batches it could not store: the running queue is not affected.
func (q *downloadQueue) persistNow() {
	q.mu.Lock()
	path := q.persistPath
	entries := make([]downloadPersistJob, 0, len(q.order))
	for _, id := range q.order {
		job, ok := q.jobs[id]
		if !ok {
			continue
		}
		if entry, ok := persistEntry(job); ok {
			entries = append(entries, entry)
		}
	}
	q.mu.Unlock()
	if path == "" {
		return
	}

	payload, err := json.Marshal(downloadPersistFile{Jobs: entries})
	if err != nil {
		q.logf("✗ 序列化下载队列失败：%v", err)
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		q.logf("✗ 创建下载队列目录失败（%s）：%v", dir, err)
		return
	}
	// Write then rename: a crash in the middle must not leave a truncated file
	// that the next start cannot parse.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		q.logf("✗ 写入下载队列失败（%s）：%v", tmp, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		q.logf("✗ 保存下载队列失败（%s）：%v", path, err)
	}
}

// FlushDownloads stores the queue state right away. cmd_serve calls it once the
// HTTP server stopped, so a restart after a graceful shutdown finds the batches
// that were queued in the last seconds - the writer otherwise coalesces writes
// to at most one per persistInterval.
func (s *Server) FlushDownloads() {
	if s == nil || s.downloads == nil {
		return
	}
	s.downloads.persistNow()
}

// persistEntry returns the on-disk form of a batch, or ok=false for batches
// that no longer have work.
func persistEntry(job *downloadJob) (downloadPersistJob, bool) {
	job.mu.Lock()
	defer job.mu.Unlock()
	switch job.status {
	case "queued", "running", "paused":
	default:
		return downloadPersistJob{}, false
	}
	if len(job.Items) == 0 {
		return downloadPersistJob{}, false
	}
	items := make([]downloadPersistItem, 0, len(job.Items))
	done := make([]string, 0, len(job.Items))
	for _, item := range job.Items {
		items = append(items, downloadPersistItem{
			Rel: item.RelPath, Target: item.TargetRel,
			FID: item.FID, Size: item.Size, Replace: item.Replace,
		})
		// "done" and "skipped" both mean the file is on disk: a transfer that
		// wrote it, or one that found it already there. A failed item is never
		// recorded, its partial file must be retried.
		switch job.itemStates[item.RelPath] {
		case itemDone, itemSkipped:
			done = append(done, item.RelPath)
		}
	}
	queuedAt := job.queuedAt
	if queuedAt.IsZero() {
		queuedAt = time.Now()
	}
	priority, _ := quark.NormalizePriority(job.Priority)
	return downloadPersistJob{
		ID:          job.ID,
		TaskName:    job.TaskName,
		Root:        job.Root,
		Items:       items,
		Status:      job.status,
		Overwrite:   job.Overwrite,
		Concurrency: job.Concurrency,
		MinFreeGB:   job.MinFreeGB,
		QueuedAt:    queuedAt.Format(time.RFC3339),
		Done:        done,
		Priority:    priority,
	}, true
}
