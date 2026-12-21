package server

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestRetireBoundsFinishedHistoryBehindPausedBatch(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}}
	paused := &downloadJob{ID: "paused", status: "paused"}
	active := &downloadJob{ID: "active", status: "queued"}
	queue.jobs[paused.ID] = paused
	queue.jobs[active.ID] = active
	queue.order = []string{paused.ID, active.ID}
	// Both can come back through drain: pause returns "paused", a priority
	// yield returns "queued". Neither is terminal history and both stay put.
	queue.retire(paused)
	queue.retire(active)
	if queue.order[0] != paused.ID || queue.order[1] != active.ID {
		t.Fatalf("non-terminal retire changed order: %v", queue.order)
	}

	for index := 0; index < 25; index++ {
		id := fmt.Sprintf("done-%02d", index)
		job := &downloadJob{ID: id, status: "done", Items: []downloadItem{{RelPath: "episode.mkv"}}}
		queue.jobs[id] = job
		queue.order = append(queue.order, id)
		queue.retire(job)
	}

	// The paused head and the still-queued batch keep their original places.
	// Only the newest downloadHistoryWindow finished batches remain, in order.
	if len(queue.order) != downloadHistoryWindow+2 || len(queue.jobs) != downloadHistoryWindow+2 {
		t.Fatalf("order=%d jobs=%d, want %d total", len(queue.order), len(queue.jobs), downloadHistoryWindow+2)
	}
	if queue.order[0] != paused.ID || queue.order[1] != active.ID {
		t.Fatalf("active order changed: %v", queue.order[:2])
	}
	finished := 0
	for index, id := range queue.order {
		job := queue.jobs[id]
		if terminalDownloadStatus(job.currentStatus()) {
			finished++
			want := fmt.Sprintf("done-%02d", index-2+5)
			if id != want {
				t.Fatalf("finished[%d] = %s, want %s", index-2, id, want)
			}
		}
	}
	if finished != downloadHistoryWindow {
		t.Fatalf("finished history = %d, want %d", finished, downloadHistoryWindow)
	}
	if got := len(queue.Snapshot()); got != downloadHistoryWindow+2 {
		t.Fatalf("snapshot jobs = %d, want %d", got, downloadHistoryWindow+2)
	}
}

func TestCancelQueuedBatchesBoundsFinishedHistory(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}}
	for _, id := range []string{"keep-a", "keep-b"} {
		queue.jobs[id] = &downloadJob{ID: id, status: "queued"}
		queue.order = append(queue.order, id)
	}
	for index := 0; index < 25; index++ {
		id := fmt.Sprintf("cancel-%02d", index)
		queue.jobs[id] = &downloadJob{ID: id, status: "queued"}
		queue.order = append(queue.order, id)
	}
	for index := 0; index < 25; index++ {
		if !queue.Cancel(fmt.Sprintf("cancel-%02d", index)) {
			t.Fatalf("Cancel(cancel-%02d) returned false", index)
		}
	}

	// Canceling a queued batch does not pass through drain; it still enters
	// bounded, newest-last terminal history and leaves the runnable queue alone.
	if len(queue.order) != downloadHistoryWindow+2 || len(queue.jobs) != downloadHistoryWindow+2 {
		t.Fatalf("order=%d jobs=%d, want %d total", len(queue.order), len(queue.jobs), downloadHistoryWindow+2)
	}
	if queue.order[0] != "keep-a" || queue.order[1] != "keep-b" {
		t.Fatalf("queued order changed: %v", queue.order[:2])
	}
	finished := 0
	for index, id := range queue.order {
		job := queue.jobs[id]
		if terminalDownloadStatus(job.currentStatus()) {
			finished++
			want := fmt.Sprintf("cancel-%02d", index-2+5)
			if id != want {
				t.Fatalf("finished[%d] = %s, want %s", index-2, id, want)
			}
		}
	}
	if finished != downloadHistoryWindow {
		t.Fatalf("finished history = %d, want %d", finished, downloadHistoryWindow)
	}
	if next := queue.nextQueuedJob(); next == nil || next.ID != "keep-a" {
		t.Fatalf("next queued job = %+v, want keep-a", next)
	}
}

func TestDownloadTransportCoversSegmentIdleConnections(t *testing.T) {
	queue := newDownloadQueue(nil)
	transport, ok := queue.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("download transport type = %T", queue.http.Transport)
	}
	want := downloadMaxConcurrentFiles * segmentCountLarge * defaultDownloadWorkers
	if want != downloadMaxIdleConns {
		t.Fatalf("idle constants disagree: %d != %d", want, downloadMaxIdleConns)
	}
	if transport.MaxIdleConnsPerHost != want || transport.MaxIdleConns != want {
		t.Fatalf("idle pool = perHost %d / total %d, want %d / %d",
			transport.MaxIdleConnsPerHost, transport.MaxIdleConns, want, want)
	}
	if transport.ResponseHeaderTimeout != 30*time.Second || transport.IdleConnTimeout != 90*time.Second {
		t.Fatalf("timeouts changed: header=%s idle=%s",
			transport.ResponseHeaderTimeout, transport.IdleConnTimeout)
	}
}
