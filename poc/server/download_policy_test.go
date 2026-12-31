package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qas-poc/quark"
)

func TestDownloadPolicyAPIValidationAndTimezone(t *testing.T) {
	instance, server := newTestServer(t)
	defer server.Close()

	response := httptest.NewRecorder()
	instance.handleGetConfig(response, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var configPayload struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &configPayload); err != nil {
		t.Fatal(err)
	}
	if configPayload.Data["download_timezone"] == "" ||
		!strings.Contains(fmt.Sprint(configPayload.Data["download_timezone"]), "UTC") {
		t.Fatalf("download_timezone = %v", configPayload.Data["download_timezone"])
	}
	local, _ := configPayload.Data["local_download"].(map[string]any)
	for _, key := range []string{"rate_limit_mibps", "download_window", "retries", "retry_interval_seconds", "same_name"} {
		if _, exists := local[key]; exists {
			t.Fatalf("GET config materialised default policy key %s", key)
		}
	}

	request := httptest.NewRequest(http.MethodPut, "/api/config",
		bytes.NewBufferString(`{"local_download":{"rate_limit_mibps":10001}}`))
	response = httptest.NewRecorder()
	instance.handleUpdateConfig(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid rate status = %d", response.Code)
	}
	if got := instance.store.LocalDownload(); got.RateLimitMiBPS != 0 {
		t.Fatalf("invalid policy was applied: %+v", got)
	}
}

func TestInDownloadWindowBoundaries(t *testing.T) {
	location := time.FixedZone("test", 8*3600)
	cases := []struct {
		name   string
		window string
		hour   int
		minute int
		want   bool
	}{
		{"empty all day", "", 12, 0, true},
		{"normal left closed", "09:00-17:00", 9, 0, true},
		{"normal right open", "09:00-17:00", 17, 0, false},
		{"before normal", "09:00-17:00", 8, 59, false},
		{"cross before midnight", "23:00-07:00", 23, 30, true},
		{"cross after midnight", "23:00-07:00", 6, 59, true},
		{"cross ends", "23:00-07:00", 7, 0, false},
		{"equal all day", "12:00-12:00", 3, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 1, 1, tc.hour, tc.minute, 0, 0, location)
			got, err := inDownloadWindow(tc.window, now)
			if err != nil || got != tc.want {
				t.Fatalf("inDownloadWindow(%q) = %v, %v; want %v", tc.window, got, err, tc.want)
			}
		})
	}
	for _, invalid := range []string{"9:00-17:00", "24:00-01:00", "01:00", "01:00-00:60"} {
		if _, err := inDownloadWindow(invalid, time.Now()); err == nil {
			t.Fatalf("invalid window %q accepted", invalid)
		}
	}
}

func TestRateGateSharesTimelineAndSupportsDynamicChange(t *testing.T) {
	gate := newRateGate()
	gate.setRate(100)
	ctx := context.Background()
	if err := gate.wait(ctx, 100*1024*1024); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- gate.wait(ctx, 1024*1024) }()
	select {
	case <-done:
		t.Fatal("shared rate gate did not delay the following block")
	case <-time.After(60 * time.Millisecond):
	}
	gate.setRate(1000)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("dynamic rate update did not wake waiter")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("dynamic update took %s", elapsed)
	}
}

func TestRateGateCancellationIsImmediate(t *testing.T) {
	gate := newRateGate()
	gate.setRate(1)
	if err := gate.wait(context.Background(), 10*1024*1024); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- gate.wait(ctx, 1024) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled rate wait returned success")
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("canceled rate wait did not return promptly")
	}
}

