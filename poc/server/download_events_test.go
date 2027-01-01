package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"qas-poc/notify"
)

// eventRecorder is one channel that remembers what the event layer pushed and
// signals every push, so a test can tell "one push" from "two pushes".
type eventRecorder struct {
	mu     sync.Mutex
	titles []string
	bodies []string
	hits   chan struct{}
}

func newEventRecorder() *eventRecorder {
	return &eventRecorder{hits: make(chan struct{}, 8)}
}

func (r *eventRecorder) serve(w http.ResponseWriter, request *http.Request) {
	var payload map[string]any
	_ = json.NewDecoder(request.Body).Decode(&payload)
	title, _ := payload["title"].(string)
	body, _ := payload["body"].(string)
	r.mu.Lock()
	r.titles = append(r.titles, title)
	r.bodies = append(r.bodies, body)
	r.mu.Unlock()
	select {
	case r.hits <- struct{}{}:
	default:
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 200})
}

func (r *eventRecorder) seen() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.titles...), append([]string(nil), r.bodies...)
}

// waitHit waits for the next push.
func (r *eventRecorder) waitHit(t *testing.T) {
	t.Helper()
	select {
	case <-r.hits:
	case <-time.After(5 * time.Second):
		t.Fatal("没有在超时前收到推送")
	}
}

// expectNoMore waits a while to prove that no further push arrives.
func (r *eventRecorder) expectNoMore(t *testing.T) {
	t.Helper()
	select {
	case <-r.hits:
		t.Fatal("多推送了一条（应只推一次）")
	case <-time.After(300 * time.Millisecond):
	}
}

// eventChannel starts a Bark-shaped channel and returns it with the encoded push
// configuration that points at it.
func eventChannel(t *testing.T, events any) (*eventRecorder, []byte) {
	t.Helper()
	recorder := newEventRecorder()
	server := httptest.NewServer(http.HandlerFunc(recorder.serve))
	t.Cleanup(server.Close)
	values := map[string]any{"BARK_PUSH": server.URL + "/push"}
	if events != nil {
		values["events"] = events
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	return recorder, encoded
}

// withNotifyBatch shrinks the event batching window for the duration of a test.
func withNotifyBatch(t *testing.T, quiet, maxWait time.Duration) {
	t.Helper()
	previousQuiet, previousMax := notifyBatchQuiet, notifyBatchMaxWait
	notifyBatchQuiet, notifyBatchMaxWait = quiet, maxWait
	t.Cleanup(func() {
		notifyBatchQuiet, notifyBatchMaxWait = previousQuiet, previousMax
	})
}

// newEventQueue builds a queue that carries only the alert emitter: the event
// layer must work without the persistence writer and without a transfer. The
// batching window is disabled so every event is pushed synchronously.
func newEventQueue(t *testing.T, events any) (*downloadQueue, *eventRecorder) {
	t.Helper()
	return newBatchedEventQueue(t, events, 0, 0)
}

// newBatchedEventQueue is newEventQueue with an explicit merge window.
func newBatchedEventQueue(t *testing.T, events any, quiet, maxWait time.Duration) (*downloadQueue, *eventRecorder) {
	t.Helper()
	withNotifyBatch(t, quiet, maxWait)
	recorder, encoded := eventChannel(t, events)
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, logger: log.New(io.Discard, "", 0)}
	queue.bindAlerts(notify.New(io.Discard), notify.Decode(encoded))
	return queue, recorder
}

// newRoutedEventQueue uses the production delivery path: failures pass through
// durable incident dedup, while download successes accumulate in one digest.
func newRoutedEventQueue(t *testing.T, events any) (*downloadQueue, *eventRecorder, *notify.DigestStore) {
	t.Helper()
	recorder, encoded := eventChannel(t, events)
	cfg := notify.Decode(encoded)
	sender := notify.New(io.Discard)
	store := notify.NewDigestStore("", sender, func() notify.Config { return cfg }, nil)
	t.Cleanup(store.Close)
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, logger: log.New(io.Discard, "", 0)}
	queue.bindAlerts(sender, cfg)
	queue.alertEmitter().SetDelivery(store.DeliverAlert)
	return queue, recorder, store
}

