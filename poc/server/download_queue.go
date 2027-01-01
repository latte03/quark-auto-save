package server

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"qas-poc/notify"
	"qas-poc/quark"
)

type downloadItem struct {
	RelPath   string
	TargetRel string
	FID       string
	Size      int64
	Replace   bool
}

// Per-file states of the detailed view. "pending" is the state of an item the
// worker has not finished yet, including one that was interrupted by a pause.
const (
	itemPending = "pending"
	itemDone    = "done"
	itemSkipped = "skipped"
	itemFailed  = "failed"

	// downloadHistoryWindow is the number of finished batches kept for the UI.
	// Active batches never count against it.
	downloadHistoryWindow = 20

	// execute clamps one batch to this many files at once. A segmented file may
	// open segmentCountLarge Range workers, so this bounds both active and idle
	// connections while leaving the download scheduling untouched.
	downloadMaxConcurrentFiles = 8
	// Batches are downloaded by a small pool of workers; each worker runs one
	// batch and a batch keeps its own per-file concurrency above. Two workers
	// avoid a second task waiting behind a paused/slow one without flooding the
	// NAS uplink. QAS_DOWNLOAD_WORKERS can tune it (1 restores serial batches).
	defaultDownloadWorkers     = 2
	maxDownloadWorkers         = 8
	downloadWorkersEnv         = "QAS_DOWNLOAD_WORKERS"
	defaultDownloadMaxRequests = 24
	maxDownloadRequestBudget   = 128
	downloadRequestsEnv        = "QAS_DOWNLOAD_MAX_REQUESTS"
)

// downloadItemView is one file of a batch, only returned in the detailed view.
type downloadItemView struct {
	Rel   string `json:"rel"`
	FID   string `json:"fid"`
	Size  int64  `json:"size"`
	State string `json:"state"`
}

// downloadJob is one task's local download batch; it moves through
// queued -> running -> done/failed and keeps counters for the UI.
type downloadJob struct {
	ID          string
	TaskName    string
	Root        string
	Items       []downloadItem
	TotalBytes  int64
	Concurrency int
	MinFreeGB   int64
	Overwrite   bool
	Client      *quark.Client
	// Priority orders this batch against the other waiting batches:
	// "high"/"normal"/"low". Enqueue stores the canonical form, so an empty or
	// misspelled value never survives into the queue.
	Priority string

	mu       sync.Mutex
	status   string
	done     int
	failed   int
	skipped  int
	bytes    int64
	pending  int64
	speed    int64
	speedAt  time.Time
	speedWin int64
	lastRead time.Time
	message  string
	// failureKind is the stable classification of the first file-level error;
	// message remains the full human-readable text shown in the UI.
	failureKind string
	started     time.Time
	finished    time.Time

	// OnFinish runs once the job reaches a terminal status.
	OnFinish func(status string)

	aborted          atomic.Bool
	paused           atomic.Bool
	canceled         atomic.Bool
	inQueue          atomic.Bool
	yielded          atomic.Bool
	finishedNotified atomic.Bool
	inflight         atomic.Int64

	// processing is guarded by mu; it is true while the queue worker owns the
	// job, so Resume can tell "still winding down" from "queued for a new run".
	processing bool

	ctx          context.Context
	cancel       context.CancelFunc
	pendingItems []downloadItem

	// itemStates remembers how each file of the batch ended, so the detailed
	// view can show it; guarded by mu.
	itemStates map[string]string
	// queuedAt orders batches in the persisted queue file.
	queuedAt time.Time
	// restored marks a batch the previous process left in downloads.json, so a
	// failure at startup can say that it left the restore queue.
	restored bool
}

type downloadJobView struct {
	ID         string `json:"id"`
	TaskName   string `json:"task_name"`
	Root       string `json:"root"`
	Status     string `json:"status"`
	Total      int    `json:"total"`
	Done       int    `json:"done"`
	Failed     int    `json:"failed"`
	Skipped    int    `json:"skipped"`
	Bytes      int64  `json:"bytes"`
	TotalBytes int64  `json:"total_bytes"`
	Speed      int64  `json:"speed"`
	ETASeconds int64  `json:"eta_seconds,omitempty"`
	QueuePos   int    `json:"queue_pos,omitempty"`
	// Priority is omitted for a normal batch - that is what the UI shows by
	// default - so only the exceptions need a badge.
	Priority string `json:"priority,omitempty"`
	Message  string `json:"message,omitempty"`
	// FailureKind is internal incident metadata and is not exposed by the API.
	FailureKind string `json:"-"`
	StartedAt   string `json:"started_at,omitempty"`
	FinishedAt  string `json:"finished_at,omitempty"`
	// Items is filled only for GET /api/downloads?detail=1; the plain list view
	// keeps its old shape so existing clients do not grow a large payload.
	Items []downloadItemView `json:"items,omitempty"`
}

type downloadQueue struct {
	mu     sync.Mutex
	jobs   map[string]*downloadJob
	order  []string
	queue  chan *downloadJob
	logger *log.Logger
	http   *http.Client
	// workers is the size of the batch-level pool created at startup.
	workers int

	// inflight holds the dedup key (see fileKey) of every file a transfer is
	// writing right now, whichever batch owns it; guarded by mu. Without it a
	// second batch could start on the same target between the moment a batch
	// became terminal and the moment its last goroutine returns.
	inflight map[string]struct{}
	// persistence state, see download_persist.go; guarded by mu where noted.
	persistPath  string
	persistWake  chan struct{}
	persistStop  chan struct{}
	persistDone  chan struct{}
	persistDirty atomic.Bool
	clientFor    func() *quark.Client
	// claimGate brackets the queued -> processing handoff with the server's
	// maintenance read lock, so config restore cannot race a new batch claim.
	claimGate func() func()

	// requestSem is the process-wide in-flight budget for download data
	// requests (fetchSpan/fetchFile), not an OS socket count.
	requestSem   chan struct{}
	maxInflight  int
	budgetOnce   sync.Once
	policyMu     sync.RWMutex
	policy       downloadPolicy
	minFreeGB    int64
	rateGate     *rateGate
	windowTimer  *time.Timer
	reservations map[string]int64

	// Session state is shared by every job in this queue. Cookie strings are
	// opaque secrets and must never be included in logs or errors.
	sessionMu         sync.Mutex
	sessionCookie     string
	refreshFlights    map[string]*sessionRefreshCall
	refreshCookie     func(context.Context, string) (string, error)
	onCookieRefreshed func(oldCookie, newCookie string)

	// alerts pushes the event-granularity notifications of a finished batch.
	// alerts.go binds it at startup and run_exec re-binds it before every run, so
	// a batch that ends after the run summary was pushed still reports; nil means
	// "no event alerts".
	alerts *notify.Emitter
}

func newDownloadQueue(logger *log.Logger) *downloadQueue {
	return newDownloadQueueWithWorkers(logger, configuredDownloadWorkers())
}

