package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qas-poc/quark"
)

func TestSafeRelPath(t *testing.T) {
	if got, ok := safeRelPath("/剧集/S01E01.mkv"); !ok || got != filepath.Join("剧集", "S01E01.mkv") {
		t.Fatalf("safeRelPath = %q, %v", got, ok)
	}
	for _, bad := range []string{"", "..", "a/../../b", "../x", "//"} {
		if _, ok := safeRelPath(bad); ok {
			t.Fatalf("safeRelPath(%q) should fail", bad)
		}
	}
}

func TestFetchFileResumes(t *testing.T) {
	payload := "hello world"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := r.Header.Get("Range")
		if strings.HasPrefix(rangeHeader, "bytes=") {
			start, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rangeHeader, "bytes="), "-"))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, payload[start:])
			return
		}
		_, _ = io.WriteString(w, payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "episode.mkv")
	if err := os.WriteFile(target+".part", []byte(payload[:5]), 0o644); err != nil {
		t.Fatal(err)
	}

	queue := newDownloadQueue(nil)
	size, err := queue.fetchFile(context.Background(), server.URL, "", "", target, nil)
	if err != nil {
		t.Fatalf("fetchFile: %v", err)
	}
	if size != int64(len(payload)) {
		t.Fatalf("size = %d, want %d", size, len(payload))
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != payload {
		t.Fatalf("content = %q, want %q", content, payload)
	}
	if _, err := os.Stat(target + ".part"); !os.IsNotExist(err) {
		t.Fatal("part file should be renamed away")
	}
}

func TestFetchFileFallsBackWhenRangeIgnored(t *testing.T) {
	payload := "abcdefgh"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "file.bin")
	if err := os.WriteFile(target+".part", []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	queue := newDownloadQueue(nil)
	if _, err := queue.fetchFile(context.Background(), server.URL, "", "", target, nil); err != nil {
		t.Fatalf("fetchFile: %v", err)
	}
	content, _ := os.ReadFile(target)
	if string(content) != payload {
		t.Fatalf("content = %q, want %q", content, payload)
	}
}

func TestCollectDownloadItems(t *testing.T) {
	tree := quark.NewTree()
	root := tree.Root()
	tree.Add(root, "S01E01.mkv", "fid-1", quark.NodeData{Path: "/影视/黑镜/S01E01.mkv", FileNameRe: "S01E01.mkv", FID: "fid-1"})
	tree.Add(root, "📁SP", "fid-dir", quark.NodeData{IsDir: true, Path: "/影视/黑镜/SP"})
	tree.Add(root.Children[1], "S00E01.mkv", "fid-2", quark.NodeData{Path: "/影视/黑镜/SP/S00E01.mkv", FileNameRe: "S00E01.mkv", FID: "fid-2"})
	tree.Add(root, "planned.mkv", "fid-3", quark.NodeData{Path: "/影视/黑镜/planned.mkv", FileNameRe: "planned.mkv", Planned: true})

	task := &quark.Task{SavePath: "/影视/黑镜"}
	items := collectDownloadItems(tree, task, nil)
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2: %+v", len(items), items)
	}
	if items[0].RelPath != "S01E01.mkv" {
		t.Fatalf("first rel = %q", items[0].RelPath)
	}
	if items[1].RelPath != filepath.Join("SP", "S00E01.mkv") {
		t.Fatalf("second rel = %q", items[1].RelPath)
	}
}

