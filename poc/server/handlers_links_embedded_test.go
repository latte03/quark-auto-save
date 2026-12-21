package server

// searchEmbedded 的并行与时序单测：CloudSaver 与内置 PanSou 两路必须同时启动，
// 合并顺序、notes 顺序、失败回退与 token 落库顺序必须与串行版本一致。
// 与其他 pansouHooks 测试一样不调用 t.Parallel：包的调用面是进程级变量，
// 每个用例安装假实现并在 Cleanup 恢复。

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"qas-poc/pansoubridge"
	"qas-poc/source"
)

const embeddedWithCloudConfig = `{
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "source": {
    "cloudsaver": {
      "enable": true,
      "server": "http://cloudsaver.invalid",
      "username": "user",
      "password": "pass"
    },
    "pansou": {
      "enable": true,
      "mode": "embedded",
      "server": "http://pansou.invalid"
    }
  }
}`

func installSourceSearch(
	t *testing.T,
	fn func(context.Context, string, source.QueryOptions, source.Options) ([]source.Result, []string, string),
) {
	t.Helper()
	original := sourceSearchContext
	t.Cleanup(func() { sourceSearchContext = original })
	sourceSearchContext = fn
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("等待 %s 超时", what)
	}
}

func TestSearchEmbeddedRunsCloudAndBridgeConcurrently(t *testing.T) {
	pansouStarted := make(chan struct{})
	releasePansou := make(chan struct{})
	bridgeReturned := make(chan struct{})
	installFakePansou(t, &fakePansou{
		searchFn: func(ctx context.Context, keyword string, query pansoubridge.Query) (pansoubridge.Results, error) {
			close(pansouStarted)
			select {
			case <-releasePansou:
			case <-ctx.Done():
				return pansoubridge.Results{}, ctx.Err()
			}
			defer close(bridgeReturned)
			return pansoubridge.Results{Results: []pansoubridge.Result{{
				UniqueID: "plugin-a-1",
				Source:   "plugin:a",
				Title:    "内置 PanSou 结果",
				Datetime: time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC),
				Links: []pansoubridge.Link{
					{Type: "quark", URL: "https://pan.quark.cn/s/shared"},
					{Type: "quark", URL: "https://pan.quark.cn/s/bridge-only"},
				},
			}}}, nil
		},
	})

	cloudStarted := make(chan struct{})
	releaseCloud := make(chan struct{})
	cloudOpts := make(chan source.Options, 1)
	installSourceSearch(t, func(ctx context.Context, keyword string, query source.QueryOptions, opts source.Options) ([]source.Result, []string, string) {
		cloudOpts <- opts
		close(cloudStarted)
		select {
		case <-releaseCloud:
		case <-ctx.Done():
			return nil, nil, ""
		}
		return []source.Result{
			{ShareURL: "https://pan.quark.cn/s/shared", TaskName: "CloudSaver wins", Datetime: "2026-10-27 10:00:00", Source: "CloudSaver"},
			{ShareURL: "https://pan.quark.cn/s/cloud-only", TaskName: "cloud only", Datetime: "2026-10-25 10:00:00", Source: "CloudSaver"},
		}, []string{"cloud-note-1", "cloud-note-2"}, "cloud-token"
	})

	instance, _ := newTestServerWithConfig(t, embeddedWithCloudConfig)
	options := instance.store.Snapshot().Sources
	type outcome struct {
		results  []source.Result
		messages []string
	}
	done := make(chan outcome, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		results, messages := instance.searchEmbedded(ctx, "黑镜", source.QueryOptions{}, options, true)
		done <- outcome{results: results, messages: messages}
	}()

	// 两路都必须在任何一路放行之前启动：串行实现会卡在第一个信号上超时。
	waitClosed(t, cloudStarted, "CloudSaver 搜索启动")
	waitClosed(t, pansouStarted, "内置 PanSou 搜索启动")

	// 先放行内置搜索（较快返回），CloudSaver 仍阻塞：函数必须继续等待 CloudSaver。
	close(releasePansou)
	waitClosed(t, bridgeReturned, "内置 PanSou 返回")
	select {
	case got := <-done:
		t.Fatalf("CloudSaver 尚未返回，searchEmbedded 却提前结束：%+v", got)
	default:
	}
	close(releaseCloud)
	var got outcome
	select {
	case got = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 searchEmbedded 结束超时")
	}

	// 固定顺序合并：CloudSaver 在前，重复 URL 由 CloudSaver 胜出；结果按时间倒序。
	wantURLs := []string{
		"https://pan.quark.cn/s/shared",
		"https://pan.quark.cn/s/bridge-only",
		"https://pan.quark.cn/s/cloud-only",
	}
	if len(got.results) != len(wantURLs) {
		t.Fatalf("results = %+v, want %d 条", got.results, len(wantURLs))
	}
	for i, want := range wantURLs {
		if got.results[i].ShareURL != want {
			t.Fatalf("results[%d].ShareURL = %q, want %q (all=%+v)", i, got.results[i].ShareURL, want, got.results)
		}
	}
	if got.results[0].TaskName != "CloudSaver wins" {
		t.Fatalf("重复 URL 应保留 CloudSaver 的结果：%+v", got.results[0])
	}
	if len(got.messages) != 2 || got.messages[0] != "cloud-note-1" || got.messages[1] != "cloud-note-2" {
		t.Fatalf("messages = %v, want CloudSaver notes 原顺序", got.messages)
	}

	passed := <-cloudOpts
	if !passed.CloudSaver.Enable || passed.PanSou.Enable {
		t.Fatalf("CloudSaver 路 options = %+v, want CloudSaver=true PanSou=false", passed)
	}
	if token := instance.store.Snapshot().Sources.CloudSaver.Token; token != "cloud-token" {
		t.Fatalf("persisted token = %q, want cloud-token", token)
	}
}