// newDownloadQueueWithWorkers builds a queue with a bounded batch-level worker
// pool. Each worker picks one runnable batch at a time, so paused/queued batches
// never hold a slot; within a batch execute() still bounds file concurrency and
// fetchSegmented() its Range concurrency (all existing knobs unchanged).
func newDownloadQueueWithWorkers(logger *log.Logger, workers int) *downloadQueue {
	if workers < 1 {
		workers = 1
	}
	if workers > maxDownloadWorkers {
		workers = maxDownloadWorkers
	}
	maxInflight := configuredDownloadMaxRequests()
	queue := &downloadQueue{
		jobs:           map[string]*downloadJob{},
		queue:          make(chan *downloadJob, 32),
		logger:         logger,
		workers:        workers,
		requestSem:     make(chan struct{}, maxInflight),
		maxInflight:    maxInflight,
		refreshFlights: make(map[string]*sessionRefreshCall),
		rateGate:       newRateGate(),
		reservations:   map[string]int64{},
		http: &http.Client{
			Transport: &http.Transport{
				ResponseHeaderTimeout: 30 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				// Idle pooling is intentionally no larger than the in-flight
				// request budget. This is pool tuning, not a connection cap.
				MaxIdleConns:        maxInflight,
				MaxIdleConnsPerHost: maxInflight,
			},
		},
	}
	queue.refreshCookie = func(ctx context.Context, cookie string) (string, error) {
		return quark.RefreshWebSession(ctx, queue.http, cookie)
	}
	for worker := 0; worker < workers; worker++ {
		go queue.worker()
	}
	return queue
}

// configuredDownloadWorkers reads QAS_DOWNLOAD_WORKERS. Missing, malformed or
// out-of-range values fall back to the safe default; the upper bound keeps a
// misconfiguration from spawning an unbounded pool.
func configuredDownloadWorkers() int {
	raw := strings.TrimSpace(os.Getenv(downloadWorkersEnv))
	if raw == "" {
		return defaultDownloadWorkers
	}
	workers, err := strconv.Atoi(raw)
	if err != nil || workers < 1 {
		return defaultDownloadWorkers
	}
	if workers > maxDownloadWorkers {
		return maxDownloadWorkers
	}
	return workers
}

func (q *downloadQueue) Enqueue(job *downloadJob) string {
	q.mu.Lock()
	items := job.Items
	original := len(items)
	var blocked []blockedFile
	if len(items) > 0 {
		// Two batches writing the same target truncate each other's .part file
		// and rename a broken file into place, so an entry another batch has not
		// finished yet is dropped here - before it can reach the disk.
		policy := q.currentDownloadPolicy()
		if policy.SameName == "keep" && !job.Overwrite {
			// keep resolves concrete suffixed names at transfer time. Two queued
			// batches may therefore legitimately have the same base name.
		} else {
			items, blocked = q.filterAvailableLocked(job.Root, items)
		}
		if len(items) == 0 {
			q.mu.Unlock()
			q.logBlocked(job.TaskName, blocked, original, 0)
			return ""
		}
		job.mu.Lock()
		job.Items = items
		job.TotalBytes = batchBytes(items)
		job.mu.Unlock()
	}
	// A second run of the same task while its batch is still waiting would
	// otherwise show up as its own job and race the first one for the same
	// files; fold the new items into the queued batch instead.
	if existing := q.queuedJobForLocked(job); existing != nil {
		// Absorbing under q.mu keeps two concurrent enqueues from adding the
		// same file to the same batch: the filter above only sees Items that
		// are already committed.
		existing.absorb(items)
		q.mu.Unlock()
		q.logBlocked(job.TaskName, blocked, original, len(items))
		q.persistSoon()
		return existing.ID
	}
	job.ID = fmt.Sprintf("dl-%d", time.Now().UnixNano())
	job.mu.Lock()
	job.status = "queued"
	job.queuedAt = time.Now()
	// Canonical form: the queue sorts and reports exactly three values, so an
	// empty priority must not become a fourth one.
	job.Priority, _ = quark.NormalizePriority(job.Priority)
	job.pendingItems = append([]downloadItem(nil), job.Items...)
	job.mu.Unlock()
	q.jobs[job.ID] = job
	q.order = append(q.order, job.ID)
	q.mu.Unlock()
	q.logBlocked(job.TaskName, blocked, original, len(items))
	job.inQueue.Store(true)
	q.persistSoon()
	q.wakeWorker(job)
	return job.ID
}

// SetClaimGate installs the maintenance guard used before a batch is claimed.
func (q *downloadQueue) SetClaimGate(gate func() func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.claimGate = gate
}

