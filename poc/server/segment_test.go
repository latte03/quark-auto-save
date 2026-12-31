package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qas-poc/quark"
)

// rangeServer serves payload with byte-range support. When delay is set it
// trickles 64KB chunks so a pause can land mid-transfer.
func rangeServer(t *testing.T, payload []byte, delay time.Duration) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := int64(0), int64(len(payload)-1)
		rangeHeader := r.Header.Get("Range")
		if strings.HasPrefix(rangeHeader, "bytes=") {
			parts := strings.SplitN(strings.TrimPrefix(rangeHeader, "bytes="), "-", 2)
			if value, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
				start = value
			}
			if len(parts) == 2 && parts[1] != "" {
				if value, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
					end = value
				}
			}
			if start >= int64(len(payload)) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if end >= int64(len(payload)) {
				end = int64(len(payload) - 1)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
		}
		body := payload[start : end+1]
		if delay <= 0 {
			_, _ = w.Write(body)
			return
		}
		for len(body) > 0 {
			chunk := 64 * 1024
			if len(body) < chunk {
				chunk = len(body)
			}
			if _, err := w.Write(body[:chunk]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			body = body[chunk:]
			time.Sleep(delay)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func downloadClient(t *testing.T, url string) *quark.Client {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 200,
			"code":   0,
			"data":   []map[string]string{{"download_url": url}},
		})
	}))
	t.Cleanup(api.Close)
	client := quark.New("")
	client.SetBaseURL(api.URL, api.URL)
	return client
}

func TestSegmentPlan(t *testing.T) {
	if plan := segmentPlan(segmentThreshold - 1); plan != nil {
		t.Fatalf("files below threshold must not be segmented: %+v", plan)
	}
	if plan := segmentPlan(segmentThreshold); len(plan) != 4 {
		t.Fatalf("16 MiB threshold plan = %+v, want four 4 MiB segments", plan)
	}
	for _, size := range []int64{16 << 20, 64 << 20, 512 << 20, 2 << 30} {
		plan := segmentPlan(size)
		if len(plan) == 0 {
			t.Fatalf("size %d got no plan", size)
		}
		var expect int64
		for _, segment := range plan {
			if segment.Start != expect {
				t.Fatalf("size %d plan not contiguous: %+v", size, plan)
			}
			expect = segment.End + 1
		}
		if expect != size {
			t.Fatalf("size %d plan covers %d", size, expect)
		}
	}
	if plan := segmentPlan(2 << 30); len(plan) != segmentCountLarge {
		t.Fatalf("large plan = %d segments", len(plan))
	}
}

func TestFetchSegmentedResumesSidecar(t *testing.T) {
	payload := make([]byte, 1<<20)
	for index := range payload {
		payload[index] = byte(index % 251)
	}
	server := rangeServer(t, payload, 0)

	target := filepath.Join(t.TempDir(), "file.bin")
	size := int64(len(payload))
	// A pre-seeded sidecar doubles as the plan, so the 64MB threshold does
	// not matter here.
	state := segmentState{Size: size, Segments: []segmentProgress{
		{Start: 0, End: size/4 - 1},
		{Start: size / 4, End: size/2 - 1},
		{Start: size / 2, End: size*3/4 - 1},
		{Start: size * 3 / 4, End: size - 1},
	}}
	encoded, _ := json.Marshal(state)
	if err := os.WriteFile(target+".part.json", encoded, 0o644); err != nil {
		t.Fatal(err)
	}

	var progress atomic.Int64
	queue := newDownloadQueue(nil)
	if err := queue.fetchSegmented(context.Background(), server.URL, "", "", target, size, func(delta int64) {
		progress.Add(delta)
	}); err != nil {
		t.Fatalf("fetchSegmented: %v", err)
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, payload) {
		t.Fatal("content mismatch")
	}
	if progress.Load() != size {
		t.Fatalf("progress = %d, want %d", progress.Load(), size)
	}
	if _, err := os.Stat(target + ".part.json"); !os.IsNotExist(err) {
		t.Fatal("sidecar should be removed on success")
	}
}

func TestFetchSegmentClipsOverlongBody(t *testing.T) {
	payload := make([]byte, 400)
	for index := range payload {
		payload[index] = byte(index)
	}
	// 故意忽略 Range 上界：从 206 起到文件末尾整段返回。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-399/400")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)

	target := filepath.Join(t.TempDir(), "clip.bin")
	file, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	segment := &segmentProgress{Start: 0, End: 99}
	var mu sync.Mutex
	var progress atomic.Int64
	queue := newDownloadQueue(nil)
	if err := queue.fetchSegment(context.Background(), server.URL, "", "", file, segment, &mu, func(delta int64) {
		progress.Add(delta)
	}); err != nil {
		t.Fatalf("fetchSegment: %v", err)
	}
	if segment.Done != 100 || progress.Load() != 100 {
		t.Fatalf("segment.Done=%d progress=%d, want 100", segment.Done, progress.Load())
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content[:100], payload[:100]) {
		t.Fatal("segment content mismatch")
	}
	if !bytes.Equal(content[100:], make([]byte, len(content)-100)) {
		t.Fatal("bytes past the segment must stay untouched")
	}
}

