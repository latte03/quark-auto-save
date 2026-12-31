package server

import (
	"context"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

type downloadPolicy struct {
	RateLimitMiBPS       float64
	Window               string
	Retries              int
	RetryIntervalSeconds int
	SameName             string
}

type rateGate struct {
	mu     sync.Mutex
	rate   float64
	next   time.Time
	change chan struct{}
	turn   chan struct{}
}

func newRateGate() *rateGate {
	gate := &rateGate{
		change: make(chan struct{}),
		turn:   make(chan struct{}, 1),
	}
	gate.turn <- struct{}{}
	return gate
}

func (g *rateGate) setRate(mibps float64) {
	if !(mibps > 0) || math.IsInf(mibps, 0) {
		mibps = 0
	}
	g.mu.Lock()
	if g.rate == mibps {
		g.mu.Unlock()
		return
	}
	g.rate = mibps
	g.next = time.Time{}
	if g.change == nil {
		g.change = make(chan struct{})
	} else {
		close(g.change)
		g.change = make(chan struct{})
	}
	g.mu.Unlock()
}

// wait schedules this byte block inside one process-wide serial timeline.
// Cancellation rolls back the slot because no later block can enter while this
// caller owns turn.
func (g *rateGate) wait(ctx context.Context, size int64) error {
	if size <= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-g.turn:
	case <-ctx.Done():
		return ctx.Err()
	}
	released := false
	defer func() {
		if !released {
			g.turn <- struct{}{}
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}

	for {
		g.mu.Lock()
		rate := g.rate
		if rate == 0 {
			g.mu.Unlock()
			released = true
			g.turn <- struct{}{}
			return nil
		}
		change := g.change
		now := time.Now()
		start := now
		if g.next.After(start) {
			start = g.next
		}
		span := time.Duration(float64(size) / (rate * 1024 * 1024) * float64(time.Second))
		if span < time.Nanosecond {
			span = time.Nanosecond
		}
		g.next = start.Add(span)
		g.mu.Unlock()

		if delay := time.Until(start); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-change:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				// A dynamic speed change starts a fresh schedule.
				g.mu.Lock()
				g.next = time.Time{}
				g.mu.Unlock()
				continue
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				g.mu.Lock()
				g.next = time.Now()
				g.mu.Unlock()
				return ctx.Err()
			}
		}
		released = true
		g.turn <- struct{}{}
		return nil
	}
}

func (q *downloadQueue) applyDownloadPolicy(settings localDownloadSettings) {
	window := strings.TrimSpace(settings.Window)
	if _, err := inDownloadWindow(window, time.Now()); err != nil {
		window = ""
	}
	policy := downloadPolicy{
		RateLimitMiBPS:       settings.RateLimitMiBPS,
		Window:               window,
		Retries:              settings.Retries,
		RetryIntervalSeconds: settings.RetryIntervalSeconds,
		SameName:             settings.SameName,
	}
	if policy.RetryIntervalSeconds < 1 {
		policy.RetryIntervalSeconds = 15
	}
	if policy.SameName != "overwrite" && policy.SameName != "keep" {
		policy.SameName = "skip"
	}
	if !(policy.RateLimitMiBPS >= 0) || policy.RateLimitMiBPS > 10000 {
		policy.RateLimitMiBPS = 0
	}
	q.policyMu.Lock()
	q.policy = policy
	q.minFreeGB = settings.MinFreeGB
	if q.rateGate == nil {
		q.rateGate = newRateGate()
	}
	gate := q.rateGate
	q.policyMu.Unlock()
	q.mu.Lock()
	if q.windowTimer != nil {
		q.windowTimer.Stop()
		q.windowTimer = nil
	}
	q.mu.Unlock()
	gate.setRate(policy.RateLimitMiBPS)
	q.signalWorkers()
}

func (q *downloadQueue) currentDownloadPolicy() downloadPolicy {
	q.policyMu.RLock()
	defer q.policyMu.RUnlock()
	return q.policy
}

func (q *downloadQueue) currentMinFreeGB() int64 {
	q.policyMu.RLock()
	defer q.policyMu.RUnlock()
	return q.minFreeGB
}

func (q *downloadQueue) inDownloadWindow() (bool, string) {
	policy := q.currentDownloadPolicy()
	allowed, err := inDownloadWindow(policy.Window, time.Now())
	if err != nil {
		return true, ""
	}
	return allowed, policy.Window
}

func (q *downloadQueue) markWindowWaitingLocked(window string) {
	message := "等待下载时段（" + window + "，" + downloadTimezoneLabel(time.Now()) + "）"
	for _, id := range q.order {
		job, ok := q.jobs[id]
		if !ok {
			continue
		}
		job.mu.Lock()
		if job.status == "queued" {
			job.message = message
		}
		job.mu.Unlock()
	}
}

func (q *downloadQueue) clearWindowWait(job *downloadJob) {
	job.mu.Lock()
	if strings.HasPrefix(job.message, "等待下载时段") {
		job.message = ""
	}
	job.mu.Unlock()
}

func nextWindowStart(window string, now time.Time) time.Duration {
	window = strings.TrimSpace(window)
	if window == "" {
		return time.Minute
	}
	parts := strings.Split(window, "-")
	if len(parts) != 2 {
		return time.Minute
	}
	startMinute, startErr := parseDownloadClock(parts[0])
	endMinute, endErr := parseDownloadClock(parts[1])
	if startErr != nil || endErr != nil || startMinute == endMinute {
		return time.Minute
	}
	current := now.Hour()*60 + now.Minute()
	allowed := current >= startMinute && current < endMinute
	if startMinute > endMinute {
		allowed = current >= startMinute || current < endMinute
	}
	if allowed {
		return time.Minute
	}
	target := time.Date(now.Year(), now.Month(), now.Day(),
		startMinute/60, startMinute%60, 0, 0, now.Location())
	if !target.After(now) {
		target = target.Add(24 * time.Hour)
	}
	return target.Sub(now)
}

func (q *downloadQueue) scheduleWindowWake() {
	q.mu.Lock()
	q.scheduleWindowWakeLocked()
	q.mu.Unlock()
}

func (q *downloadQueue) scheduleWindowWakeLocked() {
	if q.windowTimer != nil {
		return
	}
	policy := q.currentDownloadPolicy()
	q.windowTimer = time.AfterFunc(nextWindowStart(policy.Window, time.Now()), func() {
		q.mu.Lock()
		q.windowTimer = nil
		q.mu.Unlock()
		q.signalWorkers()
	})
}

func (q *downloadQueue) signalWorkers() {
	for worker := 0; worker < q.workers; worker++ {
		select {
		case q.queue <- nil:
		default:
			return
		}
	}
}

type throttledReader struct {
	ctx    context.Context
	gate   *rateGate
	reader io.Reader
}

func (r *throttledReader) Read(buffer []byte) (int, error) {
	n, err := r.reader.Read(buffer)
	if n > 0 {
		if waitErr := r.gate.wait(r.ctx, int64(n)); waitErr != nil {
			return 0, waitErr
		}
	}
	return n, err
}