// HasActive includes queued, running, and claimed-but-not-yet-spawned batches.
// A paused batch has no active transfer and may survive a config restore.
func (q *downloadQueue) HasActive() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.inflight) > 0 {
		return true
	}
	for _, job := range q.jobs {
		job.mu.Lock()
		active := job.processing || job.status == "queued" || job.status == "running"
		job.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

// wakeWorker nudges the worker that a batch may be runnable. The batch rides
// along only because the callers and the old tests expect the wake-up there; the
// batch that actually runs is chosen from the queue state, because a higher
// priority batch may be waiting too. A full buffer may drop the nudge safely: a
// full buffer means the worker is busy, and it re-scans the queue state after
// every batch it runs.
func (q *downloadQueue) wakeWorker(job *downloadJob) {
	q.mu.Lock()
	queue := q.queue
	q.mu.Unlock()
	select {
	case queue <- job:
	default:
		// Nobody is waiting for this exact signal; the picker reads the state.
		if job != nil {
			job.inQueue.Store(false)
		}
	}
}

// itemFinished reports whether a file of a batch was already dealt with, so
// another batch may take it over: "done" and "skipped" mean the file is on disk,
// "failed" means this batch will not retry it.
func itemFinished(state string) bool {
	switch state {
	case itemDone, itemSkipped, itemFailed:
		return true
	}
	return false
}

// blockedFile is one entry Enqueue refused, remembered together with the batch
// that is still working on it so the log line can name it.
type blockedFile struct {
	rel   string
	owner string
	state string
}

// logBlocked explains every dropped entry. A user who queued twelve episodes
// and got nine downloads must be able to tell from the log what happened to the
// other three and which batch is responsible.
func (q *downloadQueue) logBlocked(taskName string, blocked []blockedFile, original, accepted int) {
	if len(blocked) == 0 {
		return
	}
	for _, entry := range blocked {
		if entry.owner == "" {
			q.logf("⚠ 跳过 %s：同名文件正在其它批次中传输", entry.rel)
			continue
		}
		q.logf("⚠ 跳过 %s：已由批次 %s 处理（状态 %s）", entry.rel, entry.owner, entry.state)
	}
	q.logf("⤵ 下载批次 %s：%d 个文件中 %d 个已在其它批次中，本次实际使用 %d 个",
		taskName, original, len(blocked), accepted)
}

// fileKey is the dedup identity of a queued file: its absolute target path, so
// two batches that reach the same file through different task roots collide.
// It mirrors the path transfer() writes to, so "same key" really means "same
// .part file".
func fileKey(root, rel string) (string, bool) {
	clean, ok := safeRelPath(rel)
	if !ok {
		return "", false
	}
	return filepath.Clean(filepath.Join(filepath.Clean(root), clean)), true
}

// activeClaim is the batch that still owes a file, as reported by the skip log.
type activeClaim struct {
	jobID string
	state string
}

// activeClaimsLocked maps the files unfinished batches still have to transfer
// onto their owner. Files a batch already finished are left out on purpose: an
// overwrite batch (refresh=update) is allowed to take such a file over, and
// dropping it forever would make "重下这一集" impossible.
// The caller holds q.mu.
func (q *downloadQueue) activeClaimsLocked() map[string]activeClaim {
	claims := map[string]activeClaim{}
	for _, id := range q.order {
		job, ok := q.jobs[id]
		if !ok {
			continue
		}
		switch job.currentStatus() {
		case "done", "failed", "canceled":
			continue
		}
		job.mu.Lock()
		root := job.Root
		for _, item := range job.Items {
			state := job.itemStates[item.RelPath]
			if itemFinished(state) {
				continue
			}
			key, ok := fileKey(root, item.RelPath)
			if !ok {
				continue
			}
			if _, taken := claims[key]; !taken {
				claims[key] = activeClaim{jobID: job.ID, state: itemPending}
			}
		}
		job.mu.Unlock()
	}
	return claims
}

// filterAvailableLocked drops the entries another batch still owes or is writing
// right now, and reports them with their owner. The caller holds q.mu.
func (q *downloadQueue) filterAvailableLocked(root string, items []downloadItem) ([]downloadItem, []blockedFile) {
	claims := q.activeClaimsLocked()
	kept := make([]downloadItem, 0, len(items))
	var blocked []blockedFile
	for _, item := range items {
		key, ok := fileKey(root, item.RelPath)
		if !ok {
			// An unusable path is rejected by transfer with its own message.
			kept = append(kept, item)
			continue
		}
		if claim, busy := claims[key]; busy {
			blocked = append(blocked, blockedFile{rel: item.RelPath, owner: claim.jobID, state: claim.state})
			continue
		}
		if _, busy := q.inflight[key]; busy {
			// A reservation can outlive the status of its batch for a moment (a
			// failing batch keeps the last transfers running), so the owner is
			// looked up instead of being reported as anonymous.
			owner, state := q.ownerOfLocked(key)
			blocked = append(blocked, blockedFile{rel: item.RelPath, owner: owner, state: state})
			continue
		}
		kept = append(kept, item)
	}
	return kept, blocked
}

// ownerOfLocked names the batch that still owes the file behind key and reports
// the state it is in. The caller holds q.mu.
func (q *downloadQueue) ownerOfLocked(key string) (string, string) {
	for _, id := range q.order {
		job, ok := q.jobs[id]
		if !ok {
			continue
		}
		job.mu.Lock()
		root := job.Root
		for _, item := range job.Items {
			itemKey, ok := fileKey(root, item.RelPath)
			if !ok || itemKey != key {
				continue
			}
			state := job.itemStates[item.RelPath]
			if itemFinished(state) {
				continue
			}
			job.mu.Unlock()
			return job.ID, itemPending
		}
		job.mu.Unlock()
	}
	return "", ""
}

// ownerOfFile is the unguarded entry point for the transfer loop's own skip log.
func (q *downloadQueue) ownerOfFile(root, rel string) (string, string) {
	key, ok := fileKey(root, rel)
	if !ok {
		return "", ""
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.ownerOfLocked(key)
}

// claimFile reserves a file for one transfer and reports false when another
// batch is writing it right now. The check at take time closes the window
// between "was filtered when queued" and "worker starts it".
func (q *downloadQueue) claimFile(root, rel string) (string, bool) {
	key, ok := fileKey(root, rel)
	if !ok {
		// An unusable path is rejected by transfer with its own message.
		return "", true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.inflight == nil {
		q.inflight = map[string]struct{}{}
	}
	if _, busy := q.inflight[key]; busy {
		return "", false
	}
	q.inflight[key] = struct{}{}
	return key, true
}

func (q *downloadQueue) releaseFile(key string) {
	if key == "" {
		return
	}
	q.mu.Lock()
	delete(q.inflight, key)
	q.mu.Unlock()
}

// batchBytes sums the sizes of a batch; a single unknown size makes the total
// unknown, because the UI divides by it to show progress.
func batchBytes(items []downloadItem) int64 {
	var total int64
	for _, item := range items {
		if item.Size <= 0 {
			return 0
		}
		total += item.Size
	}
	return total
}

// queuedJobForLocked returns the not-yet-started job of the same task and root
// that new items should join. The caller holds q.mu.
func (q *downloadQueue) queuedJobForLocked(job *downloadJob) *downloadJob {
	for _, id := range q.order {
		existing, ok := q.jobs[id]
		if !ok || existing.TaskName != job.TaskName || existing.Root != job.Root {
			continue
		}
		if existing.currentStatus() != "queued" {
			continue
		}
		return existing
	}
	return nil
}

// absorb appends the items of a follow-up run to a job that has not started
// yet, so one task keeps one batch in the UI.
func (j *downloadJob) absorb(items []downloadItem) {
	if len(items) == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Items = append(j.Items, items...)
	j.pendingItems = append(j.pendingItems, items...)
	if j.TotalBytes <= 0 {
		return
	}
	// Byte totals only make sense while every item carries its size.
	for _, item := range items {
		if item.Size <= 0 {
			j.TotalBytes = 0
			return
		}
		j.TotalBytes += item.Size
	}
}

func (q *downloadQueue) get(id string) *downloadJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.jobs[id]
}

// ClearFinished forgets jobs that already ended so the queue stops listing
// them. Queued, running and paused jobs stay.
func (q *downloadQueue) ClearFinished() int {
	q.mu.Lock()
	kept := q.order[:0]
	removed := 0
	for _, id := range q.order {
		job, ok := q.jobs[id]
		if !ok {
			continue
		}
		switch job.currentStatus() {
		case "queued", "running", "paused":
			kept = append(kept, id)
		default:
			delete(q.jobs, id)
			removed++
		}
	}
	q.order = kept
	q.mu.Unlock()
	if removed > 0 {
		q.persistSoon()
	}
	return removed
}

// Pause interrupts in-flight transfers and stops new ones; partial data stays
// on disk so Resume continues where it stopped.
func (q *downloadQueue) Pause(id string) bool {
	job := q.get(id)
	if job == nil {
		return false
	}
	switch job.currentStatus() {
	case "queued", "running":
		job.pause()
		q.persistSoon()
		return true
	}
	return false
}

func (q *downloadQueue) Resume(id string) bool {
	job := q.get(id)
	if job == nil || !job.isPaused() || job.isCanceled() {
		return false
	}
	// The worker may still be winding down after the pause; it observes the
	// cleared flag itself (see settle) and continues the same run, so only
	// enqueue when no worker owns the job.
	if job.clearPause() {
		q.persistSoon()
		return true
	}
	if job.inQueue.CompareAndSwap(false, true) {
		q.wakeWorker(job)
	}
	q.persistSoon()
	return true
}

func (q *downloadQueue) Cancel(id string) bool {
	job := q.get(id)
	if job == nil {
		return false
	}
	status := job.currentStatus()
	if status == "done" || status == "failed" || status == "canceled" {
		return false
	}
	job.canceled.Store(true)
	job.cancelRun()
	if status != "running" {
		job.markFinished("canceled")
		q.finishJob(job, "canceled")
		// A queued batch canceled before the worker picks it never reaches
		// drain's retire call. Enter the same terminal history path here.
		q.retire(job)
	}
	q.persistSoon()
	return true
}

func (q *downloadQueue) worker() {
	for token := range q.queue {
		// The waking batch only says "something may be runnable": which batch
		// actually runs is decided from the queue state, because a higher
		// priority batch may have arrived while this one waited.
		if token != nil {
			token.inQueue.Store(false)
		}
		q.drain()
	}
}

// drain runs batches chosen from the shared queue until nothing is runnable.
// Every worker runs its own drain loop; nextQueuedJob() claims the chosen batch
// atomically so two workers can never own the same batch. A paused or queued
// batch is not runnable and never holds up the batches behind it.
func (q *downloadQueue) drain() {
	for {
		job := q.nextQueuedJob()
		if job == nil {
			return
		}
		q.run(job)
		// Per-transfer defers release each file reservation before wait.Wait()
		// returns; do not bulk-delete here, because another worker may already
		// have picked this yielded batch again and claimed one of its files.
		q.persistSoon()
		q.retire(job)
	}
}

// nextQueuedJob atomically claims the best runnable batch: highest priority
// first, enqueue order inside one priority. Claiming sets processing while
// holding q.mu, so a second worker sees the batch as owned and cannot run it.
// Paused, running, canceled and already-owned batches are skipped.
func (q *downloadQueue) nextQueuedJob() *downloadJob {
	q.mu.Lock()
	gate := q.claimGate
	q.mu.Unlock()
	if gate != nil {
		release := gate()
		defer release()
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if allowed, window := q.inDownloadWindow(); !allowed {
		q.markWindowWaitingLocked(window)
		q.scheduleWindowWakeLocked()
		return nil
	}
	for {
		var best *downloadJob
		bestRank := 0
		for _, id := range q.order {
			job, ok := q.jobs[id]
			if !ok {
				continue
			}
			job.mu.Lock()
			runnable := job.status == "queued" &&
				!job.processing &&
				!job.paused.Load() &&
				!job.canceled.Load() &&
				!job.aborted.Load()
			rank := quark.PriorityRank(job.Priority)
			job.mu.Unlock()
			if !runnable {
				continue
			}
			if best == nil || rank > bestRank {
				best, bestRank = job, rank
			}
		}
		if best == nil {
			return nil
		}
		best.mu.Lock()
		// Pause/Cancel may have raced us between the eligibility check above
		// and this lock. Re-check before claiming (retry the scan if it changed);
		// run() will also observe a pause that arrives right after this point.
		if best.status != "queued" || best.paused.Load() || best.canceled.Load() || best.aborted.Load() {
			best.mu.Unlock()
			continue
		}
		best.processing = true
		best.mu.Unlock()
		q.clearWindowWait(best)
		best.inQueue.Store(false)
		return best
	}
}

// retire keeps a batch that ended in the list (the UI shows recent history) and
// drops the oldest ended ones once their history grows past the display window.
// Only terminal batches move to the tail as the newest history; queued/running
// batches, including one that yielded or paused, keep their place so a later
// batch of the same priority cannot overtake them. Active batches do not count
// against the history window.
func (q *downloadQueue) retire(job *downloadJob) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if job != nil && terminalDownloadStatus(job.currentStatus()) {
		kept := q.order[:0]
		for _, id := range q.order {
			if id == job.ID {
				continue
			}
			kept = append(kept, id)
		}
		q.order = append(kept, job.ID)
	}
	q.pruneFinishedLocked()
}

// terminalDownloadStatus reports whether a batch has permanently left the
// runnable queue. Paused, queued and running batches are still active.
func terminalDownloadStatus(status string) bool {
	switch status {
	case "done", "failed", "canceled":
		return true
	}
	return false
}

// pruneFinishedLocked drops the oldest terminal batches until at most
// downloadHistoryWindow remain. Active entries are kept in their original
// order, and terminal entries keep their oldest-to-newest tail order.
func (q *downloadQueue) pruneFinishedLocked() {
	finished := 0
	for _, id := range q.order {
		if old, ok := q.jobs[id]; ok && terminalDownloadStatus(old.currentStatus()) {
			finished++
		}
	}
	drop := finished - downloadHistoryWindow
	if drop <= 0 {
		return
	}
	kept := q.order[:0]
	for _, id := range q.order {
		old, ok := q.jobs[id]
		if !ok {
			continue
		}
		if drop > 0 && terminalDownloadStatus(old.currentStatus()) {
			delete(q.jobs, id)
			drop--
			continue
		}
		kept = append(kept, id)
	}
	q.order = kept
}

func (q *downloadQueue) Snapshot() []downloadJobView {
	return q.snapshot(false)
}

// SnapshotDetail is the ?detail=1 form: same jobs, plus the per-file states and
// the same counters, so one page can expand a batch without a second request.
func (q *downloadQueue) SnapshotDetail() []downloadJobView {
	return q.snapshot(true)
}

func (q *downloadQueue) snapshot(detail bool) []downloadJobView {
	q.mu.Lock()
	defer q.mu.Unlock()
	// queue_pos is the 1-based place in the order the worker takes batches:
	// priority first, enqueue order inside one priority. Both snapshot paths run
	// through this loop, so the plain list and ?detail=1 can never disagree.
	waiting := make([]string, 0, len(q.order))
	for _, id := range q.order {
		job, ok := q.jobs[id]
		if !ok {
			continue
		}
		switch job.currentStatus() {
		case "queued", "running", "paused":
			waiting = append(waiting, id)
		}
	}
	rank := make(map[string]int, len(waiting))
	for _, id := range waiting {
		rank[id] = q.priorityRankLocked(id)
	}
	// Stable: equal priorities keep the enqueue order of q.order.
	sort.SliceStable(waiting, func(i, j int) bool {
		return rank[waiting[i]] > rank[waiting[j]]
	})
	position := make(map[string]int, len(waiting))
	for index, id := range waiting {
		position[id] = index + 1
	}
	views := make([]downloadJobView, 0, len(q.order))
	for _, id := range q.order {
		job, ok := q.jobs[id]
		if !ok {
			continue
		}
		view := job.viewWithItems(detail)
		view.QueuePos = position[id]
		views = append(views, view)
	}
	for i, j := 0, len(views)-1; i < j; i, j = i+1, j-1 {
		views[i], views[j] = views[j], views[i]
	}
	return views
}

// priorityRankLocked weighs one queued batch for the ordering above. The caller
// holds q.mu.
func (q *downloadQueue) priorityRankLocked(id string) int {
	job, ok := q.jobs[id]
	if !ok {
		return 0
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	return quark.PriorityRank(job.Priority)
}

func (j *downloadJob) currentStatus() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status
}

func (j *downloadJob) setStatus(status string) {
	j.mu.Lock()
	j.status = status
	j.mu.Unlock()
}

func (j *downloadJob) fail(message string) {
	j.mu.Lock()
	if j.status != "failed" {
		j.status = "failed"
	}
	if j.message == "" {
		j.message = message
	}
	if j.failureKind == "" {
		j.failureKind = downloadFailureFingerprint(message)
	}
	j.mu.Unlock()
	j.aborted.Store(true)
	j.cancelRun()
}

func (j *downloadJob) addDone(bytes int64, inflight int64) {
	j.mu.Lock()
	j.done++
	j.bytes += bytes
	j.pending -= inflight
	if j.pending < 0 {
		j.pending = 0
	}
	j.mu.Unlock()
}

// addProgress counts bytes arriving in the current transfer and derives a
// one-second-window speed for the UI.
func (j *downloadJob) addProgress(delta int64) {
	if delta <= 0 {
		return
	}
	now := time.Now()
	j.mu.Lock()
	j.pending += delta
	j.lastRead = now
	if j.speedAt.IsZero() {
		j.speedAt = now
	}
	j.speedWin += delta
	if elapsed := now.Sub(j.speedAt); elapsed >= time.Second {
		j.speed = int64(float64(j.speedWin) / elapsed.Seconds())
		j.speedAt = now
		j.speedWin = 0
	}
	j.mu.Unlock()
}

// dropProgress removes bytes from a transfer that failed; the partial file
// stays on disk for the next attempt but is not reported as downloaded.
func (j *downloadJob) dropProgress(inflight int64) {
	if inflight <= 0 {
		return
	}
	j.mu.Lock()
	j.pending -= inflight
	if j.pending < 0 {
		j.pending = 0
	}
	j.mu.Unlock()
}

func (j *downloadJob) addSkipped() {
	j.mu.Lock()
	j.skipped++
	j.mu.Unlock()
}

func (j *downloadJob) addFailed(message string) {
	j.addFailedWithKind("", message)
}

func (j *downloadJob) addFailedWithKind(kind, message string) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = downloadFailureFingerprint(message)
	}
	j.mu.Lock()
	j.failed++
	if j.message == "" {
		j.message = message
	}
	if j.failureKind == "" {
		j.failureKind = kind
	}
	j.mu.Unlock()
}