// Quark serves a request that declares a huge range from a throttled path, so
// every worker must ask for bounded spans instead of its whole segment.
func TestFetchSegmentSplitsIntoBoundedSpans(t *testing.T) {
	payload := make([]byte, 400<<10)
	for index := range payload {
		payload[index] = byte(index % 251)
	}
	var mu sync.Mutex
	var spans [][2]int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := int64(0), int64(len(payload)-1)
		parts := strings.SplitN(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-", 2)
		if value, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
			start = value
		}
		if len(parts) == 2 && parts[1] != "" {
			if value, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
				end = min(value, int64(len(payload)-1))
			}
		}
		mu.Lock()
		spans = append(spans, [2]int64{start, end})
		mu.Unlock()
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	t.Cleanup(server.Close)

	original := segmentRequestSpan
	segmentRequestSpan = 64 << 10
	t.Cleanup(func() { segmentRequestSpan = original })

	target := filepath.Join(t.TempDir(), "span.bin")
	file, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}

	var segmentMu sync.Mutex
	var progress atomic.Int64
	queue := newDownloadQueue(nil)
	segment := &segmentProgress{Start: 0, End: int64(len(payload)) - 1}
	if err := queue.fetchSegment(context.Background(), server.URL, "", "", file, segment, &segmentMu,
		func(delta int64) { progress.Add(delta) }); err != nil {
		t.Fatalf("fetchSegment: %v", err)
	}

	if int64(progress.Load()) != int64(len(payload)) || segment.Done != int64(len(payload)) {
		t.Fatalf("progress=%d done=%d, want %d", progress.Load(), segment.Done, len(payload))
	}
	wantRequests := (int64(len(payload)) + segmentRequestSpan - 1) / segmentRequestSpan
	if int64(len(spans)) != wantRequests {
		t.Fatalf("requests = %d, want %d (%v)", len(spans), wantRequests, spans)
	}
	for _, span := range spans {
		if length := span[1] - span[0] + 1; length > segmentRequestSpan {
			t.Fatalf("span %v exceeds the %d byte limit", span, segmentRequestSpan)
		}
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, payload) {
		t.Fatal("content mismatch")
	}
}

// A resumed segment must continue from its own offset, still in bounded spans.
func TestFetchSegmentResumesInsideSpan(t *testing.T) {
	payload := make([]byte, 300<<10)
	for index := range payload {
		payload[index] = byte(index % 249)
	}
	var mu sync.Mutex
	var firstStart int64 = -1
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := int64(0), int64(len(payload)-1)
		parts := strings.SplitN(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-", 2)
		if value, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
			start = value
		}
		if len(parts) == 2 && parts[1] != "" {
			if value, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
				end = min(value, int64(len(payload)-1))
			}
		}
		mu.Lock()
		if firstStart < 0 {
			firstStart = start
		}
		mu.Unlock()
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	t.Cleanup(server.Close)

	original := segmentRequestSpan
	segmentRequestSpan = 64 << 10
	t.Cleanup(func() { segmentRequestSpan = original })

	target := filepath.Join(t.TempDir(), "resume.bin")
	file, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(int64(len(payload))); err != nil {
		t.Fatal(err)
	}

	var segmentMu sync.Mutex
	queue := newDownloadQueue(nil)
	done := int64(100 << 10)
	segment := &segmentProgress{Start: 0, End: int64(len(payload)) - 1, Done: done}
	if err := queue.fetchSegment(context.Background(), server.URL, "", "", file, segment, &segmentMu, nil); err != nil {
		t.Fatalf("fetchSegment: %v", err)
	}
	if firstStart != done {
		t.Fatalf("first request starts at %d, want %d", firstStart, done)
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content[done:], payload[done:]) {
		t.Fatal("resumed content mismatch")
	}
}