func TestQueueDownloadsFiles(t *testing.T) {
	payload := "0123456789"
	fileServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	defer fileServer.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"status":200,"data":[{"download_url":"`+fileServer.URL+`/f"}]}`)
	}))
	defer api.Close()

	client := quark.New("")
	client.SetBaseURL(api.URL, api.URL)

	dir := t.TempDir()
	queue := newDownloadQueue(nil)
	job := &downloadJob{TaskName: "测试任务", Root: dir, Client: client}
	queue.transfer(job, context.Background(), downloadItem{RelPath: "剧集/E01.mkv", FID: "fid-1", Size: int64(len(payload))})

	view := job.view()
	if view.Done != 1 || view.Failed != 0 {
		t.Fatalf("unexpected job result: %+v", view)
	}
	content, err := os.ReadFile(filepath.Join(dir, "剧集", "E01.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != payload {
		t.Fatalf("content = %q, want %q", content, payload)
	}

	// Existing files are skipped unless overwrite is on.
	job.Overwrite = false
	queue.transfer(job, context.Background(), downloadItem{RelPath: "剧集/E01.mkv", FID: "fid-1", Size: int64(len(payload))})
	if skipped := job.view().Skipped; skipped != 1 {
		t.Fatalf("skipped = %d, want 1", skipped)
	}

	// Path traversal is rejected.
	job.Overwrite = true
	queue.transfer(job, context.Background(), downloadItem{RelPath: "../escape.mkv", FID: "fid-1"})
	if failed := job.view().Failed; failed != 1 {
		t.Fatalf("failed = %d, want 1 for traversal path", failed)
	}
}

func TestEnsureFreeSpace(t *testing.T) {
	if message := ensureFreeSpace(t.TempDir(), 0); message != "" {
		t.Fatalf("zero threshold should pass: %s", message)
	}
	if message := ensureFreeSpace(t.TempDir(), 1000000); message == "" {
		t.Fatal("huge threshold should fail")
	}
}

func TestCollectMissingDownloads(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/file/info/path_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]string{{"file_path": "/tv", "fid": "dir-tv"}},
			})
		case "/1/clouddrive/file/sort":
			lists := map[string][]map[string]any{
				"dir-tv": {
					{"fid": "f1", "file_name": "S01.mkv"},
					{"fid": "sub", "file_name": "剧集", "dir": true},
				},
				"sub": {
					{"fid": "f2", "file_name": "S02.mkv"},
				},
			}
			list := lists[r.URL.Query().Get("pdir_fid")]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":     0,
				"metadata": map[string]any{"_total": len(list)},
				"data":     map[string]any{"list": list},
			})
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
		}
	}))
	defer upstream.Close()

	client := quark.New("")
	client.SetBaseURL(upstream.URL, upstream.URL)

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "S01.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	server := &Server{}
	logf := func(string, ...any) {}
	task := &quark.Task{TaskName: "测试", SavePath: "/tv"}

	items := server.collectMissingDownloads(client, task, root, false, nil, logf)
	if len(items) != 1 || items[0].RelPath != "剧集/S02.mkv" || items[0].FID != "f2" {
		t.Fatalf("items = %#v", items)
	}

	// Files already queued by this run's transfer are not repeated.
	if got := server.collectMissingDownloads(client, task, root, false, map[string]bool{"f2": true}, logf); len(got) != 0 {
		t.Fatalf("skip set ignored: %#v", got)
	}

	// Overwrite re-downloads files that already exist locally.
	all := server.collectMissingDownloads(client, task, root, true, nil, logf)
	if len(all) != 2 || all[0].RelPath != "S01.mkv" || all[1].RelPath != "剧集/S02.mkv" {
		t.Fatalf("overwrite items = %#v", all)
	}
}

func TestLocalFileExists(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "a.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !localFileExists(root, "sub/a.mkv") {
		t.Fatal("existing file not detected")
	}
	if localFileExists(root, "sub") {
		t.Fatal("directories must not count as files")
	}
	if localFileExists(root, "missing.mkv") {
		t.Fatal("missing file reported as present")
	}
}

func TestCollectDownloadItemsSkipsConsumedAndUnpackedArchives(t *testing.T) {
	tree := quark.NewTree()
	root := tree.Root()
	tree.Add(root, "01.mkv", "fid-1", quark.NodeData{Path: "/tv/01.mkv", FileNameRe: "01.mkv", FID: "fid-1"})
	// Unpacked and cleaned: the fid no longer exists in the drive.
	tree.Add(root, "02.zip", "zip-2", quark.NodeData{Path: "/tv/02.zip", FileNameRe: "02.zip", FID: "zip-2", Consumed: true})
	tree.Add(root, "03.zip", "zip-3", quark.NodeData{Path: "/tv/03.zip", FileNameRe: "03.zip", FID: "zip-3"})

	unpacking := &quark.Task{SavePath: "/tv", Addition: json.RawMessage(`{"auto_unarchive":{"enable":true}}`)}
	items := collectDownloadItems(tree, unpacking, nil)
	if len(items) != 1 || items[0].RelPath != "01.mkv" {
		t.Fatalf("items = %+v, want only the video", items)
	}

	// A drive-wide switch (global_enable) has the same effect as the per-task one.
	items = collectDownloadItems(tree, &quark.Task{SavePath: "/tv"}, json.RawMessage(`{"global_enable":true}`))
	if len(items) != 1 {
		t.Fatalf("global enable ignored: %+v", items)
	}

	// Without the plugin an archive is an ordinary file the user asked for.
	plain := &quark.Task{SavePath: "/tv"}
	if got := collectDownloadItems(tree, plain, nil); len(got) != 2 || got[1].RelPath != "03.zip" {
		t.Fatalf("plain task items = %+v", got)
	}
}

func TestEnqueueMergesQueuedJobForSameTask(t *testing.T) {
	// No worker goroutine: both jobs stay queued, which is the case a second
	// run of the same task meets.
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	first := &downloadJob{TaskName: "嫁金钗", Root: "/vol2/tv/嫁金钗"}
	id := queue.Enqueue(first)

	second := &downloadJob{TaskName: "嫁金钗", Root: "/vol2/tv/嫁金钗", Items: []downloadItem{{RelPath: "02.mkv", FID: "f2"}}}
	if got := queue.Enqueue(second); got != id {
		t.Fatalf("second enqueue = %q, want the queued job %q", got, id)
	}
	if len(first.Items) != 1 || len(first.pendingItems) != 1 {
		t.Fatalf("merged items = %d / pending = %d, want 1 / 1", len(first.Items), len(first.pendingItems))
	}

	other := &downloadJob{TaskName: "嫁金钗", Root: "/vol2/movies/嫁金钗"}
	if got := queue.Enqueue(other); got == id {
		t.Fatal("a job for another root must not merge")
	}
}

func TestPrepareCreatesMissingRoot(t *testing.T) {
	original := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() { localRootValidator = original })

	root := filepath.Join(t.TempDir(), "电视剧", "嫁金钗")
	queue := &downloadQueue{}
	job := &downloadJob{TaskName: "嫁金钗", Root: root}
	if message := queue.prepare(job); message != "" {
		t.Fatalf("prepare = %q, want success", message)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		t.Fatalf("download root was not created: %v", err)
	}
}

func TestIsGoneInCloud(t *testing.T) {
	if !isGoneInCloud(fmt.Errorf("wrap: %w", &quark.APIError{Code: 21001, Status: 404})) {
		t.Fatal("code 21001 should count as gone")
	}
	if isGoneInCloud(errors.New("network down")) {
		t.Fatal("a plain error must not be treated as a missing file")
	}
}

func TestDownloadJobTracksProgress(t *testing.T) {
	job := &downloadJob{Root: t.TempDir()}
	job.addProgress(120)
	if view := job.view(); view.Bytes != 120 {
		t.Fatalf("in-flight bytes = %d", view.Bytes)
	}
	job.addDone(500, 120)
	view := job.view()
	if view.Bytes != 500 || view.Done != 1 {
		t.Fatalf("view = %+v", view)
	}
	// A failed transfer removes its partial bytes.
	job.addProgress(80)
	job.dropProgress(80)
	if view := job.view(); view.Bytes != 500 {
		t.Fatalf("bytes after drop = %d", view.Bytes)
	}
}

func TestClearFinishedKeepsActiveJobs(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}}
	add := func(id, status string) {
		job := &downloadJob{ID: id, status: status}
		queue.jobs[id] = job
		queue.order = append(queue.order, id)
	}
	add("done", "done")
	add("running", "running")
	add("failed", "failed")
	add("paused", "paused")

	if removed := queue.ClearFinished(); removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	views := queue.Snapshot()
	if len(views) != 2 || views[0].ID != "paused" || views[1].ID != "running" {
		t.Fatalf("remaining jobs = %+v", views)
	}
}

func TestDownloadJobFinishCallback(t *testing.T) {
	queue := newDownloadQueue(nil)
	done := make(chan string, 1)
	job := &downloadJob{
		TaskName: "测试",
		Root:     t.TempDir(), // not under /vol, so the job fails fast
		OnFinish: func(status string) { done <- status },
	}
	queue.Enqueue(job)

	select {
	case status := <-done:
		if status != "failed" {
			t.Fatalf("status = %q", status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnFinish was not called")
	}
}

func TestSplitCloudPath(t *testing.T) {
	if parent, name := splitCloudPath("foo"); parent != "/" || name != "foo" {
		t.Fatalf("bare name = %q, %q", parent, name)
	}
	if parent, name := splitCloudPath("/tv/Show"); parent != "/tv" || name != "Show" {
		t.Fatalf("nested = %q, %q", parent, name)
	}
	if parent, name := splitCloudPath("/tv"); parent != "/" || name != "tv" {
		t.Fatalf("top level = %q, %q", parent, name)
	}
}

// ---------- P0-1 文件级去重 ----------

// cloudForFiles builds a fake Quark API in front of a local file server and
// counts how often a download URL was asked for: one transfer means one hit.
func cloudForFiles(t *testing.T, serveFile http.HandlerFunc) (*quark.Client, *atomic.Int64) {
	t.Helper()
	files := httptest.NewServer(serveFile)
	t.Cleanup(files.Close)
	hits := &atomic.Int64{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"status":200,"data":[{"download_url":"`+files.URL+`/f"}]}`)
	}))
	t.Cleanup(api.Close)
	client := quark.New("")
	client.SetBaseURL(api.URL, api.URL)
	return client, hits
}

// allowTempDownloadRoots loosens the fnOS storage-space rule so a batch can
// download into a temp directory.
func allowTempDownloadRoots(t *testing.T) {
	t.Helper()
	original := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() { localRootValidator = original })
}

// waitFinish waits for a batch to report its terminal status.
func waitFinish(t *testing.T, done <-chan string) string {
	t.Helper()
	select {
	case status := <-done:
		return status
	case <-time.After(5 * time.Second):
		t.Fatal("下载批次没有在超时前结束")
	}
	return ""
}