func (j *downloadJob) isPaused() bool   { return j.paused.Load() }
func (j *downloadJob) isCanceled() bool { return j.canceled.Load() }

func (j *downloadJob) pause() {
	j.paused.Store(true)
	j.setStatus("paused")
	j.cancelRun()
}

// clearPause lifts the paused flag and reports whether the queue worker still
// owns the job; when it does, the worker continues instead of a second run
// being queued.
func (j *downloadJob) clearPause() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.paused.Store(false)
	j.status = "queued"
	j.finished = time.Time{}
	return j.processing
}

// settle records how one execute pass ended. It reports "resume" when a pause
// was lifted before the pass wound down, so the same worker keeps going, and
// "yield" when a higher priority batch took the slot at a file boundary.
func (j *downloadJob) settle() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	// A yield is the decision of the pass that just ended; clear it on every
	// path so a later pass never acts on a stale request.
	yielded := j.yielded.Swap(false)
	status := "done"
	switch {
	case j.canceled.Load():
		status = "canceled"
	case j.paused.Load():
		status = "paused"
	case j.aborted.Load():
		status = "failed"
	case yielded && len(j.pendingItems) > 0:
		status = "yield"
	case len(j.pendingItems) > 0:
		status = "resume"
	}
	if status == "yield" {
		// Back to the queue, not paused: the unfinished files stay in
		// pendingItems and the worker re-picks the batch once the higher
		// priority one is done.
		j.status = "queued"
		j.finished = time.Time{}
		j.processing = false
		return status
	}
	if status != "resume" {
		j.status = status
		if status != "paused" {
			j.finished = time.Now()
		}
		j.processing = false
	}
	return status
}