func TestSearchEmbeddedFallbackKeepsMessagesAndTokenOrder(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{
		searchFn: func(ctx context.Context, keyword string, query pansoubridge.Query) (pansoubridge.Results, error) {
			return pansoubridge.Results{}, errors.New("bridge down")
		},
	})

	var sourceCalls atomic.Int32
	cloudStarted := make(chan struct{})
	fallbackCalled := make(chan struct{})
	cloudOpts := make(chan source.Options, 1)
	fallbackOpts := make(chan source.Options, 1)
	installSourceSearch(t, func(ctx context.Context, keyword string, query source.QueryOptions, opts source.Options) ([]source.Result, []string, string) {
		sourceCalls.Add(1)
		if opts.CloudSaver.Enable {
			cloudOpts <- opts
			close(cloudStarted)
			select {
			case <-fallbackCalled:
			case <-ctx.Done():
				return nil, nil, ""
			}
			return []source.Result{
				{ShareURL: "https://pan.quark.cn/s/shared", TaskName: "cloud result", Datetime: "2026-10-27 10:00:00", Source: "CloudSaver"},
			}, []string{"cloud note"}, "cloud-token"
		}
		if opts.PanSou.Enable {
			fallbackOpts <- opts
			close(fallbackCalled)
			return []source.Result{
				{ShareURL: "https://pan.quark.cn/s/fallback", TaskName: "fallback result", Datetime: "2026-10-26 10:00:00", Source: "PanSou"},
			}, []string{"fallback note"}, "fallback-token"
		}
		t.Errorf("unexpected source options: %+v", opts)
		return nil, nil, ""
	})

	instance, _ := newTestServerWithConfig(t, embeddedWithCloudConfig)
	options := instance.store.Snapshot().Sources
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	results, messages := instance.searchEmbedded(ctx, "黑镜", source.QueryOptions{}, options, true)

	// CloudSaver 路在等远程回退真正发生（证明回退没有被 CloudSaver 阻塞）。
	waitClosed(t, cloudStarted, "CloudSaver 搜索启动")
	waitClosed(t, fallbackCalled, "远程 PanSou 回退启动")
	if got := sourceCalls.Load(); got != 2 {
		t.Fatalf("source.SearchContext calls = %d, want 2（CloudSaver + 远程回退）", got)
	}
	if calls, _, _, _ := fake.snapshot(); calls != 1 {
		t.Fatalf("bridge search calls = %d, want 1", calls)
	}

	wantMessages := []string{
		"cloud note",
		"内置 PanSou: bridge down",
		"内置 PanSou 本次失败，已回退远程实例",
		"fallback note",
	}
	if len(messages) != len(wantMessages) {
		t.Fatalf("messages = %v, want %v", messages, wantMessages)
	}
	for i, want := range wantMessages {
		if messages[i] != want {
			t.Fatalf("messages[%d] = %q, want %q (all=%v)", i, messages[i], want, messages)
		}
	}
	if len(results) != 2 || results[0].TaskName != "cloud result" || results[1].TaskName != "fallback result" {
		t.Fatalf("results = %+v, want CloudSaver 在前、远程回退在后", results)
	}

	passedCloud := <-cloudOpts
	if !passedCloud.CloudSaver.Enable || passedCloud.PanSou.Enable {
		t.Fatalf("CloudSaver 路 options = %+v, want CloudSaver=true PanSou=false", passedCloud)
	}
	passedFallback := <-fallbackOpts
	if passedFallback.CloudSaver.Enable || !passedFallback.PanSou.Enable {
		t.Fatalf("回退路 options = %+v, want CloudSaver=false PanSou=true", passedFallback)
	}
	// 原串行实现先落 CloudSaver token、再落回退 token；最终值必须仍是回退 token。
	if token := instance.store.Snapshot().Sources.CloudSaver.Token; token != "fallback-token" {
		t.Fatalf("persisted token = %q, want fallback-token（与落库先后一致）", token)
	}
}

