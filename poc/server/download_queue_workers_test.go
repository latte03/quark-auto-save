package server

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConfiguredDownloadWorkers(t *testing.T) {
	cases := []struct {
		name string
		env  string
		want int
	}{
		{name: "default", env: "", want: defaultDownloadWorkers},
		{name: "serial", env: "1", want: 1},
		{name: "bounded", env: "3", want: 3},
		{name: "clamped high", env: "99", want: maxDownloadWorkers},
		{name: "zero falls back", env: "0", want: defaultDownloadWorkers},
		{name: "garbage falls back", env: "many", want: defaultDownloadWorkers},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(downloadWorkersEnv, tc.env)
			if got := configuredDownloadWorkers(); got != tc.want {
				t.Fatalf("configuredDownloadWorkers(%q) = %d, want %d", tc.env, got, tc.want)
			}
		})
	}

	if queue := newDownloadQueueWithWorkers(nil, 0); queue.workers != 1 {
		t.Fatalf("zero workers clamped to %d, want 1", queue.workers)
	}
	if queue := newDownloadQueueWithWorkers(nil, maxDownloadWorkers+3); queue.workers != maxDownloadWorkers {
		t.Fatalf("too many workers clamped to %d, want %d", queue.workers, maxDownloadWorkers)
	}
}

func TestDownloadWorkerPoolRunsBatchesConcurrently(t *testing.T) {
	payload := bytes.Repeat([]byte("abcd"), 32)
	started := make(chan string, 4)
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	client, hits := cloudCountingDownloads(t, func(fid string, w http.ResponseWriter) {
		started <- fid
		<-release
		_, _ = w.Write(payload)
	})
	allowTempDownloadRoots(t)

	queue := newDownloadQueueWithWorkers(nil, 2)
	rootA, rootB := t.TempDir(), t.TempDir()
	doneA, doneB := make(chan string, 1), make(chan string, 1)
	jobA := &downloadJob{
		TaskName: "批次甲", Root: rootA, Client: client, Concurrency: 1,
		Items: []downloadItem{{RelPath: "a.mkv", FID: "a", Size: int64(len(payload))}},
	}
	jobA.OnFinish = func(status string) { doneA <- status }
	jobB := &downloadJob{
		TaskName: "批次乙", Root: rootB, Client: client, Concurrency: 1,
		Items: []downloadItem{{RelPath: "b.mkv", FID: "b", Size: int64(len(payload))}},
	}
	jobB.OnFinish = func(status string) { doneB <- status }
	if queue.Enqueue(jobA) == "" || queue.Enqueue(jobB) == "" {
		t.Fatal("两个批次都应入队")
	}

	// 两个文件的 HTTP 请求必须同时在等：单 worker 会卡在第一个文件上，
	// 第二个 fid 永远不会出现。
	seen := map[string]bool{}
	deadline := time.After(2 * time.Second)
	for len(seen) < 2 {
		select {
		case fid := <-started:
			seen[fid] = true
		case <-deadline:
			t.Fatalf("两个批次没有并发启动，已开始: %v", seen)
		}
	}
	releaseOnce.Do(func() { close(release) })
	if status := waitFinish(t, doneA); status != "done" {
		t.Fatalf("批次甲 = %q, want done", status)
	}
	if status := waitFinish(t, doneB); status != "done" {
		t.Fatalf("批次乙 = %q, want done", status)
	}
	for fid, root := range map[string]string{"a": rootA, "b": rootB} {
		content, err := os.ReadFile(filepath.Join(root, fid+".mkv"))
		if err != nil || !bytes.Equal(content, payload) {
			t.Fatalf("%s.mkv 内容不对（err=%v, len=%d）", fid, err, len(content))
		}
		if got := hits(fid); got != 1 {
			t.Fatalf("%s 下载地址请求 %d 次，want 1", fid, got)
		}
	}
}