// remainingCount reports how many files of the batch are still waiting to start.
func (j *downloadJob) remainingCount() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.pendingItems)
}

// preferHigher reports whether a waiting batch outranks job. Only "queued"
// batches count: a paused one waits for the user, so it must not interrupt a
// running batch.
func (q *downloadQueue) preferHigher(job *downloadJob) bool {
	job.mu.Lock()
	rank := quark.PriorityRank(job.Priority)
	job.mu.Unlock()

	q.mu.Lock()
	defer q.mu.Unlock()
	for _, id := range q.order {
		other, ok := q.jobs[id]
		if !ok || other == job || other.currentStatus() != "queued" {
			continue
		}
		other.mu.Lock()
		otherRank := quark.PriorityRank(other.Priority)
		owned := other.processing
		other.mu.Unlock()
		// A batch the worker still owns is finishing its previous pass, exactly
		// like in nextQueuedJob: it cannot take the slot yet, so it must not
		// trigger a yield either (that would bounce the running batch forever).
		if owned {
			continue
		}
		if otherRank > rank {
			return true
		}
	}
	return false
}

func (j *downloadJob) attachContext(ctx context.Context, cancel context.CancelFunc) {
	j.mu.Lock()
	j.ctx = ctx
	j.cancel = cancel
	j.mu.Unlock()
}

func (j *downloadJob) cancelRun() {
	j.mu.Lock()
	if j.cancel != nil {
		j.cancel()
	}
	j.mu.Unlock()
}

func (j *downloadJob) nextPending() (downloadItem, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.pendingItems) == 0 {
		return downloadItem{}, false
	}
	item := j.pendingItems[0]
	j.pendingItems = j.pendingItems[1:]
	return item, true
}

func (j *downloadJob) requeue(item downloadItem) {
	j.mu.Lock()
	j.pendingItems = append(j.pendingItems, item)
	j.mu.Unlock()
}