func TestSearchEmbeddedBridgeFailureWithoutRemoteEndpointSkipsFallback(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{
		searchFn: func(ctx context.Context, keyword string, query pansoubridge.Query) (pansoubridge.Results, error) {
			return pansoubridge.Results{}, errors.New("bridge down")
		},
	})
	var sourceCalls atomic.Int32
	installSourceSearch(t, func(ctx context.Context, keyword string, query source.QueryOptions, opts source.Options) ([]source.Result, []string, string) {
		sourceCalls.Add(1)
		if !opts.CloudSaver.Enable || opts.PanSou.Enable {
			t.Errorf("unexpected source options: %+v", opts)
		}
		return []source.Result{
			{ShareURL: "https://pan.quark.cn/s/cloud-only", TaskName: "cloud only", Datetime: "2026-10-25 10:00:00", Source: "CloudSaver"},
		}, []string{"cloud note"}, "cloud-token"
	})

	instance, _ := newTestServerWithConfig(t, embeddedWithCloudConfig)
	options := instance.store.Snapshot().Sources
	options.PanSou.Server = ""
	options.PanSou.Servers = nil
	results, messages := instance.searchEmbedded(context.Background(), "黑镜", source.QueryOptions{}, options, true)

	if got := sourceCalls.Load(); got != 1 {
		t.Fatalf("source.SearchContext calls = %d, want 1（没配远程实例不回退）", got)
	}
	if calls, _, _, _ := fake.snapshot(); calls != 1 {
		t.Fatalf("bridge search calls = %d, want 1", calls)
	}
	wantMessages := []string{"cloud note", "内置 PanSou: bridge down"}
	if len(messages) != len(wantMessages) || messages[0] != wantMessages[0] || messages[1] != wantMessages[1] {
		t.Fatalf("messages = %v, want %v", messages, wantMessages)
	}
	if len(results) != 1 || results[0].TaskName != "cloud only" {
		t.Fatalf("results = %+v, want 仅 CloudSaver 结果", results)
	}
	if token := instance.store.Snapshot().Sources.CloudSaver.Token; token != "cloud-token" {
		t.Fatalf("persisted token = %q, want cloud-token", token)
	}
}