// cloudCountingDownloads builds a fake Quark API that hands out one URL per fid
// and counts how often each fid's download URL was requested: it proves which
// files a batch really fetched instead of only which ones it reported.
func cloudCountingDownloads(t *testing.T, serve func(fid string, w http.ResponseWriter)) (*quark.Client, func(fid string) int) {
	t.Helper()
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serve(strings.TrimPrefix(r.URL.Path, "/"), w)
	}))
	t.Cleanup(files.Close)
	var mu sync.Mutex
	hits := map[string]int{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			FIDs []string `json:"fids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		mu.Lock()
		for _, fid := range request.FIDs {
			hits[fid]++
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		data := make([]map[string]string, 0, len(request.FIDs))
		for _, fid := range request.FIDs {
			data = append(data, map[string]string{"download_url": files.URL + "/" + fid})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "status": 200, "data": data})
	}))
	t.Cleanup(api.Close)
	client := quark.New("")
	client.SetBaseURL(api.URL, api.URL)
	return client, func(fid string) int {
		mu.Lock()
		defer mu.Unlock()
		return hits[fid]
	}
}

func TestEnqueueDropsFilesOwnedByAnotherBatch(t *testing.T) {
	root := t.TempDir()
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	running := &downloadJob{
		ID:       "dl-running",
		TaskName: "任务甲",
		Root:     root,
		status:   "running",
		Items:    []downloadItem{{RelPath: "S01E01.mkv", FID: "f1"}},
	}
	queue.jobs[running.ID] = running
	queue.order = append(queue.order, running.ID)

	// Same file, another task name: the old fold only merged batches of the same
	// task, so this is exactly the pair that used to truncate one .part file.
	duplicate := &downloadJob{TaskName: "任务乙", Root: root,
		Items: []downloadItem{{RelPath: "S01E01.mkv", FID: "f9"}}}
	if id := queue.Enqueue(duplicate); id != "" {
		t.Fatalf("只含重复文件的批次也入队了：%q", id)
	}
	if len(queue.order) != 1 {
		t.Fatalf("队列 = %v，只应有运行中的批次", queue.order)
	}

	// A batch that also brings a new file keeps that one.
	mixed := &downloadJob{TaskName: "任务乙", Root: root, Items: []downloadItem{
		{RelPath: "S01E01.mkv", FID: "f9"},
		{RelPath: "S01E02.mkv", FID: "f2"},
	}}
	id := queue.Enqueue(mixed)
	if id == "" {
		t.Fatal("带新文件的批次必须入队")
	}
	if got := queue.get(id); got == nil || len(got.Items) != 1 || got.Items[0].RelPath != "S01E02.mkv" {
		t.Fatalf("过滤后的条目 = %+v", got)
	}
	if got := queue.get(id).view().Total; got != 1 {
		t.Fatalf("批次条目数 = %d，want 1", got)
	}

	// Once the first batch ended, the file is free again: a later run of another
	// task must still be able to download it (overwrite is its own decision).
	running.markFinished("done")
	later := &downloadJob{TaskName: "任务丙", Root: root,
		Items: []downloadItem{{RelPath: "S01E01.mkv", FID: "f9"}}}
	if id := queue.Enqueue(later); id == "" {
		t.Fatal("已结束的批次不应继续占用文件")
	}
}

func TestEnqueueDropsPendingItemAndNamesItsOwner(t *testing.T) {
	root := t.TempDir()
	var logs strings.Builder
	queue := &downloadQueue{
		jobs:   map[string]*downloadJob{},
		queue:  make(chan *downloadJob, 8),
		logger: log.New(&logs, "", 0),
	}
	// A paused batch counts as unfinished: resuming it must not find a second
	// batch writing the same .part file.
	paused := &downloadJob{
		ID:       "dl-paused",
		TaskName: "任务甲",
		Root:     root,
		status:   "paused",
		Items:    []downloadItem{{RelPath: "S01E01.mkv", FID: "f1"}},
	}
	queue.jobs[paused.ID] = paused
	queue.order = append(queue.order, paused.ID)

	second := &downloadJob{TaskName: "任务乙", Root: root,
		Items: []downloadItem{{RelPath: "S01E01.mkv", FID: "f9"}}}
	if id := queue.Enqueue(second); id != "" {
		t.Fatalf("未完成条目被其它批次占用时不应入队：%q", id)
	}
	if len(queue.order) != 1 {
		t.Fatalf("队列 = %v，只应有原批次", queue.order)
	}
	if got := logs.String(); !strings.Contains(got, "⚠ 跳过 S01E01.mkv：已由批次 dl-paused 处理（状态 pending）") {
		t.Fatalf("跳过日志缺少归属批次：\n%s", got)
	}
}

func TestOverwriteBatchMayRetakeFinishedItemOfAnotherBatch(t *testing.T) {
	payloadOne := bytes.Repeat([]byte("one"), 50)
	payloadTwo := bytes.Repeat([]byte("two"), 50)
	release := make(chan struct{})
	client, hits := cloudCountingDownloads(t, func(fid string, w http.ResponseWriter) {
		switch fid {
		case "f1":
			_, _ = w.Write(payloadOne)
		case "f2":
			<-release
			_, _ = w.Write(payloadTwo)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	allowTempDownloadRoots(t)

	var logs strings.Builder
	queue := newDownloadQueue(log.New(&logs, "", 0))
	root := t.TempDir()
	// 第一个批次下两个文件，第二个文件卡在慢速上游里，让它保持 running。
	firstDone := make(chan string, 1)
	first := &downloadJob{
		TaskName: "任务甲", Root: root, Client: client, Concurrency: 1,
		Items: []downloadItem{
			{RelPath: "01.mkv", FID: "f1", Size: int64(len(payloadOne))},
			{RelPath: "02.mkv", FID: "f2", Size: int64(len(payloadTwo))},
		},
	}
	first.OnFinish = func(status string) { firstDone <- status }
	queue.Enqueue(first)

	// 等 01.mkv 真正落盘（状态 done），此时第一个批次仍在跑第二个文件。
	deadline := time.Now().Add(5 * time.Second)
	for {
		first.mu.Lock()
		state := first.itemStates["01.mkv"]
		first.mu.Unlock()
		if state == itemDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("第一个文件没有在超时前完成")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := first.currentStatus(); got != "running" {
		t.Fatalf("第一个批次状态 = %q，用例前提是它仍在运行", got)
	}

	// overwrite 批次想重下已落盘的那一集：必须放行，否则"重下"永远不可能。
	secondDone := make(chan string, 1)
	second := &downloadJob{
		TaskName: "任务乙", Root: root, Client: client, Overwrite: true,
		Items: []downloadItem{{RelPath: "01.mkv", FID: "f1", Size: int64(len(payloadOne))}},
	}
	second.OnFinish = func(status string) { secondDone <- status }
	id := queue.Enqueue(second)
	if id == "" {
		t.Fatal("其它批次已完成的条目必须放行")
	}

	close(release)
	if status := waitFinish(t, firstDone); status != "done" {
		t.Fatalf("第一个批次状态 = %q", status)
	}
	if status := waitFinish(t, secondDone); status != "done" {
		t.Fatalf("第二个批次状态 = %q", status)
	}
	if got := hits("f1"); got != 2 {
		t.Fatalf("01.mkv 被下载 %d 次，want 2（重下必须真的重传）", got)
	}
	if got := hits("f2"); got != 1 {
		t.Fatalf("02.mkv 被下载 %d 次，want 1", got)
	}
	if got := strings.Count(logs.String(), "✓ 01.mkv"); got != 2 {
		t.Fatalf("✓ 01.mkv 出现 %d 次，want 2：\n%s", got, logs.String())
	}
	if content, err := os.ReadFile(filepath.Join(root, "01.mkv")); err != nil || !bytes.Equal(content, payloadOne) {
		t.Fatalf("01.mkv 内容 = %q（%v）", content, err)
	}
}

func TestClaimFileBlocksSecondWriter(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}}
	key, claimed := queue.claimFile("/vol2/tv/甲", "S01E01.mkv")
	if !claimed || key == "" {
		t.Fatalf("首次占位失败：key=%q claimed=%v", key, claimed)
	}
	// The same target reached through another spelling of the root.
	if _, claimed := queue.claimFile("/vol2/tv/甲/", "/S01E01.mkv"); claimed {
		t.Fatal("同名文件的第二次占位必须被拒绝")
	}
	if _, claimed := queue.claimFile("/vol2/tv/甲", "S01E02.mkv"); !claimed {
		t.Fatal("另一个文件不应被阻挡")
	}
	queue.releaseFile(key)
	if _, claimed := queue.claimFile("/vol2/tv/甲", "S01E01.mkv"); !claimed {
		t.Fatal("释放后的文件必须可以再次占位")
	}
	// A path the transfer rejects anyway is not deduped: it fails with its own
	// message instead of being dropped silently.
	if key, claimed := queue.claimFile("/vol2/tv/甲", "../escape.mkv"); !claimed || key != "" {
		t.Fatalf("非法路径 = %q, %v", key, claimed)
	}
}

func TestSecondTaskSkipsFileOfFinishedBatch(t *testing.T) {
	payload := "episode-bytes"
	client, hits := cloudForFiles(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	})
	allowTempDownloadRoots(t)

	var logs strings.Builder
	queue := newDownloadQueue(log.New(&logs, "", 0))
	root := t.TempDir()
	item := downloadItem{RelPath: "S01E01.mkv", FID: "f1", Size: int64(len(payload))}

	firstDone := make(chan string, 1)
	first := &downloadJob{TaskName: "任务甲", Root: root, Client: client, Items: []downloadItem{item}}
	first.OnFinish = func(status string) { firstDone <- status }
	queue.Enqueue(first)
	if status := waitFinish(t, firstDone); status != "done" {
		t.Fatalf("第一个批次状态 = %q", status)
	}

	// Another task pointing at the same root: the file already exists, so the
	// transfer must skip it instead of asking the cloud again.
	secondDone := make(chan string, 1)
	second := &downloadJob{TaskName: "任务乙", Root: root, Client: client, Items: []downloadItem{item}}
	second.OnFinish = func(status string) { secondDone <- status }
	id := queue.Enqueue(second)
	if id == "" {
		t.Fatal("已结束的批次不能阻止后续批次入队")
	}
	if status := waitFinish(t, secondDone); status != "done" {
		t.Fatalf("第二个批次状态 = %q", status)
	}

	view := queue.get(id).view()
	if view.Skipped != 1 || view.Done != 0 || view.Failed != 0 {
		t.Fatalf("第二个批次计数 = %+v，want skipped=1", view)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("下载地址被请求 %d 次，want 1", got)
	}
	if got := strings.Count(logs.String(), "✓ S01E01.mkv"); got != 1 {
		t.Fatalf("成功日志出现 %d 次，want 1：\n%s", got, logs.String())
	}
}

func TestEnqueueDuringTransferKeepsOnePartialFile(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789"), 1000)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	client, hits := cloudForFiles(t, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		_, _ = w.Write(payload)
	})
	allowTempDownloadRoots(t)

	queue := newDownloadQueue(nil)
	root := t.TempDir()
	item := downloadItem{RelPath: "S01E01.mkv", FID: "f1", Size: int64(len(payload))}

	done := make(chan string, 1)
	first := &downloadJob{TaskName: "任务甲", Root: root, Client: client, Items: []downloadItem{item}}
	first.OnFinish = func(status string) { done <- status }
	queue.Enqueue(first)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("第一个批次的传输没有开始")
	}

	// Two more enqueues of the same batch while the first one writes the file:
	// nothing may join the queue, otherwise two goroutines would write the same
	// .part file and rename a broken result into place.
	for index := 0; index < 2; index++ {
		again := &downloadJob{
			TaskName: fmt.Sprintf("任务%d", index+2),
			Root:     root,
			Client:   client,
			Items:    []downloadItem{item},
		}
		if id := queue.Enqueue(again); id != "" {
			t.Fatalf("第 %d 次重复入队通过了：%q", index+1, id)
		}
	}
	if views := queue.Snapshot(); len(views) != 1 {
		t.Fatalf("队列 = %d 个批次，want 1", len(views))
	}

	close(release)
	if status := waitFinish(t, done); status != "done" {
		t.Fatalf("第一个批次状态 = %q", status)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "S01E01.mkv" {
		t.Fatalf("下载目录内容 = %v，want 只有一个落地文件（不能留下 .part）", entries)
	}
	content, err := os.ReadFile(filepath.Join(root, "S01E01.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if len(content) != len(payload) {
		t.Fatalf("落盘大小 = %d，want %d（stub 的大小）", len(content), len(payload))
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("下载地址被请求 %d 次，want 1", got)
	}
}

// ---------- P0-2 队列持久化 ----------

func TestRestoreStatusMapping(t *testing.T) {
	cases := map[string]string{
		"queued":   "queued",
		"paused":   "paused",
		"running":  "queued", // 重启必然中断传输，.part 让续传从这里接上
		"done":     "",
		"failed":   "",
		"canceled": "",
		"":         "",
	}
	for stored, want := range cases {
		if got := restoreStatus(stored); got != want {
			t.Fatalf("restoreStatus(%q) = %q，want %q", stored, got, want)
		}
	}
}

func TestDownloadQueuePersistAndRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), downloadsFileName)
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8), persistPath: path}
	queuedAt := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	queue.order = []string{"dl-queued", "dl-running", "dl-paused", "dl-done"}
	queue.jobs["dl-queued"] = &downloadJob{
		ID: "dl-queued", TaskName: "甲", Root: "/vol2/tv/甲", status: "queued",
		Concurrency: 3, MinFreeGB: 5, Overwrite: true, queuedAt: queuedAt,
		Items: []downloadItem{{RelPath: "01.mkv", FID: "f1", Size: 10}, {RelPath: "02.mkv", FID: "f2", Size: 20}},
	}
	// 01.mkv 已经落盘：落盘清单必须记下来，重启后不能在 overwrite 批次里被再下一遍。
	queue.jobs["dl-queued"].setItemState("01.mkv", itemDone)
	queue.jobs["dl-running"] = &downloadJob{
		ID: "dl-running", TaskName: "乙", Root: "/vol2/tv/乙", status: "running",
		Items: []downloadItem{{RelPath: "03.mkv", FID: "f3", Size: 30}},
	}
	queue.jobs["dl-paused"] = &downloadJob{
		ID: "dl-paused", TaskName: "丙", Root: "/vol2/tv/丙", status: "paused",
		Items: []downloadItem{{RelPath: "04.mkv", FID: "f4", Size: 40}},
	}
	queue.jobs["dl-done"] = &downloadJob{
		ID: "dl-done", TaskName: "丁", Root: "/vol2/tv/丁", status: "done",
		Items: []downloadItem{{RelPath: "05.mkv", FID: "f5", Size: 50}},
	}
	queue.persistNow()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("队列文件没有写出来: %v", err)
	}
	var stored downloadPersistFile
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("队列文件不是合法 JSON: %v", err)
	}
	// 只落未终结的批次，且保持入队顺序。
	if len(stored.Jobs) != 3 {
		t.Fatalf("落盘批次 = %d，want 3（%+v）", len(stored.Jobs), stored.Jobs)
	}
	if stored.Jobs[0].ID != "dl-queued" || stored.Jobs[1].ID != "dl-running" || stored.Jobs[2].ID != "dl-paused" {
		t.Fatalf("落盘顺序 = %v", stored.Jobs)
	}
	first := stored.Jobs[0]
	if first.TaskName != "甲" || first.Root != "/vol2/tv/甲" || !first.Overwrite || first.Concurrency != 3 || first.MinFreeGB != 5 {
		t.Fatalf("落盘字段丢失: %+v", first)
	}
	if first.QueuedAt != queuedAt.Format(time.RFC3339) {
		t.Fatalf("queued_at = %q", first.QueuedAt)
	}
	if len(first.Items) != 2 || first.Items[1].Rel != "02.mkv" || first.Items[1].FID != "f2" || first.Items[1].Size != 20 {
		t.Fatalf("落盘条目 = %+v", first.Items)
	}
	if len(first.Done) != 1 || first.Done[0] != "01.mkv" {
		t.Fatalf("落盘完成清单 = %v，want [01.mkv]", first.Done)
	}

	// 反序列化后状态映射：queued/paused 原样回来，running 降级为 queued。
	restored := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8), persistPath: path}
	restored.restore()
	byID := map[string]downloadJobView{}
	for _, view := range restored.Snapshot() {
		byID[view.ID] = view
	}
	if len(byID) != 3 {
		t.Fatalf("恢复批次 = %d，want 3（%+v）", len(byID), byID)
	}
	if byID["dl-queued"].Status != "queued" || byID["dl-paused"].Status != "paused" || byID["dl-running"].Status != "queued" {
		t.Fatalf("恢复状态 = %+v", byID)
	}
	if byID["dl-queued"].Total != 2 || byID["dl-queued"].TotalBytes != 30 || byID["dl-running"].TotalBytes != 30 {
		t.Fatalf("恢复计数 = %+v", byID)
	}
	if !restored.get("dl-paused").isPaused() {
		t.Fatal("恢复后的暂停批次必须仍是暂停状态")
	}
	restoredQueued := restored.get("dl-queued")
	restoredQueued.mu.Lock()
	fullItems := len(restoredQueued.Items)
	pending := append([]downloadItem(nil), restoredQueued.pendingItems...)
	doneState := restoredQueued.itemStates["01.mkv"]
	restoredQueued.mu.Unlock()
	if fullItems != 2 {
		t.Fatalf("恢复后 Items 必须保留全量（UI 的 total 不变）：%d", fullItems)
	}
	if len(pending) != 1 || pending[0].RelPath != "02.mkv" {
		t.Fatalf("恢复后待下载条目 = %+v，want 只有 02.mkv", pending)
	}
	if doneState != itemDone {
		t.Fatalf("恢复后已完成条目的明细状态 = %q，want done", doneState)
	}
	if _, ok := byID["dl-done"]; ok {
		t.Fatal("已结束的批次不应回到队列")
	}
	// 重新入队的批次要交给 worker（这里没有 worker，看 channel 里排队即可）。
	deadline := time.Now().Add(2 * time.Second)
	for len(restored.queue) != 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := len(restored.queue); got != 2 {
		t.Fatalf("交给 worker 的批次 = %d，want 2", got)
	}
}

// TestRestoredOverwriteBatchSkipsFinishedFiles pins the P0-2/P0-4 interaction:
// an overwrite batch (refresh=update) restored after a reboot must only fetch
// the files that were still missing, not download the whole batch again.
func TestRestoredOverwriteBatchSkipsFinishedFiles(t *testing.T) {
	client, hits := cloudCountingDownloads(t, func(fid string, w http.ResponseWriter) {
		switch fid {
		case "f1":
			_, _ = io.WriteString(w, "one")
		case "f2":
			_, _ = io.WriteString(w, "two")
		case "f3":
			_, _ = io.WriteString(w, "three")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	allowTempDownloadRoots(t)
	root := t.TempDir()
	// 重启前已经落盘的两个文件。
	for name, body := range map[string]string{"01.mkv": "one", "02.mkv": "two"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), downloadsFileName)
	before := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8), persistPath: path}
	job := &downloadJob{
		ID: "dl-ow", TaskName: "任务甲", Root: root, status: "running", Overwrite: true,
		Items: []downloadItem{
			{RelPath: "01.mkv", FID: "f1", Size: 3},
			{RelPath: "02.mkv", FID: "f2", Size: 3},
			{RelPath: "03.mkv", FID: "f3", Size: 5},
		},
	}
	job.setItemState("01.mkv", itemDone)
	job.setItemState("02.mkv", itemSkipped)
	before.jobs[job.ID] = job
	before.order = []string{job.ID}
	before.persistNow()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored downloadPersistFile
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Jobs) != 1 || strings.Join(stored.Jobs[0].Done, ",") != "01.mkv,02.mkv" {
		t.Fatalf("落盘完成清单 = %+v，want 01.mkv,02.mkv", stored.Jobs)
	}

	queue := newDownloadQueue(nil)
	queue.attachPersistence(path, func() *quark.Client { return client })
	t.Cleanup(queue.detachPersistence)
	deadline := time.Now().Add(5 * time.Second)
	var views []downloadJobView
	for {
		views = queue.Snapshot()
		if len(views) == 1 {
			switch views[0].Status {
			case "done":
				// 全量 total，已完成的两个文件也算进完成数与字节数：恢复后的进度
				// 必须是 3/3，而不是从 0/3 重新开始数。
				if views[0].Total != 3 || views[0].Done != 3 || views[0].Bytes != 11 || views[0].TotalBytes != 11 {
					t.Fatalf("恢复批次计数 = %+v，want total=3 done=3 bytes=11", views[0])
				}
			case "failed":
				t.Fatalf("恢复批次失败：%+v", views[0])
			}
			if views[0].Status == "done" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("恢复批次没有在超时前跑完：%+v", views)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := hits("f1"); got != 0 {
		t.Fatalf("已落盘的 01.mkv 被重新下载 %d 次", got)
	}
	if got := hits("f2"); got != 0 {
		t.Fatalf("已落盘的 02.mkv 被重新下载 %d 次", got)
	}
	if got := hits("f3"); got != 1 {
		t.Fatalf("剩余文件被下载 %d 次，want 1", got)
	}
	if content, err := os.ReadFile(filepath.Join(root, "03.mkv")); err != nil || string(content) != "three" {
		t.Fatalf("03.mkv 内容 = %q（%v）", content, err)
	}
	// 明细里已完成的条目也必须是 done，用户展开批次能看到真实状态。
	states := map[string]string{}
	for _, view := range queue.SnapshotDetail() {
		for _, item := range view.Items {
			states[item.Rel] = item.State
		}
	}
	if states["01.mkv"] != itemDone || states["02.mkv"] != itemDone || states["03.mkv"] != itemDone {
		t.Fatalf("恢复批次的明细状态 = %v", states)
	}
}

func TestRestoredBatchRunsPrepareBeforeTransfer(t *testing.T) {
	// 存储空间没挂载时，恢复的批次必须在写盘之前就被 prepare() 拦住，否则整批
	// 会落到系统盘上。
	stubMounts(t, []string{"/", "/vol1"}, nil)
	root := "/vol2/qas-restore-guard-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	path := filepath.Join(t.TempDir(), downloadsFileName)
	payload, err := json.Marshal(downloadPersistFile{Jobs: []downloadPersistJob{{
		ID:       "dl-restored",
		TaskName: "空枪",
		Root:     root,
		Status:   "running",
		Items:    []downloadPersistItem{{Rel: "电影/空枪.mkv", FID: "f1", Size: 10}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	var logs strings.Builder
	queue := newDownloadQueue(log.New(&logs, "", 0))
	// 没有 Cookie 也要先报"未挂载"：prepare() 在客户端之前跑。
	queue.attachPersistence(path, nil)
	// 恢复会起一个写盘 goroutine：先停掉它再读日志/交还临时目录，否则它可能在
	// t.TempDir 清理或日志读取的同时写盘（-race 下会被判成竞争）。
	t.Cleanup(queue.detachPersistence)
	deadline := time.Now().Add(5 * time.Second)
	for {
		views := queue.Snapshot()
		if len(views) == 1 && views[0].Status == "failed" {
			if !strings.Contains(views[0].Message, "未挂载") {
				t.Fatalf("恢复批次失败原因 = %q，want 未挂载", views[0].Message)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("恢复的批次没有按预期失败：%+v", views)
		}
		time.Sleep(10 * time.Millisecond)
	}
	queue.detachPersistence()
	// 用户必须能从日志里看出"批次出队了，要重跑任务"，而不是以为它还挂着。
	if got := logs.String(); !strings.Contains(got, "已从待恢复队列移除") {
		t.Fatalf("恢复批次失败日志缺少出队提示：\n%s", got)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("%s 被创建了，但存储空间没有挂载", root)
	}
}

// TestServerRestoresQueueOnStart checks the wiring in server.New: a batch left
// in <appdata>/downloads.json by the previous process is picked up at startup
// and goes through the normal worker path.
func TestServerRestoresQueueOnStart(t *testing.T) {
	stubMounts(t, []string{"/", "/vol1"}, nil)
	root := "/vol2/qas-restart-guard-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	dataDir := t.TempDir()
	path := filepath.Join(dataDir, downloadsFileName)
	payload, err := json.Marshal(downloadPersistFile{Jobs: []downloadPersistJob{{
		ID:       "dl-previous",
		TaskName: "空枪",
		Root:     root,
		Status:   "queued",
		Items:    []downloadPersistItem{{Rel: "电影/空枪.mkv", FID: "f1", Size: 10}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	instance, _ := newTestServerWithConfigAndDataDir(t, testConfig, dataDir)
	t.Cleanup(instance.downloads.detachPersistence)
	deadline := time.Now().Add(5 * time.Second)
	for {
		views := instance.downloads.Snapshot()
		if len(views) == 1 {
			if views[0].ID != "dl-previous" {
				t.Fatalf("恢复批次 id = %q", views[0].ID)
			}
			if views[0].Status == "failed" {
				if !strings.Contains(views[0].Message, "未挂载") {
					t.Fatalf("恢复批次失败原因 = %q", views[0].Message)
				}
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("控制台启动后没有恢复队列：%+v", views)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ---------- P0-3 可观测 ----------

func TestDownloadViewsExposeETAAndQueuePosition(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	running := &downloadJob{
		ID: "dl-run", TaskName: "甲", Root: "/vol2/tv/甲", status: "running", TotalBytes: 1000,
		Items: []downloadItem{{RelPath: "01.mkv", FID: "f1", Size: 400}, {RelPath: "02.mkv", FID: "f2", Size: 600}},
	}
	running.bytes = 400
	running.speed = 100
	running.lastRead = time.Now()
	running.setItemState("01.mkv", itemDone)
	waiting := &downloadJob{
		ID: "dl-queued", TaskName: "乙", Root: "/vol2/tv/乙", status: "queued", TotalBytes: 600,
		Items: []downloadItem{{RelPath: "03.mkv", FID: "f3", Size: 600}},
	}
	// A paused batch keeps its speed sample but must not show an ETA.
	paused := &downloadJob{
		ID: "dl-paused", TaskName: "丙", Root: "/vol2/tv/丙", status: "paused", TotalBytes: 100,
		Items: []downloadItem{{RelPath: "04.mkv", FID: "f4", Size: 100}},
	}
	paused.bytes = 50
	paused.speed = 100
	paused.lastRead = time.Now()
	finished := &downloadJob{
		ID: "dl-done", TaskName: "丁", Root: "/vol2/tv/丁", status: "done",
		Items: []downloadItem{{RelPath: "05.mkv", FID: "f5", Size: 5}},
	}
	queue.order = []string{"dl-run", "dl-queued", "dl-done", "dl-paused"}
	queue.jobs[running.ID] = running
	queue.jobs[waiting.ID] = waiting
	queue.jobs[paused.ID] = paused
	queue.jobs[finished.ID] = finished

	byID := map[string]downloadJobView{}
	for _, view := range queue.Snapshot() {
		byID[view.ID] = view
	}
	if got := byID["dl-run"].ETASeconds; got != 6 {
		t.Fatalf("运行中批次 eta_seconds = %d，want 6", got)
	}
	if got := byID["dl-queued"].QueuePos; got != 2 {
		t.Fatalf("排队批次 queue_pos = %d，want 2", got)
	}
	if got := byID["dl-paused"].QueuePos; got != 3 {
		t.Fatalf("暂停批次 queue_pos = %d，want 3", got)
	}
	if got := byID["dl-done"].QueuePos; got != 0 {
		t.Fatalf("已结束批次不应有 queue_pos：%d", got)
	}
	if byID["dl-paused"].ETASeconds != 0 || byID["dl-queued"].ETASeconds != 0 {
		t.Fatalf("暂停/排队批次不应给 ETA：%+v", byID)
	}
	if len(byID["dl-run"].Items) != 0 {
		t.Fatal("列表视图不应带明细（体积）")
	}

	detail := map[string]downloadJobView{}
	for _, view := range queue.SnapshotDetail() {
		detail[view.ID] = view
	}
	items := detail["dl-run"].Items
	if len(items) != 2 {
		t.Fatalf("明细条目 = %+v，want 2", items)
	}
	if items[0].State != "done" || items[1].State != "pending" {
		t.Fatalf("明细状态 = %+v", items)
	}
	if items[0].Rel != "01.mkv" || items[0].FID != "f1" || items[0].Size != 400 || items[1].Size != 600 {
		t.Fatalf("明细字段 = %+v", items)
	}
}

func TestDownloadsDetailQueryShape(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	job := &downloadJob{
		ID: "dl-1", TaskName: "甲", Root: "/vol2/tv/甲", status: "running", TotalBytes: 10,
		Items: []downloadItem{{RelPath: "01.mkv", FID: "f1", Size: 10}},
	}
	job.bytes = 5
	job.speed = 1
	job.lastRead = time.Now()
	queue.jobs[job.ID] = job
	queue.order = []string{job.ID}
	instance := &Server{downloads: queue}

	plain := httptest.NewRecorder()
	instance.handleDownloads(plain, httptest.NewRequest(http.MethodGet, "/api/downloads", nil))
	if plain.Code != http.StatusOK {
		t.Fatalf("GET /api/downloads = %d", plain.Code)
	}
	body := plain.Body.String()
	if strings.Contains(body, `"items"`) {
		t.Fatalf("不带 detail 的响应不应包含明细：%s", body)
	}
	if !strings.Contains(body, `"queue_pos":1`) || !strings.Contains(body, `"eta_seconds":5`) {
		t.Fatalf("旧形状缺少新字段：%s", body)
	}

	detailed := httptest.NewRecorder()
	instance.handleDownloads(detailed, httptest.NewRequest(http.MethodGet, "/api/downloads?detail=1", nil))
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Jobs []downloadJobView `json:"jobs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(detailed.Body.Bytes(), &payload); err != nil {
		t.Fatalf("detail 响应不是合法 JSON: %v", err)
	}
	if !payload.Success || len(payload.Data.Jobs) != 1 {
		t.Fatalf("detail 响应 = %+v", payload)
	}
	items := payload.Data.Jobs[0].Items
	if len(items) != 1 || items[0].Rel != "01.mkv" || items[0].FID != "f1" || items[0].Size != 10 || items[0].State != "pending" {
		t.Fatalf("detail 明细 = %+v", items)
	}
}