// requeueFront puts an item back at the head: a yield keeps the batch's file
// order, because the item it hands back was the next one to start.
func (j *downloadJob) requeueFront(item downloadItem) {
	j.mu.Lock()
	j.pendingItems = append([]downloadItem{item}, j.pendingItems...)
	j.mu.Unlock()
}

func (j *downloadJob) markFinished(status string) {
	j.mu.Lock()
	j.status = status
	if status != "paused" && status != "queued" && status != "running" {
		j.finished = time.Now()
	}
	j.processing = false
	j.mu.Unlock()
}

func (j *downloadJob) notifyFinish(status string) {
	if j.finishedNotified.Swap(true) {
		return
	}
	if j.OnFinish != nil {
		j.OnFinish(status)
	}
}

// bindAlerts installs the event-alert configuration on the queue. The queue owns
// the one emitter of the process: the first call (at startup, see alerts.go)
// creates it, later calls (one per run) only refresh the configuration, so two
// emitters can never push the same event and the dedup memory survives.
//
// The emitter merges events that arrive close together (several batches of a
// run finishing within the batch window) into one message. An emitter created
// before a window is configured keeps that window until the process restarts.
func (q *downloadQueue) bindAlerts(sender *notify.Sender, cfg notify.Config) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.alerts == nil {
		q.alerts = notify.NewBatchedEmitter(sender, cfg, notifyBatchQuiet, notifyBatchMaxWait)
		return
	}
	q.alerts.Rebind(cfg)
}

func (q *downloadQueue) alertEmitter() *notify.Emitter {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.alerts
}

// finishJob marks a batch terminal, runs its OnFinish callback and raises the
// event alert of that outcome. It is the single exit for a terminal status, so
// a cancel or a failure path cannot forget the alert.
func (q *downloadQueue) finishJob(job *downloadJob, status string) {
	job.notifyFinish(status)
	q.raiseEvent(job, status)
}

// raiseEvent pushes the event alert of one terminal batch: download_done,
// download_failed and - when the batch failed because the storage space is
// below the reserved threshold - disk_low. A canceled batch pushes nothing: the
// user stopped it on purpose.
func (q *downloadQueue) raiseEvent(job *downloadJob, status string) {
	emitter := q.alertEmitter()
	if emitter == nil {
		return
	}
	view := job.view()
	switch status {
	case "done":
		content := ""
		if view.Done > 0 {
			content = downloadDoneBody(view)
		}
		emitter.EmitAlert(context.Background(), notify.Alert{
			Event:   notify.EventDownloadDone,
			Key:     job.ID,
			Content: content,
			Success: &notify.SuccessNotice{
				Category:    "download",
				Target:      downloadJobTarget(view),
				Label:       downloadJobLabel(view),
				Count:       view.Done,
				Bytes:       view.Bytes,
				Occurrences: 1,
				RecoveryTargets: []string{
					downloadStorageTarget(view),
				},
			},
		})
	case "failed":
		if reason := diskLowReason(view.Message); reason != "" {
			emitter.EmitAlert(context.Background(), notify.Alert{
				Event:       notify.EventDiskLow,
				Key:         job.ID,
				Content:     diskLowBody(view, reason),
				IncidentKey: downloadStorageTarget(view),
				Fingerprint: "disk_low",
				Label:       downloadJobLabel(view),
			})
			if emitter.Enabled(notify.EventDiskLow) {
				return
			}
		}
		fingerprint := strings.TrimSpace(view.FailureKind)
		if fingerprint == "" {
			fingerprint = downloadFailureFingerprint(view.Message)
		}
		emitter.EmitAlert(context.Background(), notify.Alert{
			Event:       notify.EventDownloadFailed,
			Key:         job.ID,
			Content:     downloadFailedBody(view),
			IncidentKey: downloadJobTarget(view),
			Fingerprint: fingerprint,
			Label:       downloadJobLabel(view),
		})
	}
}

func downloadJobTarget(view downloadJobView) string {
	if taskName := strings.TrimSpace(view.TaskName); taskName != "" {
		return "download:" + taskName
	}
	if root := strings.TrimSpace(view.Root); root != "" {
		return "download:" + root
	}
	return "download:" + strings.TrimSpace(view.ID)
}

func downloadStorageTarget(view downloadJobView) string {
	root := strings.TrimSpace(view.Root)
	if root == "" {
		root = strings.TrimSpace(view.TaskName)
	}
	if root == "" {
		root = strings.TrimSpace(view.ID)
	}
	return "storage:" + root
}

func downloadJobLabel(view downloadJobView) string {
	if label := strings.TrimSpace(view.TaskName); label != "" {
		return label
	}
	if label := strings.TrimSpace(view.Root); label != "" {
		return label
	}
	return strings.TrimSpace(view.ID)
}

func downloadFailureFingerprint(message string) string {
	message = strings.TrimSpace(message)
	lower := strings.ToLower(message)
	switch {
	case message == "":
		return "unknown"
	case strings.Contains(message, diskLowMarker):
		return "disk_low"
	case strings.HasPrefix(message, "非法路径 "):
		return "invalid_path"
	case strings.HasPrefix(message, "路径越界 "):
		return "path_escape"
	case strings.Contains(message, "创建目录失败"):
		return "create_directory_failed"
	case strings.Contains(message, "获取下载地址失败"):
		return "resolve_download_url"
	case strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "access is denied") ||
		strings.Contains(message, "拒绝访问"):
		return "permission_denied"
	case strings.Contains(lower, "being used by another process"):
		return "file_in_use"
	case strings.Contains(lower, "no space left") ||
		strings.Contains(lower, "not enough space") ||
		strings.Contains(lower, "drive is full"):
		return "disk_write_no_space"
	case strings.Contains(lower, "read-only file system"):
		return "read_only"
	case strings.Contains(lower, "no such file or directory") ||
		strings.Contains(lower, "cannot find the file"):
		return "path_not_found"
	case strings.Contains(lower, "timeout") || strings.Contains(message, "超时"):
		return "network_timeout"
	case strings.Contains(lower, "eof"):
		return "network_eof"
	case strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "dial tcp"):
		return "network_connection"
	}
	if status := downloadFailureHTTPStatus(message); status != "" {
		return "http_" + status
	}
	if stripped := downloadFailureCause(message); stripped != message {
		return stripped
	}
	return message
}

func downloadFailureCause(message string) string {
	if index := strings.Index(message, ": "); index > 0 {
		if cause := strings.TrimSpace(message[index+2:]); cause != "" {
			return cause
		}
	}
	return message
}

func downloadFailureHTTPStatus(message string) string {
	lower := strings.ToLower(message)
	for _, marker := range []string{"http ", "http:", "status=", "status ", "status code ", "error ", "code "} {
		offset := 0
		for {
			index := strings.Index(lower[offset:], marker)
			if index < 0 {
				break
			}
			cursor := offset + index + len(marker)
			for cursor < len(lower) && (lower[cursor] < '0' || lower[cursor] > '9') {
				cursor++
			}
			end := cursor
			for end < len(lower) && lower[end] >= '0' && lower[end] <= '9' {
				end++
			}
			if end-cursor == 3 && lower[cursor] >= '4' && lower[cursor] <= '5' {
				return lower[cursor:end]
			}
			offset = offset + index + len(marker)
		}
	}
	return ""
}