// TestBatchedEventsMergeIntoOneMessage pins the merging behavior: two batches
// finishing inside the window arrive as one push carrying both bodies.
func TestBatchedEventsMergeIntoOneMessage(t *testing.T) {
	queue, recorder := newBatchedEventQueue(t, nil, 40*time.Millisecond, time.Second)
	first := &downloadJob{ID: "dl-merge-1", TaskName: "第一批", Root: "/vol2/tv/第一批"}
	first.status, first.done = "done", 1
	second := &downloadJob{ID: "dl-merge-2", TaskName: "第二批", Root: "/vol2/tv/第二批"}
	second.status, second.done = "done", 2
	queue.finishJob(first, "done")
	queue.finishJob(second, "done")

	recorder.waitHit(t)
	recorder.expectNoMore(t)
	titles, bodies := recorder.seen()
	if len(titles) != 1 || titles[0] != notify.EventTitle(notify.EventDownloadDone) {
		t.Fatalf("titles = %v", titles)
	}
	if !strings.Contains(bodies[0], "第一批") || !strings.Contains(bodies[0], "第二批") {
		t.Fatalf("合并后的正文缺少批次：%q", bodies[0])
	}
}

// TestBatchedDiskLowSuppressesRedundantDownloadFailed keeps one actionable
// root-cause alert for a full-disk failure instead of also reporting the
// derived download_failed event.
func TestBatchedDiskLowSuppressesRedundantDownloadFailed(t *testing.T) {
	queue, recorder := newBatchedEventQueue(t, nil, 40*time.Millisecond, time.Second)
	job := &downloadJob{ID: "dl-merge-low", TaskName: "磁盘测试", Root: t.TempDir()}
	job.fail(ensureFreeSpace(job.Root, 1<<20))
	queue.raiseEvent(job, "failed")

	recorder.waitHit(t)
	recorder.expectNoMore(t)
	titles, bodies := recorder.seen()
	want := notify.TitlePrefix + "磁盘空间不足"
	if len(titles) != 1 || titles[0] != want {
		t.Fatalf("titles = %v, want [%q]", titles, want)
	}
	if !strings.Contains(bodies[0], "可用空间不足") || strings.Contains(bodies[0], "下载失败") {
		t.Fatalf("根因告警正文不正确：%q", bodies[0])
	}
}

func TestRoutedDownloadSuccessesShareOneDigest(t *testing.T) {
	queue, recorder, store := newRoutedEventQueue(t, nil)
	root := t.TempDir()
	first := &downloadJob{ID: "dl-digest-1", TaskName: "第一批", Root: root}
	first.status, first.done, first.bytes = "done", 2, 1<<20
	second := &downloadJob{ID: "dl-digest-2", TaskName: "第二批", Root: root}
	second.status, second.done, second.bytes = "done", 3, 2<<20
	queue.finishJob(first, "done")
	queue.finishJob(second, "done")

	if titles, _ := recorder.seen(); len(titles) != 0 {
		t.Fatalf("download success was pushed immediately: %v", titles)
	}
	results := store.Flush(context.Background())
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("digest results = %+v", results)
	}
	titles, bodies := recorder.seen()
	if len(titles) != 1 || !strings.Contains(titles[0], "成功摘要") {
		t.Fatalf("titles = %v", titles)
	}
	if !strings.Contains(bodies[0], "下载（2 个批次，完成 5 个文件，3.0 MB）") {
		t.Fatalf("download digest not aggregated:\n%s", bodies[0])
	}
	if !strings.Contains(bodies[0], "第一批") || !strings.Contains(bodies[0], "第二批") {
		t.Fatalf("download digest lost task identity:\n%s", bodies[0])
	}
}