// ---------- P1-1 队列优先级 ----------

// TestPausedHighPriorityDoesNotPreempt keeps the yield rule narrow: a paused
// batch waits for the user and must never take a running batch's slot.
func TestPausedHighPriorityDoesNotPreempt(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	running := &downloadJob{
		ID: "dl-low", TaskName: "追更", Root: "/vol2/tv/追更", status: "running", Priority: "low",
		Items: []downloadItem{{RelPath: "a.mkv", FID: "f1"}},
	}
	waiting := &downloadJob{
		ID: "dl-high", TaskName: "升级", Root: "/vol2/tv/升级", status: "paused", Priority: "high",
		Items: []downloadItem{{RelPath: "b.mkv", FID: "f2"}},
	}
	queue.jobs[running.ID] = running
	queue.jobs[waiting.ID] = waiting
	queue.order = []string{running.ID, waiting.ID}

	if queue.preferHigher(running) {
		t.Fatal("暂停中的高优先级批次不该抢占，它需要用户先恢复")
	}
	waiting.setStatus("queued")
	if !queue.preferHigher(running) {
		t.Fatal("排队中的高优先级批次必须让正在跑的低优先级批次让位")
	}
	// 同优先级不抢占：按入队序跑完即可。
	waiting.setStatus("queued")
	waiting.Priority = "low"
	if queue.preferHigher(running) {
		t.Fatal("同优先级不应抢占")
	}
}