// diskLowMarker is the opening of the message ensureFreeSpace returns
// (download_fs.go). The event layer must not change the queue core, so the
// space check stays where it is and its message is recognized here; the test
// TestDiskLowReasonMatchesEnsureFreeSpace fails if that wording changes.
const diskLowMarker = "可用空间不足"

// diskLowReason reports the available-space message when a batch failed because
// the storage space was below the reserved threshold.
func diskLowReason(message string) string {
	if strings.Contains(message, diskLowMarker) {
		return message
	}
	return ""
}

// downloadDoneBody describes a finished batch. The counters come from the same
// view the UI shows, so a push and the queue panel never disagree.
func downloadDoneBody(view downloadJobView) string {
	var body strings.Builder
	fmt.Fprintf(&body, "任务：%s\n目录：%s\n完成 %d，跳过 %d", view.TaskName, view.Root, view.Done, view.Skipped)
	if view.Failed > 0 {
		fmt.Fprintf(&body, "，失败 %d", view.Failed)
	}
	if view.Bytes > 0 {
		fmt.Fprintf(&body, "\n已下载：%s", formatBytes(view.Bytes))
	}
	return body.String()
}

// downloadFailedBody describes a failed batch together with its reason.
func downloadFailedBody(view downloadJobView) string {
	reason := view.Message
	if reason == "" {
		reason = "未知原因，详见运行日志"
	}
	var body strings.Builder
	fmt.Fprintf(&body, "任务：%s\n目录：%s\n原因：%s", view.TaskName, view.Root, reason)
	if view.Done > 0 || view.Failed > 0 {
		fmt.Fprintf(&body, "\n完成 %d，失败 %d", view.Done, view.Failed)
	}
	return body.String()
}

// diskLowBody says what to do about a full storage space.
func diskLowBody(view downloadJobView, reason string) string {
	return fmt.Sprintf("任务：%s\n目录：%s\n%s\n请清理空间或调低「最小剩余空间」后重试", view.TaskName, view.Root, reason)
}

func (j *downloadJob) view() downloadJobView { return j.viewWithItems(false) }

// viewWithItems builds the JSON view. detail adds the per-file states that
// GET /api/downloads?detail=1 exposes; it is skipped for the plain list because
// a big batch would otherwise repeat its whole file list on every poll.
func (j *downloadJob) viewWithItems(detail bool) downloadJobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	view := downloadJobView{
		ID:          j.ID,
		TaskName:    j.TaskName,
		Root:        j.Root,
		Status:      j.status,
		Total:       len(j.Items),
		Done:        j.done,
		Failed:      j.failed,
		Skipped:     j.skipped,
		Bytes:       j.bytes + j.pending,
		TotalBytes:  j.TotalBytes,
		Message:     j.message,
		FailureKind: j.failureKind,
	}
	// Speed is only meaningful while bytes are flowing; a stalled transfer
	// must not keep showing the last sample.
	if j.status == "running" && !j.lastRead.IsZero() && time.Since(j.lastRead) < 5*time.Second {
		view.Speed = j.speed
	}
	// A remaining time derived from a speed that was not shown would be a guess,
	// so it is only offered together with a trustworthy speed.
	if view.Speed > 0 && view.TotalBytes > 0 {
		if remaining := view.TotalBytes - view.Bytes; remaining > 0 {
			view.ETASeconds = int64(math.Ceil(float64(remaining) / float64(view.Speed)))
		}
	}
	// A normal batch is the default and gets no badge.
	if priority, _ := quark.NormalizePriority(j.Priority); priority != quark.PriorityNormal {
		view.Priority = priority
	}
	if detail {
		view.Items = make([]downloadItemView, 0, len(j.Items))
		for _, item := range j.Items {
			state := j.itemStates[item.RelPath]
			if state == "" {
				state = itemPending
			}
			view.Items = append(view.Items, downloadItemView{
				Rel:   item.RelPath,
				FID:   item.FID,
				Size:  item.Size,
				State: state,
			})
		}
	}
	if !j.started.IsZero() {
		view.StartedAt = j.started.Format(time.RFC3339)
	}
	if !j.finished.IsZero() {
		view.FinishedAt = j.finished.Format(time.RFC3339)
	}
	return view
}

// setItemState records how one file of the batch ended. It is called from the
// execute loop, which is the only place that knows a transfer's outcome; the
// transfer itself stays unaware of the view.
func (j *downloadJob) setItemState(rel, state string) {
	j.mu.Lock()
	if j.itemStates == nil {
		j.itemStates = map[string]string{}
	}
	j.itemStates[rel] = state
	j.mu.Unlock()
}

func (j *downloadJob) setItemTarget(rel, target string) {
	j.mu.Lock()
	for index := range j.Items {
		if j.Items[index].RelPath == rel {
			j.Items[index].TargetRel = target
		}
	}
	for index := range j.pendingItems {
		if j.pendingItems[index].RelPath == rel {
			j.pendingItems[index].TargetRel = target
		}
	}
	j.mu.Unlock()
}

// itemStateOf maps a transfer outcome onto the detailed view state.
func itemStateOf(result transferResult) string {
	switch result {
	case transferDone:
		return itemDone
	case transferSkipped:
		return itemSkipped
	case transferFailed:
		return itemFailed
	}
	// Interrupted: the item goes back to the queue and runs again on resume.
	return itemPending
}

// logRestoredFailure tells the user that a batch the previous process left in
// the queue is gone now: a finished batch is dropped from downloads.json, so the
// only way back is a new task run. Without this line a storage space that is not
// mounted yet at boot looks like a queue that silently vanished.
func (q *downloadQueue) logRestoredFailure(job *downloadJob) {
	if !job.restored {
		return
	}
	q.logf("✗ 恢复的下载批次 %s 已从待恢复队列移除，需重新运行任务才会再次入队", job.TaskName)
}

// claimStart marks the job as owned by the worker and reports whether it must
// bail out because it was paused while still queued. The pause check and the
// processing handoff share one critical section: a concurrent Resume either
// sees processing == false (and enqueues) or observes the cleared pause.
func (j *downloadJob) claimStart() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.processing = true
	if j.started.IsZero() {
		j.started = time.Now()
	}
	// Canceled jobs fall through so run() can record that terminal status.
	if !j.paused.Load() || j.canceled.Load() {
		return false
	}
	j.status = "paused"
	j.processing = false
	return true
}