func TestRoutedDownloadRecoveryIsPerTask(t *testing.T) {
	queue, recorder, store := newRoutedEventQueue(t, nil)
	root := t.TempDir()

	failedA := &downloadJob{ID: "dl-A-1", TaskName: "任务A", Root: root}
	failedA.fail("网络中断")
	queue.raiseEvent(failedA, "failed")
	if titles, _ := recorder.seen(); len(titles) != 1 {
		t.Fatalf("task A failure titles = %v", titles)
	}

	doneB := &downloadJob{ID: "dl-B-1", TaskName: "任务B", Root: root}
	doneB.status, doneB.done = "done", 1
	queue.finishJob(doneB, "done")
	store.Flush(context.Background())
	titles, bodies := recorder.seen()
	if len(titles) != 2 || strings.Contains(bodies[1], "已恢复") {
		t.Fatalf("task B falsely recovered task A: %v / %q", titles, bodies)
	}

	failedAgain := &downloadJob{ID: "dl-A-2", TaskName: "任务A", Root: root}
	failedAgain.fail("网络中断")
	queue.raiseEvent(failedAgain, "failed")
	if titles, _ := recorder.seen(); len(titles) != 2 {
		t.Fatalf("still-active task A failure repeated: %v", titles)
	}

	doneA := &downloadJob{ID: "dl-A-3", TaskName: "任务A", Root: root}
	doneA.status, doneA.done = "done", 1
	queue.finishJob(doneA, "done")
	store.Flush(context.Background())
	titles, bodies = recorder.seen()
	if len(titles) != 3 || !strings.Contains(bodies[2], "已恢复（1 项）") ||
		!strings.Contains(bodies[2], "任务A") {
		t.Fatalf("task A recovery missing: %v / %q", titles, bodies)
	}
}

func TestRoutedDownloadSuccessCannotClearTaskSaveFailure(t *testing.T) {
	queue, recorder, store := newRoutedEventQueue(t, nil)
	root := t.TempDir()
	if results := store.RecordFailure(
		notify.EventTaskFailed, "task:任务A", "分享失效", "任务A", "任务：任务A\n原因：分享失效",
	); len(results) != 1 {
		t.Fatalf("task failure = %+v", results)
	}
	done := &downloadJob{ID: "dl-old-files", TaskName: "任务A", Root: root}
	done.status, done.done = "done", 1
	queue.finishJob(done, "done")
	store.Flush(context.Background())
	titles, bodies := recorder.seen()
	if len(titles) != 2 || strings.Contains(bodies[1], "已恢复") {
		t.Fatalf("old-file download falsely cleared save failure: %v / %q", titles, bodies)
	}
	if results := store.RecordFailure(
		notify.EventTaskFailed, "task:任务A", "分享失效", "任务A", "任务：任务A\n原因：分享失效",
	); results != nil {
		t.Fatalf("still-active save failure repeated: %+v", results)
	}
}

func TestRoutedDiskLowIgnoresChangingSpaceNumbers(t *testing.T) {
	queue, recorder, _ := newRoutedEventQueue(t, nil)
	root := t.TempDir()
	first := &downloadJob{ID: "dl-low-a", TaskName: "任务A", Root: root}
	first.fail("可用空间不足：剩余 1 GB，至少需要预留 2 GB")
	queue.raiseEvent(first, "failed")
	second := &downloadJob{ID: "dl-low-b", TaskName: "任务B", Root: root}
	second.fail("可用空间不足：剩余 512 MB，至少需要预留 2 GB")
	queue.raiseEvent(second, "failed")
	titles, _ := recorder.seen()
	if len(titles) != 1 || !strings.Contains(titles[0], "磁盘空间不足") {
		t.Fatalf("changing free-space numbers repeated disk alert: %v", titles)
	}
}

func TestDownloadFailureFingerprintIgnoresFileName(t *testing.T) {
	cases := []struct {
		first  string
		second string
		want   string
	}{
		{"Show/E01.mkv: HTTP 503 Service Unavailable", "Show/E02.mkv: HTTP 503 Service Unavailable", "http_503"},
		{"E01.mkv: no space left on device", "E02.mkv: no space left on device", "disk_write_no_space"},
		{"Show/E01.mkv: custom upstream failure", "Show/E02.mkv: custom upstream failure", "custom upstream failure"},
	}
	for _, tc := range cases {
		first := downloadFailureFingerprint(tc.first)
		second := downloadFailureFingerprint(tc.second)
		if first != tc.want || second != tc.want {
			t.Errorf("fingerprints = %q / %q, want %q", first, second, tc.want)
		}
	}
}