func TestPausedHeadDoesNotBlockRunnableBatches(t *testing.T) {
	for _, workers := range []int{1, 2} {
		t.Run(map[int]string{1: "single", 2: "pool"}[workers], func(t *testing.T) {
			payload := bytes.Repeat([]byte("z"), 64)
			startedA := make(chan struct{})
			releaseA := make(chan struct{})
			var once sync.Once
			var releaseOnce sync.Once
			t.Cleanup(func() { releaseOnce.Do(func() { close(releaseA) }) })
			client, hits := cloudCountingDownloads(t, func(fid string, w http.ResponseWriter) {
				switch fid {
				case "paused-file":
					once.Do(func() {
						close(startedA)
						<-releaseA
					})
					_, _ = w.Write(payload)
				case "runnable-file":
					_, _ = w.Write(payload)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			allowTempDownloadRoots(t)

			queue := newDownloadQueueWithWorkers(nil, workers)
			rootA, rootB := t.TempDir(), t.TempDir()
			doneA, doneB := make(chan string, 1), make(chan string, 1)
			paused := &downloadJob{
				TaskName: "长期暂停", Root: rootA, Client: client, Concurrency: 1,
				Items: []downloadItem{{RelPath: "paused.mkv", FID: "paused-file", Size: int64(len(payload))}},
			}
			paused.OnFinish = func(status string) { doneA <- status }
			if queue.Enqueue(paused) == "" {
				t.Fatal("暂停批次没有入队")
			}
			select {
			case <-startedA:
			case <-time.After(3 * time.Second):
				t.Fatal("第一个批次没有开始")
			}
			if !queue.Pause(paused.ID) {
				t.Fatal("Pause 被拒绝")
			}
			releaseOnce.Do(func() { close(releaseA) })
			deadline := time.Now().Add(3 * time.Second)
			for {
				paused.mu.Lock()
				settled := !paused.processing && paused.status == "paused"
				paused.mu.Unlock()
				if settled {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("暂停批次没有在超时前停下")
				}
				time.Sleep(5 * time.Millisecond)
			}

			runnable := &downloadJob{
				TaskName: "后来批次", Root: rootB, Client: client, Concurrency: 1,
				Items: []downloadItem{{RelPath: "runnable.mkv", FID: "runnable-file", Size: int64(len(payload))}},
			}
			runnable.OnFinish = func(status string) { doneB <- status }
			if queue.Enqueue(runnable) == "" {
				t.Fatal("可运行批次没有入队")
			}
			if status := waitFinish(t, doneB); status != "done" {
				t.Fatalf("可运行批次 = %q, want done（暂停的队首不应挡住它）", status)
			}
			if got := hits("runnable-file"); got != 1 {
				t.Fatalf("可运行批次下载 %d 次，want 1", got)
			}
			if got := queue.get(paused.ID).currentStatus(); got != "paused" {
				t.Fatalf("队首批次状态 = %q，want paused", got)
			}
			queue.mu.Lock()
			head := ""
			if len(queue.order) > 0 {
				head = queue.order[0]
			}
			queue.mu.Unlock()
			if head != paused.ID {
				t.Fatalf("暂停批次应仍在队首；order[0]=%q，want %q", head, paused.ID)
			}

			// 解除暂停后，队首的暂停批次仍能正常收尾。
			if !queue.Resume(paused.ID) {
				t.Fatal("Resume 被拒绝")
			}
			if status := waitFinish(t, doneA); status != "done" {
				t.Fatalf("暂停批次恢复后 = %q, want done", status)
			}
			content, err := os.ReadFile(filepath.Join(rootA, "paused.mkv"))
			if err != nil || !bytes.Equal(content, payload) {
				t.Fatalf("恢复后的文件内容不对（err=%v, len=%d）", err, len(content))
			}
		})
	}
}

func TestHighPriorityBatchRunsWhileLowBatchIsBlocked(t *testing.T) {
	payload := bytes.Repeat([]byte("p"), 64)
	startedLow := make(chan struct{})
	releaseLow := make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseLow) }) })
	client, _ := cloudCountingDownloads(t, func(fid string, w http.ResponseWriter) {
		if fid == "low1" {
			startedOnce.Do(func() { close(startedLow) })
			<-releaseLow
		}
		_, _ = w.Write(payload)
	})
	allowTempDownloadRoots(t)

	queue := newDownloadQueueWithWorkers(nil, 2)
	lowDone, highDone := make(chan string, 1), make(chan string, 1)
	low := &downloadJob{
		TaskName: "日常追更", Root: t.TempDir(), Client: client, Priority: "low", Concurrency: 1,
		Items: []downloadItem{
			{RelPath: "low1.mkv", FID: "low1", Size: int64(len(payload))},
			{RelPath: "low2.mkv", FID: "low2", Size: int64(len(payload))},
		},
	}
	low.OnFinish = func(status string) { lowDone <- status }
	if queue.Enqueue(low) == "" {
		t.Fatal("低优先级批次没有入队")
	}
	select {
	case <-startedLow:
	case <-time.After(3 * time.Second):
		t.Fatal("低优先级批次的第一个文件没有开始")
	}
	high := &downloadJob{
		TaskName: "临时升级", Root: t.TempDir(), Client: client, Priority: "high", Concurrency: 1,
		Items: []downloadItem{{RelPath: "high.mkv", FID: "high", Size: int64(len(payload))}},
	}
	high.OnFinish = func(status string) { highDone <- status }
	if queue.Enqueue(high) == "" {
		t.Fatal("高优先级批次没有入队")
	}
	// 低优先级仍卡在第一个文件上；有空闲 worker 时高优先级不必等它让位。
	if status := waitFinish(t, highDone); status != "done" {
		t.Fatalf("高优先级批次 = %q, want done", status)
	}
	releaseOnce.Do(func() { close(releaseLow) })
	if status := waitFinish(t, lowDone); status != "done" {
		t.Fatalf("低优先级批次 = %q, want done", status)
	}
}