func TestDownloadSpaceReservationIsAtomicAndReleased(t *testing.T) {
	original := downloadFreeSpaceBytes
	downloadFreeSpaceBytes = func(string) uint64 { return 1024*1024*1024 + 150 }
	defer func() { downloadFreeSpaceBytes = original }()

	queue := newDownloadQueueWithWorkers(nil, 1)
	settings := queueSettings()
	settings.MinFreeGB = 1
	queue.applyDownloadPolicy(settings)
	root := t.TempDir()
	first, message := queue.reserveDownloadSpace(root, 100)
	if message != "" || first == nil {
		t.Fatalf("first reservation failed: %s", message)
	}
	if second, message := queue.reserveDownloadSpace(root, 100); second != nil || message == "" {
		t.Fatal("second reservation exceeded available space")
	}
	first.release()
	first.release()
	third, message := queue.reserveDownloadSpace(root, 100)
	if message != "" {
		t.Fatalf("space was not released: %s", message)
	}
	third.release()
}

func TestKeepUsesBaseAndSuffixesWithoutNesting(t *testing.T) {
	root := t.TempDir()
	queue := newDownloadQueueWithWorkers(nil, 1)
	settings := queueSettings()
	settings.SameName = "keep"
	settings.MinFreeGB = 0
	queue.applyDownloadPolicy(settings)

	base := filepath.Join(root, "episode.mkv")
	if err := os.WriteFile(base, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := &downloadJob{ID: "keep", Root: root, status: "running"}
	item := downloadItem{RelPath: "episode.mkv", Size: 9}
	key, target, skipped, claimed, message := queue.claimDownloadItem(job, item)
	if message != "" || skipped || !claimed || target != "episode (1).mkv" {
		t.Fatalf("first keep = key %q target %q skipped %v claimed %v message %q", key, target, skipped, claimed, message)
	}
	queue.releaseFile(key)
	if err := os.WriteFile(filepath.Join(root, target), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	job2 := &downloadJob{ID: "keep2", Root: root, status: "running"}
	key, target, skipped, claimed, message = queue.claimDownloadItem(job2, item)
	if message != "" || skipped || !claimed || target != "episode (2).mkv" {
		t.Fatalf("second keep = key %q target %q skipped %v claimed %v message %q", key, target, skipped, claimed, message)
	}
	queue.releaseFile(key)
	if err := os.WriteFile(filepath.Join(root, "episode (2).mkv"), []byte("123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, skipped, claimed, message = queue.claimDownloadItem(&downloadJob{ID: "same", Root: root}, item)
	if message != "" || !skipped || !claimed {
		t.Fatalf("same-size heuristic did not skip: skipped=%v claimed=%v message=%q", skipped, claimed, message)
	}
}

func TestTransferRetriesServerErrorsAndCountsSuccessOnce(t *testing.T) {
	payload := "retry-payload"
	cdnCalls := 0
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cdnCalls++
		if cdnCalls <= 2 {
			http.Error(w, "temporary", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, payload)
	}))
	defer cdn.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":200,"code":0,"data":[{"download_url":"`+cdn.URL+`"}]}`)
	}))
	defer api.Close()

	originalWait := downloadRetryWait
	downloadRetryWait = func(context.Context, time.Duration) error { return nil }
	defer func() { downloadRetryWait = originalWait }()

	queue := newDownloadQueueWithWorkers(nil, 1)
	settings := queueSettings()
	settings.Retries = 2
	settings.RetryIntervalSeconds = 15
	queue.applyDownloadPolicy(settings)
	client := quark.New("")
	client.SetBaseURL(api.URL, api.URL)
	job := &downloadJob{TaskName: "retry", Root: t.TempDir(), Client: client}
	result := queue.transfer(job, context.Background(), downloadItem{
		RelPath: "retry.bin", FID: "fid", Size: int64(len(payload)),
	})
	if result != transferDone || cdnCalls != 3 {
		t.Fatalf("result=%v calls=%d message=%q", result, cdnCalls, job.view().Message)
	}
	view := job.view()
	if view.Done != 1 || view.Failed != 0 || view.Bytes != int64(len(payload)) {
		t.Fatalf("view=%+v", view)
	}
}