func TestRoutedDownloadFailureDedupsAndRecoveryEntersDigest(t *testing.T) {
	queue, recorder, store := newRoutedEventQueue(t, nil)
	root := t.TempDir()
	first := &downloadJob{ID: "dl-fail-1", TaskName: "任务A", Root: root}
	first.fail("网络中断")
	queue.raiseEvent(first, "failed")
	second := &downloadJob{ID: "dl-fail-2", TaskName: "任务A", Root: root}
	second.fail("网络中断")
	queue.raiseEvent(second, "failed")
	if titles, _ := recorder.seen(); len(titles) != 1 {
		t.Fatalf("same root cause pushed %d times: %v", len(titles), titles)
	}

	done := &downloadJob{ID: "dl-recovered", TaskName: "任务A", Root: root}
	// 文件已存在时 done=0；虽然没有新的成功项，但成功完成本身应清除故障事故。
	done.status, done.done = "done", 0
	queue.finishJob(done, "done")
	store.Flush(context.Background())
	titles, bodies := recorder.seen()
	if len(titles) != 2 || !strings.Contains(titles[1], "成功摘要") {
		t.Fatalf("titles = %v", titles)
	}
	if !strings.Contains(bodies[1], "已恢复（1 项）") || !strings.Contains(bodies[1], "下载失败") {
		t.Fatalf("recovery missing from digest:\n%s", bodies[1])
	}
	if strings.Contains(bodies[1], "下载（") {
		t.Fatalf("no-change retry entered the success section:\n%s", bodies[1])
	}
}

func TestRoutedDiskLowRecoversWithStorageTarget(t *testing.T) {
	queue, recorder, store := newRoutedEventQueue(t, nil)
	root := t.TempDir()
	first := &downloadJob{ID: "dl-low-1", TaskName: "任务A", Root: root}
	first.fail(ensureFreeSpace(root, 1<<20))
	queue.raiseEvent(first, "failed")
	if titles, _ := recorder.seen(); len(titles) != 1 || !strings.Contains(titles[0], "磁盘空间不足") {
		t.Fatalf("disk_low titles = %v", titles)
	}

	done := &downloadJob{ID: "dl-low-recovered", TaskName: "任务A", Root: root}
	done.status, done.done = "done", 1
	queue.finishJob(done, "done")
	store.Flush(context.Background())
	titles, bodies := recorder.seen()
	if len(titles) != 2 || !strings.Contains(bodies[1], "已恢复（1 项）") {
		t.Fatalf("disk_low recovery missing: %v / %q", titles, bodies)
	}

	again := &downloadJob{ID: "dl-low-2", TaskName: "任务A", Root: root}
	again.fail(ensureFreeSpace(root, 1<<20))
	queue.raiseEvent(again, "failed")
	titles, _ = recorder.seen()
	if len(titles) != 3 || !strings.Contains(titles[2], "磁盘空间不足") {
		t.Fatalf("new disk_low after recovery was suppressed: %v", titles)
	}
}

func TestDiskLowReasonMatchesEnsureFreeSpace(t *testing.T) {
	// 空间检查留在 download_fs.go，事件层靠它的文案识别"磁盘不足"；这里的
	// 用例会在文案改动时失败，避免静默丢掉 disk_low 告警。
	message := ensureFreeSpace(t.TempDir(), 1<<20)
	if message == "" {
		t.Fatal("阈值不可能满足时必须返回空间不足文案")
	}
	if got := diskLowReason(message); got != message {
		t.Fatalf("diskLowReason(%q) = %q", message, got)
	}
	if got := diskLowReason("获取下载地址失败: EOF"); got != "" {
		t.Fatalf("无关失败被当成磁盘不足: %q", got)
	}
}