func TestQueueOrdersByPriorityThenEnqueueOrder(t *testing.T) {
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8)}
	enqueue := func(name, priority string) string {
		return queue.Enqueue(&downloadJob{
			TaskName: name,
			Root:     "/vol2/tv/" + name,
			Priority: priority,
			Items:    []downloadItem{{RelPath: name + ".mkv", FID: name}},
		})
	}
	lowFirst := enqueue("low-one", "low")
	normal := enqueue("normal-one", "normal")
	high := enqueue("high-one", "high")
	lowSecond := enqueue("low-two", "low")
	// 未知值在入队侧按 normal 处理（写接口早已返回 400，这里是防御性归一化）。
	unknown := enqueue("unknown-one", "urgent")

	want := map[string]int{high: 1, normal: 2, unknown: 3, lowFirst: 4, lowSecond: 5}
	for _, detail := range []bool{false, true} {
		views := queue.Snapshot()
		if detail {
			views = queue.SnapshotDetail()
		}
		positions := map[string]int{}
		priorities := map[string]string{}
		for _, view := range views {
			positions[view.ID] = view.QueuePos
			priorities[view.ID] = view.Priority
		}
		for id, position := range want {
			if got := positions[id]; got != position {
				t.Fatalf("detail=%v 批次 %s 的 queue_pos = %d，want %d（全部：%v）",
					detail, id, got, position, positions)
			}
		}
		// 徽标只给非默认批次，normal 一律省略。
		if priorities[high] != "high" || priorities[lowFirst] != "low" || priorities[normal] != "" || priorities[unknown] != "" {
			t.Fatalf("detail=%v priority 字段 = %v", detail, priorities)
		}
	}
}