func TestNextQueuedJobClaimsEachBatchOnce(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	jobs := []*downloadJob{
		{ID: "paused", status: "paused"},
		{ID: "done", status: "done"},
		{ID: "normal-old", status: "queued", Priority: "normal"},
		{ID: "high", status: "queued", Priority: "high"},
		{ID: "low", status: "queued", Priority: "low"},
		{ID: "normal-new", status: "queued", Priority: "normal"},
	}
	for _, job := range jobs {
		queue.jobs[job.ID] = job
		queue.order = append(queue.order, job.ID)
	}
	for _, want := range []string{"high", "normal-old", "normal-new", "low"} {
		got := queue.nextQueuedJob()
		if got == nil || got.ID != want {
			t.Fatalf("nextQueuedJob = %+v, want %s", got, want)
		}
		if !got.processing {
			t.Fatalf("%s claimed without processing=true", want)
		}
	}
	if got := queue.nextQueuedJob(); got != nil {
		t.Fatalf(" exhausted queue returned %q", got.ID)
	}

	// 8 个 worker 并发抢 20 个批次：每个批次恰好被 claim 一次，不重不漏。
	shared := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	for index := 0; index < 20; index++ {
		id := string(rune('a' + index))
		shared.jobs[id] = &downloadJob{ID: id, status: "queued"}
		shared.order = append(shared.order, id)
	}
	claimed := make(chan string, 20)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				job := shared.nextQueuedJob()
				if job == nil {
					return
				}
				claimed <- job.ID
			}
		}()
	}
	wg.Wait()
	close(claimed)
	seen := map[string]int{}
	for id := range claimed {
		seen[id]++
	}
	if len(seen) != 20 {
		t.Fatalf("claimed %d distinct batches, want 20", len(seen))
	}
	for id, count := range seen {
		if count != 1 {
			t.Fatalf("batch %s claimed %d times, want 1", id, count)
		}
	}
}