func TestFailedBatchAlertsDiskLowOnce(t *testing.T) {
	queue, recorder := newEventQueue(t, nil)
	job := &downloadJob{ID: "dl-low", TaskName: "磁盘测试", Root: t.TempDir()}
	job.fail(ensureFreeSpace(job.Root, 1<<20))
	// 同一批次在重试/多处失败信号下也会重复走到终止路径。
	for i := 0; i < 3; i++ {
		queue.raiseEvent(job, "failed")
	}
	titles, bodies := recorder.seen()
	if len(titles) != 1 {
		t.Fatalf("titles = %v", titles)
	}
	if titles[0] != notify.EventTitle(notify.EventDiskLow) {
		t.Fatalf("titles = %v", titles)
	}
	if !strings.Contains(bodies[0], "可用空间不足") {
		t.Fatalf("disk_low body = %q", bodies[0])
	}
}

func TestDoneBatchAlertsDownloadDone(t *testing.T) {
	queue, recorder := newEventQueue(t, nil)
	finished := make(chan string, 1)
	job := &downloadJob{
		ID:       "dl-done",
		TaskName: "完成测试",
		Root:     "/vol2/tv/完成测试",
		OnFinish: func(status string) { finished <- status },
	}
	job.status = "done"
	job.done = 2
	job.skipped = 1
	job.bytes = 2048
	queue.finishJob(job, "done")

	if status := <-finished; status != "done" {
		t.Fatalf("OnFinish status = %q", status)
	}
	titles, bodies := recorder.seen()
	if len(titles) != 1 || titles[0] != notify.EventTitle(notify.EventDownloadDone) {
		t.Fatalf("titles = %v", titles)
	}
	if !strings.Contains(bodies[0], "完成 2，跳过 1") || !strings.Contains(bodies[0], "2.0 KB") {
		t.Fatalf("body = %q", bodies[0])
	}
}

func TestCanceledBatchAlertsNothing(t *testing.T) {
	queue, recorder := newEventQueue(t, nil)
	job := &downloadJob{ID: "dl-cancel", TaskName: "取消测试", Root: "/vol2/tv/取消测试"}
	queue.finishJob(job, "canceled")
	if titles, _ := recorder.seen(); len(titles) != 0 {
		t.Fatalf("titles = %v", titles)
	}
}

func TestEventFilterNarrowsPushes(t *testing.T) {
	queue, recorder := newEventQueue(t, []any{"disk_low"})
	job := &downloadJob{ID: "dl-filter", TaskName: "过滤测试", Root: t.TempDir()}
	job.fail(ensureFreeSpace(job.Root, 1<<20))
	queue.raiseEvent(job, "failed")
	// 只开了 disk_low：同一批次失败的 download_failed 不上渠道。
	if titles, _ := recorder.seen(); len(titles) != 1 || titles[0] != notify.EventTitle(notify.EventDiskLow) {
		t.Fatalf("titles = %v", titles)
	}

	queue, recorder = newEventQueue(t, []any{"download_failed"})
	job = &downloadJob{ID: "dl-filter-2", TaskName: "过滤测试", Root: t.TempDir()}
	job.fail(ensureFreeSpace(job.Root, 1<<20))
	queue.raiseEvent(job, "failed")
	if titles, _ := recorder.seen(); len(titles) != 1 || titles[0] != notify.EventTitle(notify.EventDownloadFailed) {
		t.Fatalf("titles = %v", titles)
	}
}

func TestRaiseTaskFailedOncePerRun(t *testing.T) {
	queue, recorder := newEventQueue(t, []any{"task_failed"})
	run := &Run{ID: "run-1"}
	for i := 0; i < 2; i++ {
		raiseTaskFailed(queue.alertEmitter(), run, "任务甲", "分享链接已失效")
	}
	titles, bodies := recorder.seen()
	if len(titles) != 1 || titles[0] != notify.EventTitle(notify.EventTaskFailed) {
		t.Fatalf("titles = %v", titles)
	}
	if !strings.Contains(bodies[0], "任务：任务甲") || !strings.Contains(bodies[0], "原因：分享链接已失效") {
		t.Fatalf("body = %q", bodies[0])
	}
	// 下一次运行是新的主题，同一个任务再失败要再推一次。
	raiseTaskFailed(queue.alertEmitter(), &Run{ID: "run-2"}, "任务甲", "分享链接已失效")
	if titles, _ := recorder.seen(); len(titles) != 2 {
		t.Fatalf("titles = %v", titles)
	}
}

