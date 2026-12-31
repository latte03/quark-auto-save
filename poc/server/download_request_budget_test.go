package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qas-poc/quark"
)

func TestDownloadRequestBudgetAcrossBatchesAndWorkers(t *testing.T) {
	t.Setenv(downloadRequestsEnv, "3")
	originalValidator := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() { localRootValidator = originalValidator })
	const payload = "budget-payload"
	var (
		current atomic.Int32
		peak    atomic.Int32
		total   atomic.Int32
		ready   sync.Once
		full    = make(chan struct{})
	)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		active := current.Add(1)
		for {
			seen := peak.Load()
			if active <= seen || peak.CompareAndSwap(seen, active) {
				break
			}
		}
		if active == 3 {
			ready.Do(func() { close(full) })
		}
		select {
		case <-full:
		case <-time.After(2 * time.Second):
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, payload)
		current.Add(-1)
	}))
	defer cdn.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 200, "code": 0,
			"data": []map[string]any{{"download_url": cdn.URL + "/file"}},
		})
	}))
	defer api.Close()
	client := quark.New("")
	client.SetBaseURL(api.URL, api.URL)
	queue := newDownloadQueueWithWorkers(nil, 2)
	transport := queue.http.Transport.(*http.Transport)
	if transport.MaxIdleConns != 3 || transport.MaxIdleConnsPerHost != 3 {
		t.Fatalf("idle pool = %d/%d, want request budget 3", transport.MaxIdleConns, transport.MaxIdleConnsPerHost)
	}

	for batch := 0; batch < 2; batch++ {
		job := &downloadJob{
			TaskName: fmt.Sprintf("batch-%d", batch),
			Root:     t.TempDir(), Concurrency: 4, Client: client,
		}
		for file := 0; file < 4; file++ {
			job.Items = append(job.Items, downloadItem{
				RelPath: fmt.Sprintf("file-%d.bin", file),
				FID:     fmt.Sprintf("fid-%d-%d", batch, file),
				Size:    int64(len(payload)),
			})
		}
		if id := queue.Enqueue(job); id == "" {
			t.Fatal("job was not enqueued")
		}
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		views := queue.Snapshot()
		finished := len(views) == 2
		for _, view := range views {
			if view.Status == "queued" || view.Status == "running" || view.Status == "paused" {
				finished = false
				if view.Failed != 0 {
					t.Fatalf("download view = %+v", view)
				}
				continue
			}
			if view.Failed != 0 || view.Done != 4 {
				t.Fatalf("download view = %+v", view)
			}
		}
		if finished {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("downloads did not finish: %+v", views)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if peak.Load() != 3 {
		t.Fatalf("observed request peak = %d, want exactly 3", peak.Load())
	}
	if total.Load() != 8 {
		t.Fatalf("request count = %d, want 8", total.Load())
	}
}

func TestDownloadRequestBudgetReleasedAfterErrorAndCancellation(t *testing.T) {
	t.Setenv(downloadRequestsEnv, "1")
	entered := make(chan struct{})
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = io.WriteString(w, "slow")
	}))
	defer slow.Close()
	queue := newDownloadQueue(nil)
	root := t.TempDir()

	firstDone := make(chan error, 1)
	go func() {
		_, err := queue.fetchFile(context.Background(), slow.URL, "", "", filepath.Join(root, "first"), nil)
		firstDone <- err
	}()
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	waitingDone := make(chan error, 1)
	go func() {
		_, err := queue.fetchFile(ctx, slow.URL, "", "", filepath.Join(root, "waiting"), nil)
		waitingDone <- err
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-waitingDone:
		if err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Fatalf("waiting transfer error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not interrupt request-budget wait")
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first transfer: %v", err)
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer failing.Close()
	if _, err := queue.fetchFile(context.Background(), failing.URL, "", "", filepath.Join(root, "fail"), nil); err == nil {
		t.Fatal("HTTP 500 unexpectedly succeeded")
	}
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer ok.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if _, err := queue.fetchFile(ctx2, ok.URL, "", "", filepath.Join(root, "ok"), nil); err != nil {
		t.Fatalf("budget leaked after HTTP error: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "ok")); err != nil || string(data) != "ok" {
		t.Fatalf("ok file = %q, err=%v", data, err)
	}
}
