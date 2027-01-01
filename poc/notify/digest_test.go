package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDigestStoreAggregatesAndFlushesSuccesses(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	at := time.Date(2027, 1, 1, 10, 7, 0, 0, time.Local)
	store.now = func() time.Time { return at }
	if results := store.RecordSuccess(SuccessNotice{
		Category: "save", Target: "task:A", Label: "任务A", Count: 2,
	}); results != nil {
		t.Fatalf("RecordSuccess sent immediately: %v", results)
	}
	store.RecordSuccess(SuccessNotice{
		Category: "save", Target: "task:A", Label: "任务A", Count: 3,
	})
	store.RecordSuccess(SuccessNotice{
		Category: "download", Target: "download:/nas", Label: "任务A",
		Count: 4, Bytes: 2 << 20,
	})
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("success escaped digest window: %v", seen)
	}

	results := store.Flush(context.Background())
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("Flush results = %+v", results)
	}
	titles, bodies := recorder.messages()
	if len(titles) != 1 || !strings.Contains(titles[0], "成功摘要") {
		t.Fatalf("titles = %v", titles)
	}
	for _, want := range []string{
		"转存（1 个任务，共 5 项）",
		"- 任务A：5 项",
		"下载（1 个批次，完成 4 个文件，2.0 MB）",
	} {
		if !strings.Contains(bodies[0], want) {
			t.Fatalf("digest missing %q:\n%s", want, bodies[0])
		}
	}
	// 清空后再次 Flush 不应重发或丢新项。
	store.RecordSuccess(SuccessNotice{
		Category: "sign", Target: "sign:1", Label: "账号1", Count: 1, Detail: "+10 MB",
	})
	store.Flush(context.Background())
	titles, _ = recorder.messages()
	if len(titles) != 2 || !strings.Contains(titles[1], "成功摘要") {
		t.Fatalf("titles after second Flush = %v", titles)
	}
}

func TestDigestStorePersistsPendingAcrossRestart(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	path := filepath.Join(t.TempDir(), "notification_state.json")
	first := NewDigestStore(path, New(io.Discard), func() Config { return cfg }, nil)
	first.RecordSuccess(SuccessNotice{
		Category: "save", Target: "task:A", Label: "任务A", Count: 1,
	})
	first.Close()

	second := NewDigestStore(path, New(io.Discard), func() Config { return cfg }, nil)
	defer second.Close()
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("restart sent pending digest early: %v", seen)
	}
	second.Flush(context.Background())
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("restored pending digest sent %d times", len(seen))
	}
}

func TestDigestStoreDedupsIncidentUntilRecovery(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	first := store.RecordFailure(EventTaskFailed, "task:A", "分享失效", "任务A", "任务：A\n原因：分享失效")
	if len(first) != 1 || first[0].Err != nil {
		t.Fatalf("first failure = %+v", first)
	}
	if repeated := store.RecordFailure(EventTaskFailed, "task:A", "分享失效", "任务A", "任务：A\n原因：分享失效"); repeated != nil {
		t.Fatalf("same incident repeated: %+v", repeated)
	}
	if changed := store.RecordFailure(EventTaskFailed, "task:A", "下载失败", "任务A", "任务：A\n原因：下载失败"); len(changed) != 1 {
		t.Fatalf("changed reason was not delivered: %+v", changed)
	}
	store.RecordSuccess(SuccessNotice{
		Category: "save", Target: "task:A", Label: "任务A", Count: 1,
	})
	if seen := recorder.seen(); len(seen) != 2 {
		t.Fatalf("recovery should wait for digest, pushes = %v", seen)
	}
	store.Flush(context.Background())
	titles, bodies := recorder.messages()
	if len(titles) != 3 || !strings.Contains(titles[2], "成功摘要") {
		t.Fatalf("titles = %v", titles)
	}
	for _, want := range []string{"已恢复（1 项）", "任务A", "任务失败"} {
		if !strings.Contains(bodies[2], want) {
			t.Fatalf("recovery digest missing %q:\n%s", want, bodies[2])
		}
	}
}

