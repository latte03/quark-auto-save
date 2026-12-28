package notify

import (
	"context"
	"strings"
	"testing"
	"time"
)

func waitTitleCount(t *testing.T, recorder *pushRecorder, count int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		seen := recorder.seen()
		if len(seen) >= count {
			return seen
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待 %d 条推送超时，实际 %v", count, seen)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMergeBatchSingleUnchanged(t *testing.T) {
	title, body := MergeBatch([]BatchItem{{Title: TitlePrefix + "下载完成", Content: "任务：甲\n完成 1"}})
	if title != TitlePrefix+"下载完成" || body != "任务：甲\n完成 1" {
		t.Fatalf("单条消息必须原样保留，得到 %q / %q", title, body)
	}
}

func TestMergeBatchSameTitleJoinsBodies(t *testing.T) {
	title, body := MergeBatch([]BatchItem{
		{Title: TitlePrefix + "下载完成", Content: "任务：甲\n完成 1"},
		{Title: TitlePrefix + "下载完成", Content: "任务：乙\n完成 2"},
	})
	if title != TitlePrefix+"下载完成" {
		t.Fatalf("title = %q", title)
	}
	if !strings.Contains(body, "任务：甲") || !strings.Contains(body, "任务：乙") || !strings.Contains(body, "\n\n任务：乙") {
		t.Fatalf("正文未合并：%q", body)
	}
	if strings.Contains(body, "——") {
		t.Fatalf("同标题合并不应重复分节：%q", body)
	}
}

func TestMergeBatchMixedTitles(t *testing.T) {
	title, body := MergeBatch([]BatchItem{
		{Title: TitlePrefix, Content: "执行 2 个任务，0 个文件已转存"},
		{Title: TitlePrefix + "任务失败", Content: "任务：甲\n原因：分享链接已失效"},
		{Title: TitlePrefix + "下载完成", Content: "任务：乙\n完成 1"},
		{Title: TitlePrefix + "下载完成", Content: "任务：丙\n完成 2"},
	})
	if title != TitlePrefix+"任务失败、下载完成×2" {
		t.Fatalf("title = %q", title)
	}
	for _, block := range []string{
		"执行 2 个任务，0 个文件已转存",
		"—— 任务失败 ——\n任务：甲",
		"—— 下载完成 ——\n任务：乙",
		"—— 下载完成 ——\n任务：丙",
	} {
		if !strings.Contains(body, block) {
			t.Fatalf("正文缺少 %q：%q", block, body)
		}
	}
}

func TestBatchedEmitterMergesQueuedEvents(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	emitter := NewBatchedEmitter(New(nil), cfg, 20*time.Millisecond, time.Second)
	ctx := context.Background()
	if results := emitter.Emit(ctx, EventDownloadDone, "dl-1", "任务：甲"); results != nil {
		t.Fatalf("批处理模式下 Emit 不应立即发送：%v", results)
	}
	emitter.Emit(ctx, EventDownloadDone, "dl-2", "任务：乙")

	seen := waitTitleCount(t, recorder, 1)
	if len(seen) != 1 || seen[0] != EventTitle(EventDownloadDone) {
		t.Fatalf("titles = %v", seen)
	}
	time.Sleep(80 * time.Millisecond)
	if again := recorder.seen(); len(again) != 1 {
		t.Fatalf("合并后不应再单独发送：%v", again)
	}
}

func TestBatchedEmitterDrainReturnsBufferedItems(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	emitter := NewBatchedEmitter(New(nil), cfg, time.Second, 2*time.Second)
	ctx := context.Background()
	emitter.Emit(ctx, EventTaskFailed, "task:1:甲", "任务：甲\n原因：分享链接已失效")
	emitter.Emit(ctx, EventTaskFailed, "task:1:乙", "任务：乙\n原因：分享链接已失效")

	items := emitter.Drain()
	if len(items) != 2 {
		t.Fatalf("Drain = %d 项", len(items))
	}
	if items[0].Title != EventTitle(EventTaskFailed) || items[1].Title != EventTitle(EventTaskFailed) {
		t.Fatalf("Drain 丢标题：%+v", items)
	}
	time.Sleep(60 * time.Millisecond)
	if got := recorder.seen(); len(got) != 0 {
		t.Fatalf("Drain 后定时器仍在推送：%v", got)
	}
	// 取出后去重记忆保留：同一主题不会因为 Drain 重新入缓冲。
	if results := emitter.Emit(ctx, EventTaskFailed, "task:1:甲", "任务：甲\n原因：再次"); results != nil {
		t.Fatalf("重复事件不应发送：%v", results)
	}
	if items := emitter.Drain(); len(items) != 0 {
		t.Fatalf("重复事件不应入缓冲：%+v", items)
	}
}

func TestBatchedEmitterMaxWaitCapsDelay(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	// quiet 很长，maxWait 很短：必须由 maxWait 触发，而不是等 quiet。
	emitter := NewBatchedEmitter(New(nil), cfg, 2*time.Second, 30*time.Millisecond)
	emitter.Emit(context.Background(), EventDownloadDone, "dl-max", "任务：甲")
	waitTitleCount(t, recorder, 1)
}

func TestBatchedEmitterFlushSendsNow(t *testing.T) {
	recorder, cfg := startRecorder(t, nil)
	emitter := NewBatchedEmitter(New(nil), cfg, time.Second, 2*time.Second)
	emitter.Emit(context.Background(), EventDownloadDone, "dl-flush", "任务：甲")
	results := emitter.Flush(context.Background())
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("Flush results = %+v", results)
	}
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("titles = %v", seen)
	}
	// 清空后再 Flush 不应重发。
	if results := emitter.Flush(context.Background()); len(results) != 0 {
		t.Fatalf("empty Flush sent %v", results)
	}
	if seen := recorder.seen(); len(seen) != 1 {
		t.Fatalf("titles = %v", seen)
	}
}