func TestHighPriorityTakesOverAtFileBoundary(t *testing.T) {
	payloadLowOne := bytes.Repeat([]byte("L1"), 40)
	payloadLowTwo := bytes.Repeat([]byte("L2"), 40)
	payloadHigh := bytes.Repeat([]byte("HH"), 40)
	gate := make(chan struct{})
	started := make(chan struct{})
	var startedOnce sync.Once
	var mu sync.Mutex
	var served []string
	client, _ := cloudCountingDownloads(t, func(fid string, w http.ResponseWriter) {
		mu.Lock()
		served = append(served, fid)
		mu.Unlock()
		switch fid {
		case "low1":
			startedOnce.Do(func() { close(started) })
			<-gate
			_, _ = w.Write(payloadLowOne)
		case "low2":
			_, _ = w.Write(payloadLowTwo)
		case "high1":
			_, _ = w.Write(payloadHigh)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	allowTempDownloadRoots(t)

	var logs strings.Builder
	// This case pins the single-slot file-boundary yield; the multi-worker pool
	// runs independent batches concurrently (covered in download_queue_workers_test.go).
	queue := newDownloadQueueWithWorkers(log.New(&logs, "", 0), 1)

	lowDone := make(chan string, 1)
	low := &downloadJob{
		TaskName: "日常追更", Root: t.TempDir(), Client: client, Priority: "low", Concurrency: 1,
		Items: []downloadItem{
			{RelPath: "low1.mkv", FID: "low1", Size: int64(len(payloadLowOne))},
			{RelPath: "low2.mkv", FID: "low2", Size: int64(len(payloadLowTwo))},
		},
	}
	low.OnFinish = func(status string) { lowDone <- status }
	queue.Enqueue(low)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("低优先级批次的第一个文件没有开始")
	}

	// 90G 的升级批次后到：它是高优先级，不该排在日常追更后面。
	highDone := make(chan string, 1)
	high := &downloadJob{
		TaskName: "临时升级", Root: t.TempDir(), Client: client, Priority: "high", Concurrency: 1,
		Items: []downloadItem{{RelPath: "high1.mkv", FID: "high1", Size: int64(len(payloadHigh))}},
	}
	high.OnFinish = func(status string) { highDone <- status }
	if id := queue.Enqueue(high); id == "" {
		t.Fatal("高优先级批次没有入队")
	}

	close(gate)
	if status := waitFinish(t, highDone); status != "done" {
		t.Fatalf("高优先级批次状态 = %q", status)
	}
	if status := waitFinish(t, lowDone); status != "done" {
		t.Fatalf("低优先级批次状态 = %q", status)
	}

	mu.Lock()
	got := append([]string(nil), served...)
	mu.Unlock()
	want := []string{"low1", "high1", "low2"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("文件请求顺序 = %v，want %v（高优先级应插在 low1 之后、low2 之前）", got, want)
	}
	if low.isPaused() {
		t.Fatal("让位不是暂停，用户不需要干预")
	}
	if view := low.view(); view.Done != 2 || view.Failed != 0 {
		t.Fatalf("低优先级批次 = %+v，want done=2", view)
	}
	if !strings.Contains(logs.String(), "让位") {
		t.Fatalf("缺少让位日志：\n%s", logs.String())
	}
}

func TestSamePriorityKeepsEnqueueOrder(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 20)
	gate := make(chan struct{})
	started := make(chan struct{})
	var startedOnce sync.Once
	var mu sync.Mutex
	var served []string
	client, _ := cloudCountingDownloads(t, func(fid string, w http.ResponseWriter) {
		mu.Lock()
		served = append(served, fid)
		mu.Unlock()
		if fid == "gate" {
			startedOnce.Do(func() { close(started) })
			<-gate
		}
		_, _ = w.Write(payload)
	})
	allowTempDownloadRoots(t)

	// Completion order in one slot is what this case pins; with several workers
	// same-priority batches start in enqueue order but may finish in any order.
	queue := newDownloadQueueWithWorkers(nil, 1)
	finished := make(chan string, 8)
	newJob := func(name, fid, root string) *downloadJob {
		job := &downloadJob{
			TaskName: name, Root: root, Client: client, Priority: "normal", Concurrency: 1,
			Items: []downloadItem{{RelPath: name + ".mkv", FID: fid, Size: int64(len(payload))}},
		}
		job.OnFinish = func(string) { finished <- name }
		return job
	}
	root := t.TempDir()

	// 先占住 worker，让后面两个同优先级批次都在队列里等。
	queue.Enqueue(newJob("gate", "gate", root))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("占位批次没有开始")
	}
	queue.Enqueue(newJob("first", "f1", root))
	queue.Enqueue(newJob("second", "f2", root))
	close(gate)

	order := make([]string, 0, 3)
	for index := 0; index < 3; index++ {
		select {
		case name := <-finished:
			order = append(order, name)
		case <-time.After(5 * time.Second):
			t.Fatalf("只完成了 %v", order)
		}
	}
	if strings.Join(order, ",") != "gate,first,second" {
		t.Fatalf("完成顺序 = %v，want gate,first,second（同优先级按入队序）", order)
	}
}