func TestTransferPauseThenResume(t *testing.T) {
	payload := make([]byte, 512*1024)
	for index := range payload {
		payload[index] = byte(index % 253)
	}
	server := rangeServer(t, payload, 20*time.Millisecond)
	client := downloadClient(t, server.URL)

	root := t.TempDir()
	job := &downloadJob{TaskName: "暂停测试", Root: root, Overwrite: true, Client: client}
	queue := newDownloadQueue(nil)
	item := downloadItem{RelPath: "a.bin", FID: "f1", Size: int64(len(payload))}

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan transferResult, 1)
	go func() { result <- queue.transfer(job, ctx, item) }()
	time.Sleep(120 * time.Millisecond)
	job.paused.Store(true)
	cancel()
	select {
	case got := <-result:
		if got != transferInterrupted {
			t.Fatalf("paused transfer = %v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pause did not interrupt the transfer")
	}
	if _, err := os.Stat(filepath.Join(root, "a.bin")); !os.IsNotExist(err) {
		t.Fatal("incomplete download must not become the final file")
	}

	job.paused.Store(false)
	if got := queue.transfer(job, context.Background(), item); got != transferDone {
		t.Fatalf("resumed transfer = %v", got)
	}
	content, err := os.ReadFile(filepath.Join(root, "a.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, payload) {
		t.Fatal("resumed content mismatch")
	}
}

func TestTransferCancelStopsDownload(t *testing.T) {
	payload := make([]byte, 512*1024)
	server := rangeServer(t, payload, 20*time.Millisecond)
	client := downloadClient(t, server.URL)

	root := t.TempDir()
	job := &downloadJob{TaskName: "取消测试", Root: root, Overwrite: true, Client: client}
	queue := newDownloadQueue(nil)
	item := downloadItem{RelPath: "b.bin", FID: "f1", Size: int64(len(payload))}

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan transferResult, 1)
	go func() { result <- queue.transfer(job, ctx, item) }()
	time.Sleep(100 * time.Millisecond)
	job.canceled.Store(true)
	cancel()
	select {
	case got := <-result:
		if got != transferInterrupted {
			t.Fatalf("canceled transfer = %v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not interrupt the transfer")
	}
	if _, err := os.Stat(filepath.Join(root, "b.bin")); !os.IsNotExist(err) {
		t.Fatal("canceled download must not produce a final file")
	}
}

func TestPauseResumeCancelStates(t *testing.T) {
	job := &downloadJob{Root: t.TempDir()}
	queue := newDownloadQueue(nil)
	queue.jobs["dl-test"] = job
	job.status = "running"
	job.pendingItems = []downloadItem{{RelPath: "x"}}

	if !queue.Pause("dl-test") || !job.isPaused() || job.currentStatus() != "paused" {
		t.Fatal("pause did not apply")
	}
	if queue.Pause("dl-test") {
		t.Fatal("pausing twice should be rejected")
	}
	if !queue.Resume("dl-test") || job.isPaused() {
		t.Fatal("resume did not apply")
	}
	if !queue.Cancel("dl-test") || !job.isCanceled() {
		t.Fatal("cancel did not apply")
	}
	if queue.Cancel("dl-test") {
		t.Fatal("canceling twice should be rejected")
	}
}

func TestSeedSegmentsFromExistingPart(t *testing.T) {
	segments := []segmentProgress{
		{Start: 0, End: 99},
		{Start: 100, End: 199},
		{Start: 200, End: 299},
	}
	seedSegments(segments, 150)
	if segments[0].Done != 100 || segments[1].Done != 50 || segments[2].Done != 0 {
		t.Fatalf("seeded = %+v", segments)
	}
	seedSegments(segments, 0)
	if segments[0].Done != 0 || segments[1].Done != 0 || segments[2].Done != 0 {
		t.Fatalf("zero seed = %+v", segments)
	}
}

func TestExecuteRequeuesPausedItem(t *testing.T) {
	payload := make([]byte, 2<<20)
	for index := range payload {
		payload[index] = byte(index % 251)
	}
	upstream := rangeServer(t, payload, 20*time.Millisecond)
	client := downloadClient(t, upstream.URL)
	root := t.TempDir()

	queue := newDownloadQueue(nil)
	job := &downloadJob{Root: root, Overwrite: true, Client: client, Concurrency: 1}
	item := downloadItem{RelPath: "keep.bin", FID: "f1", Size: int64(len(payload))}
	job.pendingItems = []downloadItem{item}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(120 * time.Millisecond)
		job.pause()
		cancel()
	}()
	queue.execute(job, ctx)

	job.mu.Lock()
	pending := append([]downloadItem(nil), job.pendingItems...)
	job.mu.Unlock()
	if len(pending) != 1 || pending[0].RelPath != item.RelPath {
		t.Fatalf("paused execute left %+v, want the interrupted item back", pending)
	}

	// Resume continues the same item from its .part file.
	job.paused.Store(false)
	if got := queue.transfer(job, context.Background(), pending[0]); got != transferDone {
		t.Fatalf("resumed transfer = %v", got)
	}
	content, err := os.ReadFile(filepath.Join(root, "keep.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, payload) {
		t.Fatal("resumed content mismatch")
	}
}

func TestExecuteDropsCanceledItem(t *testing.T) {
	payload := make([]byte, 2<<20)
	upstream := rangeServer(t, payload, 20*time.Millisecond)
	client := downloadClient(t, upstream.URL)

	queue := newDownloadQueue(nil)
	job := &downloadJob{Root: t.TempDir(), Overwrite: true, Client: client, Concurrency: 1}
	job.pendingItems = []downloadItem{{RelPath: "drop.bin", FID: "f1", Size: int64(len(payload))}}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(120 * time.Millisecond)
		job.canceled.Store(true)
		cancel()
	}()
	queue.execute(job, ctx)

	job.mu.Lock()
	pending := len(job.pendingItems)
	job.mu.Unlock()
	if pending != 0 {
		t.Fatalf("canceled execute kept %d pending items, want 0", pending)
	}
}

