package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// pushRecorder counts the pushes one test channel received and remembers their
// titles, so a test can tell which event actually went out.
type pushRecorder struct {
	mu     sync.Mutex
	titles []string
	bodies []string
}

func (r *pushRecorder) serve(w http.ResponseWriter, request *http.Request) {
	var payload map[string]any
	_ = json.NewDecoder(request.Body).Decode(&payload)
	title, _ := payload["title"].(string)
	content, _ := payload["body"].(string)
	r.mu.Lock()
	r.titles = append(r.titles, title)
	r.bodies = append(r.bodies, content)
	r.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 200})
}

func (r *pushRecorder) messages() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.titles...), append([]string(nil), r.bodies...)
}

func (r *pushRecorder) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.titles...)
}

// startRecorder starts a Bark-shaped channel and returns a config that points
// the sender at it. events is written to push_config.events as-is.
func startRecorder(t *testing.T, events any) (*pushRecorder, Config) {
	t.Helper()
	recorder := &pushRecorder{}
	server := httptest.NewServer(http.HandlerFunc(recorder.serve))
	t.Cleanup(server.Close)
	values := map[string]any{"BARK_PUSH": server.URL + "/push"}
	if events != nil {
		values["events"] = events
	}
	return recorder, decodeConfig(t, values)
}

func newTestEmitter(cfg Config) *Emitter {
	return NewEmitter(New(io.Discard), cfg)
}

func TestEventsDefaultToAllOn(t *testing.T) {
	// 缺省、空数组、空字符串都表示"全开"：老配置不写 events 也照旧收告警。
	cases := []map[string]any{
		{},
		{"events": []any{}},
		{"events": []string{}},
		{"events": ""},
	}
	for _, values := range cases {
		cfg := decodeConfig(t, values)
		got := strings.Join(cfg.EnabledEvents(), ",")
		want := strings.Join(EventNames(), ",")
		if got != want {
			t.Fatalf("EnabledEvents = %q, want %q (config %v)", got, want, values)
		}
	}
}

func TestEventsOnlyDownloadFailed(t *testing.T) {
	recorder, cfg := startRecorder(t, []any{"download_failed"})
	if got := strings.Join(cfg.EnabledEvents(), ","); got != "download_failed" {
		t.Fatalf("EnabledEvents = %q", got)
	}

	emitter := newTestEmitter(cfg)
	ctx := context.Background()
	// 其它事件被过滤掉：不上渠道，也不写推送日志。
	emitter.Emit(ctx, EventDownloadDone, "dl-1", "任务：测试")
	emitter.Emit(ctx, EventDiskLow, "dl-1", "任务：测试")
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("disabled events still pushed: %v", seen)
	}
	emitter.Emit(ctx, EventDownloadFailed, "dl-1", "任务：测试")
	if seen := recorder.seen(); len(seen) != 1 || seen[0] != EventTitle(EventDownloadFailed) {
		t.Fatalf("titles = %v", seen)
	}
}

func TestEventsUnknownValuesIgnored(t *testing.T) {
	cfg := decodeConfig(t, map[string]any{"events": []any{"download_failed", "download-finish", "  "}})
	if got := strings.Join(cfg.EnabledEvents(), ","); got != "download_failed" {
		t.Fatalf("EnabledEvents = %q", got)
	}
	// 全是未知值时不静默关掉所有告警，退化为全开。
	cfg = decodeConfig(t, map[string]any{"events": []any{"download-finish"}})
	if len(cfg.EnabledEvents()) != len(EventNames()) {
		t.Fatalf("unknown-only list must fall back to all events, got %v", cfg.EnabledEvents())
	}
	// 逗号分隔的字符串也认，方便环境变量式配置。
	cfg = decodeConfig(t, map[string]any{"events": "disk_low, task_failed"})
	if got := strings.Join(cfg.EnabledEvents(), ","); got != "disk_low,task_failed" {
		t.Fatalf("EnabledEvents = %q", got)
	}
}

func TestEmitterDedupesSameBatch(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	emitter := newTestEmitter(cfg)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		emitter.Emit(ctx, EventDiskLow, "dl-42", "任务：测试\n可用空间不足")
	}
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("同一批次只该推一次 disk_low，实际 %v", seen)
	}
	// 另一个批次是另一个主题，照常推。
	emitter.Emit(ctx, EventDiskLow, "dl-43", "任务：测试\n可用空间不足")
	if seen := recorder.seen(); len(seen) != 2 {
		t.Fatalf("titles = %v", seen)
	}
	// 不同事件类型各自去重。
	emitter.Emit(ctx, EventDownloadFailed, "dl-42", "任务：测试")
	if seen := recorder.seen(); len(seen) != 3 {
		t.Fatalf("titles = %v", seen)
	}
}

func TestEmitterNilAndEmptyContent(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	var disabled *Emitter
	if results := disabled.Emit(context.Background(), EventDownloadDone, "dl-1", "任务：测试"); results != nil {
		t.Fatalf("nil emitter sent %v", results)
	}
	if disabled.Enabled(EventDownloadDone) {
		t.Fatal("nil emitter must report no enabled events")
	}
	if results := newTestEmitter(cfg).Emit(context.Background(), EventDownloadDone, "dl-1", "  "); results != nil {
		t.Fatalf("empty content sent %v", results)
	}
	if seen := recorder.seen(); len(seen) != 0 {
		t.Fatalf("titles = %v", seen)
	}
}

func TestNoChannelNoticeOncePerProcess(t *testing.T) {
	resetNoChannelWarn()
	t.Cleanup(resetNoChannelWarn)
	var out strings.Builder
	sender := New(&out)
	cfg := decodeConfig(t, map[string]any{})
	for i := 0; i < 3; i++ {
		sender.Send(context.Background(), cfg, "标题", "正文")
	}
	if count := strings.Count(out.String(), "无推送渠道"); count != 1 {
		t.Fatalf("无渠道提示应每进程只出现一次，实际 %d 次：%q", count, out.String())
	}
	// 仍然要让用户知道没渠道。
	if !strings.Contains(out.String(), "通知变量是否正确") {
		t.Fatalf("log = %q", out.String())
	}
}