func (q *downloadQueue) run(job *downloadJob) {
	if job.claimStart() {
		return
	}
	if job.isCanceled() {
		job.markFinished("canceled")
		q.finishJob(job, "canceled")
		return
	}

	job.mu.Lock()
	job.status = "running"
	job.mu.Unlock()

	if message := q.prepare(job); message != "" {
		job.fail(message)
		q.logf("✗ 下载 %s：%s", job.TaskName, message)
		q.logRestoredFailure(job)
		job.markFinished("failed")
		q.finishJob(job, "failed")
		return
	}
	// A batch restored from downloads.json carries no cloud client: it is built
	// from the cookie the console has now, or the batch fails visibly instead of
	// panicking on a nil client in the transfer.
	if job.Client == nil {
		job.Client = q.resolveClient()
	}
	if job.Client == nil {
		message := "未配置 Cookie，无法继续下载：请在设置里填写 Cookie 后重试"
		job.fail(message)
		q.logf("✗ 下载 %s：%s", job.TaskName, message)
		q.logRestoredFailure(job)
		job.markFinished("failed")
		q.finishJob(job, "failed")
		return
	}

	q.logf("⬇ 开始下载 %s：%d 个文件 → %s", job.TaskName, len(job.Items), job.Root)
	for {
		ctx, cancel := context.WithCancel(context.Background())
		job.attachContext(ctx, cancel)
		// A resume during the previous pass left the status at "queued"; the
		// job is executing again, so flip it back for the UI.
		job.mu.Lock()
		job.status = "running"
		job.mu.Unlock()
		q.execute(job, ctx)
		cancel()

		switch outcome := job.settle(); outcome {
		case "resume":
			continue
		case "yield":
			// 让位（P1-1）：高优先级批次在等，当前文件已经传完，剩下的文件回队列。
			// 这不是暂停，用户不需要任何操作，worker 会在高优先级批次结束后再来挑。
			q.logf("⏭ %s 让位：更高优先级的批次在等待，剩余 %d 个文件稍后继续",
				job.TaskName, job.remainingCount())
			return
		case "paused":
			q.logf("⏸ 已暂停 %s（进度已保存，可继续）", job.TaskName)
			return
		case "done":
			view := job.view()
			q.logf("⬇ 下载结束 %s：完成 %d，跳过 %d，失败 %d，%s",
				job.TaskName, view.Done, view.Skipped, view.Failed, formatBytes(view.Bytes))
			q.finishJob(job, "done")
			return
		default:
			q.finishJob(job, outcome)
			return
		}
	}
}

// prepare validates the job's target before any transfer starts.
func (q *downloadQueue) prepare(job *downloadJob) string {
	if message := localRootValidator(job.Root); message != "" {
		return message
	}
	// Creating a missing folder must not fake a storage space: when /vol2 is
	// not mounted, MkdirAll would put the whole download on the system disk.
	if message := checkStorageMounted(job.Root); message != "" {
		return message
	}
	// A folder the user has not created yet is not a reason to fail a job whose
	// files are already saved in the drive: the transfer creates subfolders
	// itself, so create the root too instead of dropping the whole batch.
	if err := os.MkdirAll(job.Root, 0o755); err != nil {
		return fmt.Sprintf("创建下载目录失败: %v", err)
	}
	if check := checkLocalDir(job.Root); !check.OK {
		return check.Message
	}
	if message := ensureFreeSpace(job.Root, q.currentMinFreeGB()); message != "" {
		return message
	}
	return ""
}

// resolveClient builds the cloud client for a restored batch from the cookie the
// console has right now.
func (q *downloadQueue) resolveClient() *quark.Client {
	q.mu.Lock()
	factory := q.clientFor
	q.mu.Unlock()
	if factory == nil {
		return nil
	}
	return factory()
}

// execute drains the pending queue. Items interrupted by a pause are put back
// so Resume retries them; the file's partial data makes that a continuation.
func (q *downloadQueue) execute(job *downloadJob, ctx context.Context) {
	concurrency := job.Concurrency
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > downloadMaxConcurrentFiles {
		concurrency = downloadMaxConcurrentFiles
	}
	sem := make(chan struct{}, concurrency)
	var wait sync.WaitGroup

	stopped := func() bool {
		return ctx.Err() != nil || job.aborted.Load() || job.isCanceled() || job.isPaused()
	}
	for {
		if stopped() {
			break
		}
		// 文件边界让位（P1-1）：只在取下一个文件之前判断。正在传输的那一块会跑完，
		// 未开始的文件留在 pendingItems 里，所以让位不会丢进度，也不是"暂停"。
		if job.remainingCount() > 0 && q.preferHigher(job) {
			job.yielded.Store(true)
			break
		}
		item, ok := job.nextPending()
		if !ok {
			if job.inflight.Load() == 0 {
				break
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		// Re-check the file at take time: a batch queued a moment ago may have
		// claimed this target in the meantime, and two writers on one .part
		// file produce a broken final file.
		key, targetRel, keepSkipped, claimed, claimMessage := q.claimDownloadItem(job, item)
		if targetRel != "" {
			item.TargetRel = targetRel
		}
		if claimMessage != "" {
			job.fail(claimMessage)
			break
		}
		if keepSkipped {
			job.addSkipped()
			job.setItemState(item.RelPath, itemSkipped)
			q.logf("⏭ 同名保留：%s 已有同大小文件（%s），视为已存在",
				item.RelPath, targetRel)
			continue
		}
		if !claimed {
			job.addSkipped()
			job.setItemState(item.RelPath, itemSkipped)
			if owner, state := q.ownerOfFile(job.Root, item.RelPath); owner != "" {
				q.logf("⚠ 跳过 %s：已由批次 %s 处理（状态 %s）", item.RelPath, owner, state)
			} else {
				q.logf("⚠ 跳过 %s：同名文件正在其它批次中传输", item.RelPath)
			}
			continue
		}
		sem <- struct{}{}
		if stopped() {
			<-sem
			q.releaseFile(key)
			job.requeue(item)
			break
		}
		// 拿到并发位时高优先级批次可能刚刚入队：这一件还没开始传输，连同它的占位一起
		// 放回队首再让位，否则"文件边界"会滑到下一件之后。
		if q.preferHigher(job) {
			<-sem
			q.releaseFile(key)
			job.requeueFront(item)
			job.yielded.Store(true)
			break
		}
		job.inflight.Add(1)
		wait.Add(1)
		go func(entry downloadItem) {
			defer wait.Done()
			defer job.inflight.Add(-1)
			defer func() { <-sem }()
			result := q.transfer(job, ctx, entry)
			q.releaseFile(key)
			job.setItemState(entry.RelPath, itemStateOf(result))
			if result == transferInterrupted &&
				!job.isCanceled() && !job.aborted.Load() {
				// Paused transfers go back to the queue too: Resume continues
				// them from the .part file instead of dropping the file.
				job.requeue(entry)
			}
		}(item)
	}
	wait.Wait()
}