func TestDownloadPolicyValidationAndRuntimeFallback(t *testing.T) {
	valid := []string{
		`{"rate_limit_mibps":0}`,
		`{"rate_limit_mibps":10000}`,
		`{"retries":0}`,
		`{"retries":20}`,
		`{"retry_interval_seconds":1}`,
		`{"retry_interval_seconds":600}`,
		`{"download_window":"23:00-07:00"}`,
		`{"download_window":"00:00-00:00"}`,
		`{"same_name":"skip"}`,
		`{"same_name":"overwrite"}`,
		`{"same_name":"keep"}`,
	}
	for _, raw := range valid {
		if err := validateLocalDownloadPatch(json.RawMessage(raw)); err != nil {
			t.Fatalf("valid patch %s: %v", raw, err)
		}
	}
	invalid := []string{
		`{"rate_limit_mibps":-1}`, `{"rate_limit_mibps":10001}`,
		`{"rate_limit_mibps":1e999}`, `{"rate_limit_mibps":"fast"}`,
		`{"retries":-1}`, `{"retries":21}`, `{"retries":1.5}`,
		`{"retry_interval_seconds":0}`, `{"retry_interval_seconds":601}`,
		`{"download_window":"9:00-17:00"}`, `{"download_window":"25:00-01:00"}`,
		`{"same_name":"rename"}`,
	}
	for _, raw := range invalid {
		if err := validateLocalDownloadPatch(json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid patch accepted: %s", raw)
		}
	}

	cfg := &quark.Config{}
	if err := cfg.SetKey("local_download", map[string]any{
		"dir": "/vol1/Media", "concurrency": 4, "min_free_gb": 7,
		"rate_limit_mibps": -2, "retries": 99, "same_name": "bad",
		"download_window": "broken", "retry_interval_seconds": 0,
	}); err != nil {
		t.Fatal(err)
	}
	settings := localDownloadFromConfig(cfg)
	if settings.Dir != "/vol1/Media" || settings.Concurrency != 4 || settings.MinFreeGB != 7 ||
		settings.RateLimitMiBPS != 0 || settings.Retries != 0 || settings.SameName != "skip" ||
		settings.RetryIntervalSeconds != 15 || settings.Window != "" {
		t.Fatalf("fallback settings = %+v", settings)
	}
	before := string(cfg.Raw("local_download"))
	_ = localDownloadFromConfig(cfg)
	if after := string(cfg.Raw("local_download")); after != before {
		t.Fatalf("runtime read changed config: %s -> %s", before, after)
	}
}

func TestDownloadWindowKeepsBatchQueuedUntilPolicyOpens(t *testing.T) {
	queue := newDownloadQueueWithWorkers(nil, 1)
	now := time.Now()
	start := (now.Hour() + 2) % 24
	end := (start + 1) % 24
	settings := queueSettings()
	settings.Window = fmt.Sprintf("%02d:00-%02d:00", start, end)
	allowed, err := inDownloadWindow(settings.Window, now)
	if err != nil || allowed {
		t.Fatalf("test window %q unexpectedly open at %v", settings.Window, now)
	}
	queue.applyDownloadPolicy(settings)
	job := &downloadJob{
		TaskName: "window", Root: t.TempDir(),
		Items: []downloadItem{{RelPath: "a.mkv", FID: "fid"}},
	}
	if id := queue.Enqueue(job); id == "" {
		t.Fatal("enqueue failed")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		view := job.view()
		if view.Status == "queued" && strings.Contains(view.Message, "等待下载时段") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if view := job.view(); view.Status != "queued" || !strings.Contains(view.Message, "等待下载时段") {
		t.Fatalf("batch was dispatched outside window: %+v", view)
	}
	settings.Window = ""
	queue.applyDownloadPolicy(settings)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if status := job.currentStatus(); status != "queued" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("config update did not wake the window-gated batch")
}

func queueSettings() localDownloadSettings {
	return localDownloadSettings{
		Concurrency: 1, MinFreeGB: 0, RateLimitMiBPS: 0,
		Retries: 0, RetryIntervalSeconds: 15, SameName: "skip",
	}
}
