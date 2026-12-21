package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"qas-poc/quark"
)

const snapshotTestConfig = `{
  "cookie": "cookie-old",
  "crontab": "0 8 * * *",
  "push_config": {"X_CACHE_TEST": "v1", "events": ["download_done"]},
  "source": {
    "cloudsaver": {"enable": true, "server": "http://cloudsaver.local", "token": "initial-token"},
    "pansou": {"enable": false}
  },
  "magic_regex": [
    {"id": "m1", "name": "旧规则", "pattern": "old", "replace": "new"}
  ],
  "tasklist": [
    {
      "taskname": "原始任务",
      "shareurl": "https://pan.quark.cn/s/old",
      "savepath": "/tv/old",
      "mode": "once",
      "runweek": [1, 2, 3],
      "runtime": ["08:30"],
      "local_download": {"enable": true, "dir": "/vol1/old", "overwrite": false},
      "addition": {"auto_unarchive": {"enable": true}},
      "legacy_extra": {"keep": "yes"},
      "verify": "size",
      "refresh": "update"
    }
  ]
}`

func newSnapshotTestStore(t *testing.T, config string) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	store, _, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestStoreSnapshotCacheInvalidatesOnWrites(t *testing.T) {
	store := newSnapshotTestStore(t, snapshotTestConfig)

	// Prime the cache and check the initial parsed values.
	snap := store.Snapshot()
	if len(snap.Tasks) != 1 || snap.Tasks[0].TaskName != "原始任务" {
		t.Fatalf("initial tasks = %+v", snap.Tasks)
	}
	if snap.Crontab != "0 8 * * *" || len(snap.Cookies) != 1 || snap.Cookies[0] != "cookie-old" {
		t.Fatalf("initial crontab/cookies = %q %v", snap.Crontab, snap.Cookies)
	}
	if snap.Sources.CloudSaver.Token != "initial-token" {
		t.Fatalf("initial source token = %q", snap.Sources.CloudSaver.Token)
	}
	if snap.Push["X_CACHE_TEST"] != "v1" {
		t.Fatalf("initial push = %#v", snap.Push)
	}

	// Update parses new raw fields and must make all of them visible at once.
	err := store.Update(map[string]json.RawMessage{
		"crontab":     json.RawMessage(`"15 3 * * *"`),
		"cookie":      json.RawMessage(`"cookie-new"`),
		"push_config": json.RawMessage(`{"X_CACHE_TEST":"v2"}`),
		"source": json.RawMessage(`{
			"cloudsaver":{"enable":true,"server":"http://cloudsaver.local","token":"update-token"},
			"pansou":{"enable":false}
		}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	snap = store.Snapshot()
	if snap.Crontab != "15 3 * * *" || store.Crontab() != "15 3 * * *" {
		t.Fatalf("updated crontab = %q / %q", snap.Crontab, store.Crontab())
	}
	if len(snap.Cookies) != 1 || snap.Cookies[0] != "cookie-new" {
		t.Fatalf("updated cookies = %v", snap.Cookies)
	}
	if snap.Sources.CloudSaver.Token != "update-token" || store.Sources().CloudSaver.Token != "update-token" {
		t.Fatalf("updated source token = %q / %q", snap.Sources.CloudSaver.Token, store.Sources().CloudSaver.Token)
	}
	if snap.Push["X_CACHE_TEST"] != "v2" || store.Push()["X_CACHE_TEST"] != "v2" {
		t.Fatalf("updated push = %#v / %#v", snap.Push, store.Push())
	}
	// Getters must also hand out copies rather than the cached containers.
	cookies := store.Cookies()
	cookies[0] = "poison-cookie"
	sources := store.Sources()
	sources.CloudSaver.Token = "poison-token"
	push := store.Push()
	push["X_CACHE_TEST"] = "poison-push"
	if store.Cookies()[0] != "cookie-new" || store.Sources().CloudSaver.Token != "update-token" ||
		store.Push()["X_CACHE_TEST"] != "v2" {
		t.Fatal("getter result mutation leaked into the cache")
	}

	// Token persistence is another raw config writer; it must invalidate too.
	if err := store.UpdateSourceToken("token-next"); err != nil {
		t.Fatal(err)
	}
	if got := store.Snapshot().Sources.CloudSaver.Token; got != "token-next" {
		t.Fatalf("token after UpdateSourceToken = %q", got)
	}
	if got := store.Sources().CloudSaver.Token; got != "token-next" {
		t.Fatalf("Sources() after UpdateSourceToken = %q", got)
	}

	// MutateTasks invalidates immediately, and the callback's clone is independent.
	if err := store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		tasks[0].TaskName = "改名"
		return tasks, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := store.Snapshot().Tasks[0].TaskName; got != "改名" {
		t.Fatalf("task name after MutateTasks = %q", got)
	}

	// ApplyRunResults writes bans/additions directly into cfg.Tasks.
	if err := store.ApplyRunResults(
		map[int]string{0: "blocked-link"},
		map[int]json.RawMessage{0: json.RawMessage(`{"auto_unarchive":{"enable":false}}`)},
		nil,
	); err != nil {
		t.Fatal(err)
	}
	snap = store.Snapshot()
	if snap.Tasks[0].ShareURLBan != "blocked-link" {
		t.Fatalf("ban after ApplyRunResults = %q", snap.Tasks[0].ShareURLBan)
	}
	if got := string(snap.Tasks[0].Addition); got != `{"auto_unarchive":{"enable":false}}` {
		t.Fatalf("addition after ApplyRunResults = %s", got)
	}

	// RenameMagic rewrites a parsed rule.
	if err := store.RenameMagic("m1", "新规则"); err != nil {
		t.Fatal(err)
	}
	if got := store.Snapshot().Magic[0].Name; got != "新规则" {
		t.Fatalf("magic name after RenameMagic = %q", got)
	}

	// MarkOnceDone mutates a one-shot task and must also invalidate.
	if err := store.MarkOnceDone("改名"); err != nil {
		t.Fatal(err)
	}
	if got := store.Snapshot().Tasks[0].OnceDoneAt; got == "" {
		t.Fatal("OnceDoneAt after MarkOnceDone is empty")
	}
}

func TestStoreGettersBeforeCacheBuild(t *testing.T) {
	store := newSnapshotTestStore(t, snapshotTestConfig)
	if got := store.Cookies(); len(got) != 1 || got[0] != "cookie-old" {
		t.Fatalf("Cookies() without cache = %v", got)
	}
	if got := store.Sources().CloudSaver.Token; got != "initial-token" {
		t.Fatalf("Sources() without cache = %q", got)
	}
	if got := store.Push()["X_CACHE_TEST"]; got != "v1" {
		t.Fatalf("Push() without cache = %#v", store.Push())
	}
	cookies := store.Cookies()
	cookies[0] = "poison-cookie"
	sources := store.Sources()
	sources.CloudSaver.Token = "poison-token"
	push := store.Push()
	push["X_CACHE_TEST"] = "poison-push"
	if store.Cookies()[0] != "cookie-old" || store.Sources().CloudSaver.Token != "initial-token" ||
		store.Push()["X_CACHE_TEST"] != "v1" {
		t.Fatal("getter result mutation leaked into the uncached config")
	}
}

func TestSnapshotTasksAndParsedValuesAreIndependent(t *testing.T) {
	store := newSnapshotTestStore(t, snapshotTestConfig)
	first := store.Snapshot()
	task := first.Tasks[0]
	task.TaskName = "被调用方改掉"
	task.ShareURLBan = "poison"
	task.Disabled = true
	task.RunWeek[0] = 7
	task.RunTime[0] = "23:59"
	task.LocalDownload.Dir = "/poison"
	task.LocalDownload.Overwrite = true
	task.Addition[0] = '['
	if len(first.Cookies) > 0 {
		first.Cookies[0] = "poison-cookie"
	}
	if len(first.Magic) > 0 {
		first.Magic[0].Name = "poison-rule"
	}
	first.Sources.CloudSaver.Token = "poison-token"
	first.Push["X_CACHE_TEST"] = "poison-push"
	if events, ok := first.Push["events"].([]any); ok && len(events) > 0 {
		events[0] = "poison-event"
	}

	second := store.Snapshot()
	if second.Tasks[0] == task {
		t.Fatal("Snapshot returned the same Task pointer twice")
	}
	got := second.Tasks[0]
	if got.TaskName != "原始任务" || got.ShareURLBan != "" || got.Disabled {
		t.Fatalf("cached task was polluted: %+v", got)
	}
	if len(got.RunWeek) != 3 || got.RunWeek[0] != 1 || got.RunTime[0] != "08:30" {
		t.Fatalf("cached slices were polluted: week=%v runtime=%v", got.RunWeek, got.RunTime)
	}
	if got.LocalDownload == nil || got.LocalDownload.Dir != "/vol1/old" || got.LocalDownload.Overwrite {
		t.Fatalf("cached LocalDownload was polluted: %+v", got.LocalDownload)
	}
	if string(got.Addition) != `{"auto_unarchive":{"enable":true}}` {
		t.Fatalf("cached Addition was polluted: %s", got.Addition)
	}
	if second.Cookies[0] != "cookie-old" || second.Magic[0].Name != "旧规则" {
		t.Fatalf("cached parsed values were polluted: cookies=%v magic=%+v", second.Cookies, second.Magic)
	}
	if second.Sources.CloudSaver.Token != "initial-token" || second.Push["X_CACHE_TEST"] != "v1" {
		t.Fatalf("cached source/push were polluted: %+v %#v", second.Sources, second.Push)
	}
	if events, ok := second.Push["events"].([]any); !ok || len(events) != 1 || events[0] != "download_done" {
		t.Fatalf("cached nested push config was polluted: %#v", second.Push)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"legacy_extra":{"keep":"yes"}`) {
		t.Fatalf("unknown task fields lost by cached snapshot: %s", raw)
	}
}

func TestStoreSnapshotConcurrentReadsAndWrites(t *testing.T) {
	store := newSnapshotTestStore(t, snapshotTestConfig)
	var wg sync.WaitGroup
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				snap := store.Snapshot()
				if len(snap.Tasks) > 0 {
					task := snap.Tasks[0]
					task.ShareURLBan = fmt.Sprintf("r%d-%d", reader, i)
					task.Disabled = !task.Disabled
					if len(task.RunWeek) > 0 {
						task.RunWeek[0] = 7
					}
					if task.LocalDownload != nil {
						task.LocalDownload.Overwrite = !task.LocalDownload.Overwrite
					}
					// Exercise MarshalJSON on a caller-owned copy. This also verifies
					// that the cached raw/order slices are not shared between calls.
					_, _ = json.Marshal(task)
				}
				_ = store.Cookies()
				_ = store.Sources()
				_ = store.Push()
			}
		}(reader)
	}
	for i := 0; i < 12; i++ {
		if err := store.Update(map[string]json.RawMessage{
			"crontab": json.RawMessage(fmt.Sprintf(`"%d * * * *"`, i)),
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateSourceToken(fmt.Sprintf("token-%d", i)); err != nil {
			t.Fatal(err)
		}
		if err := store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
			tasks[0].TaskName = fmt.Sprintf("并发-%d", i)
			return tasks, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()

	final := store.Snapshot()
	if final.Crontab != "11 * * * *" || final.Tasks[0].TaskName != "并发-11" ||
		final.Sources.CloudSaver.Token != "token-11" {
		t.Fatalf("final snapshot stale: crontab=%q task=%q token=%q", final.Crontab, final.Tasks[0].TaskName,
			final.Sources.CloudSaver.Token)
	}
}