func TestSettleResumesOrStops(t *testing.T) {
	// A pause lifted while the pass wound down must continue, not finish.
	resumed := &downloadJob{processing: true, pendingItems: []downloadItem{{RelPath: "x"}}}
	if got := resumed.settle(); got != "resume" {
		t.Fatalf("resumed settle = %q", got)
	}
	if !resumed.processing {
		t.Fatal("a resumed job must stay owned by the worker")
	}

	// A pause still in effect parks the job and releases worker ownership.
	paused := &downloadJob{processing: true, pendingItems: []downloadItem{{RelPath: "x"}}}
	paused.pause()
	if got := paused.settle(); got != "paused" {
		t.Fatalf("paused settle = %q", got)
	}
	if paused.processing {
		t.Fatal("a paused job must release worker ownership")
	}
	if !paused.finished.IsZero() {
		t.Fatal("a paused job must not record a finish time")
	}

	// Nothing pending means the pass completed.
	done := &downloadJob{processing: true}
	if got := done.settle(); got != "done" {
		t.Fatalf("done settle = %q", got)
	}
	if done.finished.IsZero() {
		t.Fatal("a finished job must record its finish time")
	}
}

func TestResumeDuringRunDoesNotEnqueueTwice(t *testing.T) {
	queue := newDownloadQueue(nil)
	job := &downloadJob{status: "running", processing: true}
	job.paused.Store(true)
	queue.jobs["dl-running"] = job
	queue.order = append(queue.order, "dl-running")

	if !queue.Resume("dl-running") {
		t.Fatal("resume was rejected")
	}
	if job.isPaused() {
		t.Fatal("resume did not clear the paused flag")
	}
	if len(queue.queue) != 0 {
		t.Fatal("a running job must not be queued a second time")
	}
}

func TestClaimStartHandsOffPause(t *testing.T) {
	// A paused job that is still queued bails out atomically: the worker
	// releases ownership in the same critical section that observes the pause.
	job := &downloadJob{}
	job.paused.Store(true)
	if !job.claimStart() {
		t.Fatal("a paused queued job must bail out")
	}
	if job.processing || job.currentStatus() != "paused" {
		t.Fatalf("bail-out left processing=%v status=%s", job.processing, job.currentStatus())
	}

	// Because ownership is already released, Resume must queue a new run.
	queue := newDownloadQueue(nil)
	queue.jobs["dl-paused"] = job
	queue.order = append(queue.order, "dl-paused")
	if !queue.Resume("dl-paused") {
		t.Fatal("resume was rejected after the bail-out")
	}
	if len(queue.queue) != 1 {
		t.Fatal("resume after the bail-out must re-enqueue the job")
	}

	// A canceled job falls through the claim so run() records "canceled"
	// instead of parking it as paused.
	canceled := &downloadJob{}
	canceled.paused.Store(true)
	canceled.canceled.Store(true)
	if canceled.claimStart() {
		t.Fatal("a canceled job must not be parked as paused")
	}
	canceled.markFinished("canceled")
}

func TestResumeRejectsCanceledJob(t *testing.T) {
	queue := newDownloadQueue(nil)
	job := &downloadJob{status: "paused"}
	job.paused.Store(true)
	job.canceled.Store(true)
	queue.jobs["dl-canceled"] = job
	queue.order = append(queue.order, "dl-canceled")

	if queue.Resume("dl-canceled") {
		t.Fatal("resume must reject a canceled job")
	}
	if len(queue.queue) != 0 {
		t.Fatal("a canceled job must not be re-enqueued")
	}
	if !job.isPaused() {
		t.Fatal("a rejected resume must leave the job untouched")
	}
}
