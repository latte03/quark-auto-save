package server

import (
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

// TestBatchedDiskLowMergesWithDownloadFailed keeps both events of a full-disk
// failure in one merged message instead of pushing twice.
func TestBatchedDiskLowMergesWithDownloadFailed(t *testing.T) {
	queue, recorder := newBatchedEventQueue(t, nil, 40*time.Millisecond, time.Second)
	job := &downloadJob{ID: "dl-merge-low", TaskName: "磁盘测试", Root: t.TempDir()}
	job.fail(ensureFreeSpace(job.Root, 1<<20))
	queue.raiseEvent(job, "failed")

	recorder.waitHit(t)
	recorder.expectNoMore(t)
	titles, bodies := recorder.seen()
	want := notify.TitlePrefix + "磁盘空间不足、下载失败"
	if len(titles) != 1 || titles[0] != want {
		t.Fatalf("titles = %v, want [%q]", titles, want)
	}
	if !strings.Contains(bodies[0], "—— 磁盘空间不足 ——") || !strings.Contains(bodies[0], "—— 下载失败 ——") {
		t.Fatalf("合并正文缺少分节：%q", bodies[0])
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
	if len(titles) != 2 {
		t.Fatalf("titles = %v", titles)
	}
	if titles[0] != notify.EventTitle(notify.EventDiskLow) || titles[1] != notify.EventTitle(notify.EventDownloadFailed) {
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