func TestDigestStoreRetriesIncidentAfterChannelConfigurationAppears(t *testing.T) {
	recorder, ready := startRecorder(t, nil)
	active := Config{}
	store := NewDigestStore("", New(io.Discard), func() Config { return active }, nil)
	if results := store.RecordFailure(EventTaskFailed, "task:A", "x", "A", "任务：A\n原因：失败"); results != nil {
		t.Fatalf("failure without channel returned results: %+v", results)
	}
	active = ready
	if results := store.RecordFailure(EventTaskFailed, "task:A", "x", "A", "任务：A\n原因：失败"); len(results) != 1 || results[0].Err != nil {
		t.Fatalf("failure was suppressed after channel appeared: %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("channel appeared but incident was not delivered: %v", seen)
	}
}

func TestDigestStoreDisabledEventStillSummarizesRecovery(t *testing.T) {
	recorder, cfg := startRecorder(t, []any{EventDownloadFailed})
	cfg[SuccessDigestMinutesKey] = "5"
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	emitter := NewEmitter(New(io.Discard), cfg)
	emitter.SetDelivery(store.DeliverAlert)

	failure := Alert{
		Event: EventDownloadFailed, Key: "fail-1", Content: "任务：A\n原因：网络中断",
		IncidentKey: "download:A", Fingerprint: "网络中断",
	}
	if results := emitter.EmitAlert(context.Background(), failure); len(results) != 1 || results[0].Err != nil {
		t.Fatalf("initial failure = %+v", results)
	}
	if results := emitter.EmitAlert(context.Background(), Alert{
		Event: EventDownloadDone, Key: "done-1",
		Success: &SuccessNotice{Category: "download", Target: "download:A", Count: 1},
	}); results != nil {
		t.Fatalf("disabled success sent: %+v", results)
	}
	if results := store.Flush(context.Background()); len(results) != 1 || results[0].Err != nil {
		t.Fatalf("delivered incident recovery = %+v", results)
	}
	titles, bodies := recorder.messages()
	if len(titles) != 2 || !strings.Contains(bodies[1], "已恢复（1 项）") ||
		strings.Contains(bodies[1], "下载（") {
		t.Fatalf("recovery-only digest = %v / %q", titles, bodies)
	}

	failure.Key = "fail-2"
	if results := emitter.EmitAlert(context.Background(), failure); len(results) != 1 {
		t.Fatalf("same failure after disabled recovery = %+v", results)
	}
	if titles, _ := recorder.messages(); len(titles) != 3 {
		t.Fatalf("titles = %v", titles)
	}
}

func TestDigestStoreDisabledFailureCanSendAfterEventEnabled(t *testing.T) {
	recorder, cfg := startRecorder(t, []any{EventDownloadDone})
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	emitter := NewEmitter(New(io.Discard), cfg)
	emitter.SetDelivery(store.DeliverAlert)
	alert := Alert{
		Event: EventDiskLow, Key: "low-1", Content: "任务：A\n可用空间不足",
		IncidentKey: "storage:/nas", Fingerprint: "disk_low",
	}
	if results := emitter.EmitAlert(context.Background(), alert); results != nil {
		t.Fatalf("disabled failure sent: %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("disabled failure pushed: %v", seen)
	}

	cfg["events"] = []string{EventDiskLow}
	emitter.Rebind(cfg)
	if results := emitter.EmitAlert(context.Background(), alert); len(results) != 1 || results[0].Err != nil {
		t.Fatalf("re-enabled failure = %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("re-enabled failure pushes = %v", seen)
	}
}

func TestDigestStoreSuppressedSuccessStillSummarizesRecovery(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	if results := store.RecordFailure(EventTaskFailed, "task:A", "x", "A", "任务：A\n原因：失败"); len(results) != 1 {
		t.Fatalf("initial failure = %+v", results)
	}
	store.RecordSuccess(SuccessNotice{
		Category: "save", Target: "task:A", Label: "A", Count: 1,
		SuppressSuccess: true,
	})
	if results := store.Flush(context.Background()); len(results) != 1 || results[0].Err != nil {
		t.Fatalf("recovery digest = %+v", results)
	}
	titles, bodies := recorder.messages()
	if len(titles) != 2 || !strings.Contains(bodies[1], "已恢复（1 项）") ||
		strings.Contains(bodies[1], "转存（") {
		t.Fatalf("suppressed success leaked into recovery digest: %v / %q", titles, bodies)
	}
	if results := store.RecordFailure(EventTaskFailed, "task:A", "x", "A", "任务：A\n原因：失败"); len(results) != 1 {
		t.Fatalf("resolved incident did not alert again: %+v", results)
	}
	if seen, _ := recorder.messages(); len(seen) != 3 {
		t.Fatalf("failure pushes = %v", seen)
	}
}

func TestDigestStoreNeverDeliveredIncidentRecoversSilently(t *testing.T) {
	recorder, cfg := startRecorder(t, []any{EventTaskFailed})
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	emitter := NewEmitter(New(io.Discard), cfg)
	emitter.SetDelivery(store.DeliverAlert)
	if results := emitter.EmitAlert(context.Background(), Alert{
		Event: EventDownloadFailed, Key: "fail-1", Content: "下载失败",
		IncidentKey: "download:A", Fingerprint: "network",
	}); results != nil {
		t.Fatalf("disabled failure sent: %+v", results)
	}
	emitter.EmitAlert(context.Background(), Alert{
		Event: EventDownloadDone, Key: "done-1",
		Success: &SuccessNotice{
			Category: "download", Target: "download:A", Count: 1, SuppressSuccess: true,
		},
	})
	if results := store.Flush(context.Background()); results != nil {
		t.Fatalf("never-delivered incident produced recovery: %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("never-delivered incident pushed: %v", seen)
	}
}

func TestDigestStoreKeepsPendingAfterFailedDelivery(t *testing.T) {
	attempts := 0
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(failing.Close)
	failedCfg := Config{
		"BARK_PUSH":             failing.URL + "/push",
		SuccessDigestMinutesKey: "5",
	}
	path := filepath.Join(t.TempDir(), "notification_state.json")
	at := time.Date(2027, 1, 1, 10, 7, 0, 0, time.Local)
	first := NewDigestStore(path, New(io.Discard), func() Config { return failedCfg }, nil)
	first.now = func() time.Time { return at }
	first.RecordSuccess(SuccessNotice{
		Category: "save", Target: "task:A", Label: "任务A", Count: 1,
	})
	results := first.Flush(context.Background())
	if len(results) != 1 || results[0].Err == nil || attempts != 1 {
		t.Fatalf("failed Flush = %+v, attempts=%d", results, attempts)
	}
	wantRetry := time.Date(2027, 1, 1, 10, 10, 0, 0, time.Local)
	if len(first.state.Pending) != 1 || !first.state.RetryAfter.Equal(wantRetry) {
		t.Fatalf("pending=%d retry=%v, want retry %v", len(first.state.Pending), first.state.RetryAfter, wantRetry)
	}
	first.Close()

	recorder, workingCfg := startRecorder(t, nil)
	second := NewDigestStore(path, New(io.Discard), func() Config { return workingCfg }, nil)
	defer second.Close()
	if results := second.Flush(context.Background()); len(results) != 1 || results[0].Err != nil {
		t.Fatalf("retry Flush = %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("retried digest pushes = %v", seen)
	}
}

func TestDigestStoreRecoversInFlightAfterCrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notification_state.json")
	at := time.Now()
	raw, err := json.Marshal(digestState{
		Version: digestStateVersion,
		InFlight: []digestEntry{{
			Category: "save", Target: "task:A", Label: "任务A", Count: 1,
			Occurrences: 1, FirstAt: at, LastAt: at,
		}},
		Incidents: map[string]incidentRecord{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	recorder, cfg := startRecorder(t, nil)
	store := NewDigestStore(path, New(io.Discard), func() Config { return cfg }, nil)
	defer store.Close()
	if results := store.Flush(context.Background()); len(results) != 1 || results[0].Err != nil {
		t.Fatalf("recovered in-flight Flush = %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("recovered in-flight pushes = %v", seen)
	}
	if len(store.state.InFlight) != 0 {
		t.Fatalf("InFlight was not acknowledged: %+v", store.state.InFlight)
	}
}

func TestDigestStoreDisableClearsSuccessButFailureStillWorks(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	cfg[SuccessDigestMinutesKey] = "0"
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	store.RecordSuccess(SuccessNotice{Category: "save", Target: "task:A", Count: 1})
	if results := store.Flush(context.Background()); results != nil {
		t.Fatalf("disabled digest sent: %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("disabled digest sent: %v", seen)
	}
	if results := store.RecordFailure(EventTaskFailed, "task:A", "x", "A", "失败"); len(results) != 1 {
		t.Fatalf("immediate failure was disabled: %+v", results)
	}
}

func TestDigestStoreReconfigureDisablesPendingWindow(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	store := NewDigestStore("", New(io.Discard), func() Config { return cfg }, nil)
	store.RecordSuccess(SuccessNotice{Category: "save", Target: "task:A", Count: 1})
	cfg[SuccessDigestMinutesKey] = "0"
	store.Reconfigure()
	if results := store.Flush(context.Background()); results != nil {
		t.Fatalf("reconfigured disabled store sent: %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("reconfigured disabled store sent: %v", seen)
	}
}

func TestDigestStoreFixedBoundaryAndRenderingLimit(t *testing.T) {
	at := time.Date(2027, 1, 1, 10, 7, 30, 0, time.Local)
	due := nextDigestBoundary(at, 10*time.Minute)
	want := time.Date(2027, 1, 1, 10, 10, 0, 0, time.Local)
	if !due.Equal(want) {
		t.Fatalf("boundary = %v, want %v", due, want)
	}
	items := make([]digestEntry, 0, 20)
	for index := 0; index < 20; index++ {
		items = append(items, digestEntry{
			Category: "save", Target: string(rune('a' + index)), Label: "任务",
			Count: 1000,
		})
	}
	_, body := RenderDigest(items, at.Truncate(10*time.Minute), want)
	if len([]rune(body)) > 3600 {
		t.Fatalf("digest body is not capped: %d runes", len([]rune(body)))
	}
	if strings.Count(body, "\n- 任务") > 12 || !strings.Contains(body, "另有 8 项") {
		t.Fatalf("digest detail cap failed:\n%s", body)
	}
}

func TestSuccessDigestIntervalConfig(t *testing.T) {
	t.Setenv(SuccessDigestMinutesKey, "")
	if got := (Config{}).SuccessDigestInterval(); got != 10*time.Minute {
		t.Fatalf("default interval = %v", got)
	}
	if got := (Config{SuccessDigestMinutesKey: "5"}).SuccessDigestInterval(); got != 5*time.Minute {
		t.Fatalf("five-minute interval = %v", got)
	}
	if got := (Config{SuccessDigestMinutesKey: "0"}).SuccessDigestInterval(); got != 0 {
		t.Fatalf("disabled interval = %v", got)
	}
	if got := (Config{SuccessDigestMinutesKey: "bad"}).SuccessDigestInterval(); got != 10*time.Minute {
		t.Fatalf("invalid interval did not fall back: %v", got)
	}
	if got := (Config{SuccessDigestMinutesKey: "9999"}).SuccessDigestInterval(); got != 24*time.Hour {
		t.Fatalf("oversized interval = %v", got)
	}
	t.Setenv(SuccessDigestMinutesKey, "30")
	if got := (Config{SuccessDigestMinutesKey: "5"}).SuccessDigestInterval(); got != 30*time.Minute {
		t.Fatalf("environment override = %v", got)
	}
}