func TestQueuePriorityPersistedAndRestored(t *testing.T) {
	path := filepath.Join(t.TempDir(), downloadsFileName)
	queue := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8), persistPath: path}
	queue.order = []string{"dl-high", "dl-default"}
	queue.jobs["dl-high"] = &downloadJob{
		ID: "dl-high", TaskName: "升级", Root: "/vol2/tv/升级", Priority: "high", status: "queued",
		Items: []downloadItem{{RelPath: "a.mkv", FID: "f1", Size: 1}},
	}
	// 没写 priority 的批次按 normal 存：队列文件是运行态快照，写清楚比省字段重要。
	queue.jobs["dl-default"] = &downloadJob{
		ID: "dl-default", TaskName: "追更", Root: "/vol2/tv/追更", status: "queued",
		Items: []downloadItem{{RelPath: "b.mkv", FID: "f2", Size: 1}},
	}
	queue.persistNow()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored downloadPersistFile
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Jobs) != 2 || stored.Jobs[0].Priority != "high" || stored.Jobs[1].Priority != "normal" {
		t.Fatalf("落盘 priority = %+v", stored.Jobs)
	}

	// 旧版本的队列文件没有 priority 键：读成 normal，不能报错。
	legacyPath := filepath.Join(t.TempDir(), downloadsFileName)
	legacy := `{"jobs":[{"id":"dl-old","task_name":"旧","root":"/vol2/tv/旧","status":"queued",` +
		`"items":[{"rel":"c.mkv","fid":"f3","size":1}],"queued_at":"2026-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(legacyPath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	restoredLegacy := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8), persistPath: legacyPath}
	restoredLegacy.restore()
	if got := restoredLegacy.get("dl-old"); got == nil || got.Priority != "normal" {
		t.Fatalf("旧文件恢复的批次 = %+v，want priority=normal", got)
	}

	restored := &downloadQueue{jobs: map[string]*downloadJob{}, queue: make(chan *downloadJob, 8), persistPath: path}
	restored.restore()
	if got := restored.get("dl-high"); got == nil || got.Priority != "high" {
		t.Fatalf("恢复后 priority = %+v，want high", got)
	}
	// Snapshot 是"新的在前"，所以按 ID 找位次，别按切片下标。
	position := map[string]int{}
	priorities := map[string]string{}
	views := restored.Snapshot()
	for _, view := range views {
		position[view.ID] = view.QueuePos
		priorities[view.ID] = view.Priority
	}
	if position["dl-high"] != 1 || position["dl-default"] != 2 || priorities["dl-high"] != "high" {
		t.Fatalf("恢复后队列视图 = %+v，want 高优先级排第 1", views)
	}
}

// TestTaskPriorityReachesQueuedBatch pins the plumbing from the task into the
// queue (the job is built in download_collect.go, the queue sorts by it).
func TestTaskPriorityReachesQueuedBatch(t *testing.T) {
	instance, _, root := newDownloadOnlyServer(t)
	// 用例结束前先停掉持久化 writer，再去等批次终止：worker 还在 prepare/transfer
	// 时 t.Cleanup 会恢复全局 localRootValidator，-race 会判成竞争。
	t.Cleanup(instance.downloads.detachPersistence)
	client := instance.newClient("__pus=only")
	task := &quark.Task{
		TaskName:      "临时升级",
		SavePath:      "/tv/源目录",
		DownloadOnly:  true,
		Priority:      "high",
		LocalDownload: &quark.TaskDownload{Enable: true, Dir: root},
	}
	queued, count := instance.enqueueTaskDownload(task, nil, instance.store.Snapshot(), client, func(string, ...any) {}, nil)
	if !queued || count != 1 {
		t.Fatalf("入队 = %v/%d，want true/1", queued, count)
	}
	views := instance.downloads.Snapshot()
	if len(views) != 1 || views[0].Priority != "high" {
		t.Fatalf("队列视图 = %+v，want priority=high", views)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		views = instance.downloads.Snapshot()
		if len(views) == 1 && views[0].Status != "queued" && views[0].Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("批次没有在超时前结束：%+v", views)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