func TestQueueWithoutAlertsStaysQuiet(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}}
	job := &downloadJob{ID: "dl-quiet", TaskName: "静默测试", Root: "/vol2/tv/静默测试"}
	// 没有挂 emitter（测试与恢复批次就是这种状态）：不能 panic，也不能推送。
	queue.finishJob(job, "done")
	queue.raiseEvent(job, "failed")
	raiseTaskFailed(nil, nil, "任务甲", "原因")
}

// TestAlertRebindKeepsOneEmitter pins the idempotency of the binding: run_exec
// re-binds before every run, and a second binding must refresh the existing
// emitter instead of adding one that would push the same event again.
func TestAlertRebindKeepsOneEmitter(t *testing.T) {
	// 只留 download_failed，让"推一次"可以用一次 hit 判断。
	withNotifyBatch(t, 0, 0)
	recorder, encoded := eventChannel(t, []any{"download_failed"})
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, logger: log.New(io.Discard, "", 0)}
	bind := func() {
		queue.bindAlerts(notify.New(io.Discard), notify.Decode(encoded))
	}
	bind()
	first := queue.alertEmitter()
	bind()
	if queue.alertEmitter() != first {
		t.Fatal("重挂产生了第二个 emitter")
	}

	job := &downloadJob{ID: "dl-rebind", TaskName: "重挂测试", Root: t.TempDir()}
	job.fail(ensureFreeSpace(job.Root, 1<<20))
	queue.raiseEvent(job, "failed")
	recorder.waitHit(t)

	// 重挂之后同一个批次的同一事件不能再推：去重记忆跟着 emitter 走，不随重挂清空。
	bind()
	queue.raiseEvent(job, "failed")
	recorder.expectNoMore(t)
	if titles, _ := recorder.seen(); len(titles) != 1 {
		t.Fatalf("titles = %v", titles)
	}
}

// TestRestoredBatchAlertsAtStartup covers the gap a per-run binding leaves: a
// batch restored from downloads.json fails its prepare before any task run has
// happened, and the startup binding in New() must still push once - exactly once.
func TestRestoredBatchAlertsAtStartup(t *testing.T) {
	// 批处理窗口缩小，测试不必等默认的 5 秒。
	withNotifyBatch(t, 20*time.Millisecond, time.Second)
	recorder, encoded := eventChannel(t, []any{"download_failed"})
	dir := t.TempDir()
	config := `{
  "cookie": ["kps=placeholder; sign=placeholder; vcode=placeholder"],
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "push_config": ` + string(encoded) + `
}`
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	// /vol2 还没挂载就是 NAS 重启后最真实的一幕：恢复的批次 prepare 必失败。
	stubMounts(t, []string{"/", "/vol1"}, nil)
	root := "/vol2/qas-restore-alert-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	stored := downloadPersistFile{Jobs: []downloadPersistJob{{
		ID:       "dl-restored",
		TaskName: "恢复任务",
		Root:     root,
		Status:   "running", // 重启必然中断传输，恢复时降级为 queued
		Items:    []downloadPersistItem{{Rel: "01.mkv", FID: "f1", Size: 10}},
	}}}
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, downloadsFileName), data, 0o644); err != nil {
		t.Fatal(err)
	}

	instance, err := New(Options{
		ConfigPath: configPath,
		Version:    "test",
		Logger:     log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if instance.scheduler != nil && instance.scheduler.current != nil {
			instance.scheduler.current.Stop()
		}
	})

	recorder.waitHit(t)
	recorder.expectNoMore(t)
	titles, bodies := recorder.seen()
	if len(titles) != 1 || titles[0] != notify.EventTitle(notify.EventDownloadFailed) {
		t.Fatalf("titles = %v", titles)
	}
	if !strings.Contains(bodies[0], "恢复任务") || !strings.Contains(bodies[0], "未挂载") {
		t.Fatalf("body = %q", bodies[0])
	}
}
