package server

import (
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

// The four fixture files below cover the four verdicts of judgeLocalCopy:
// same.mkv is identical on disk, diff.mkv is shorter locally (a truncated
// download), bigger.mkv is LARGER locally than in the cloud (a hand-replaced
// higher-bitrate copy) and missing.mkv has no local copy at all.
const (
	consistencySameBody    = "same-size"     // 9 B
	consistencyDiffBody    = "diff-update!"  // 12 B
	consistencyDiffLocal   = "old"           // 3 B: half-written file
	consistencyBiggerBody  = "new"           // 3 B in the cloud
	consistencyBiggerLocal = "0123456789"    // 10 B: user's own replacement
	consistencyMissingBody = "fresh-episode" // 13 B
)

func TestJudgeLocalCopy(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("same.mkv", consistencySameBody)
	write("diff.mkv", consistencyDiffLocal)
	write("bigger.mkv", consistencyBiggerLocal)
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name          string
		rel           string
		cloudSize     int64
		compareSize   bool
		want          localCopyVerdict
		wantLocalSize int64
	}{
		{"默认只看名字，大小不符也跳过", "diff.mkv", 12, false, localCopySame, 3},
		{"默认只看名字，本地更大也跳过", "bigger.mkv", 3, false, localCopySame, 10},
		{"云端更大（本地像半截文件）", "diff.mkv", 12, true, localCopyDiffers, 3},
		{"大小相同", "same.mkv", 9, true, localCopySame, 9},
		{"本地更大（用户换过版本）", "bigger.mkv", 4, true, localCopyLarger, 10},
		{"本地缺失", "missing.mkv", 13, true, localCopyMissing, 0},
		{"云端没有大小时不比大小", "diff.mkv", 0, true, localCopySame, 3},
		{"目录不算文件", "sub", 10, true, localCopyMissing, 0},
		{"越界路径不算已存在", "../escape.mkv", 10, true, localCopyMissing, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			verdict, localSize := judgeLocalCopy(root, c.rel, c.cloudSize, c.compareSize)
			if verdict != c.want || localSize != c.wantLocalSize {
				t.Fatalf("judgeLocalCopy = %v/%d, want %v/%d", verdict, localSize, c.want, c.wantLocalSize)
			}
		})
	}

	// The log wording must name the four cases distinctly.
	labels := map[localCopyVerdict]string{
		localCopySame:    "已存在（同名同大小）",
		localCopyDiffers: "大小不符，将重下",
		localCopyLarger:  "本地更大，保留（云端可能不是更新版本）",
		localCopyMissing: "缺失",
	}
	for verdict, want := range labels {
		if got := verdict.label(); got != want {
			t.Errorf("label(%v) = %q, want %q", verdict, got, want)
		}
	}
}

// TestLocalCopyDecisions pins the P0-4 acceptance matrix: the same local state
// is judged differently per task setting, and a larger local file is never
// replaced by a smaller cloud copy.
func TestLocalCopyDecisions(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("diff.mkv", "100")                    // 3 B, cloud 200 B
	write("bigger.mkv", consistencyBiggerLocal) // 10 B, cloud 4 B
	write("same.mkv", "200")                    // 3 B, cloud 3 B
	diff := downloadItem{RelPath: "diff.mkv", FID: "fid-diff", Size: 200}
	same := downloadItem{RelPath: "same.mkv", FID: "fid-same", Size: 3}
	bigger := downloadItem{RelPath: "bigger.mkv", FID: "fid-bigger", Size: 4}
	missing := downloadItem{RelPath: "missing.mkv", FID: "fid-missing", Size: 200}

	taskFrom := func(t *testing.T, raw string) *quark.Task {
		t.Helper()
		var task quark.Task
		if err := task.UnmarshalJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		return &task
	}
	cases := []struct {
		name     string
		taskJSON string
		items    []downloadItem
		want     []string
		wantLine string
	}{
		{
			name:     "默认 verify=name refresh=missing：大小不符也跳过（旧行为）",
			taskJSON: `{"taskname":"默认"}`,
			items:    []downloadItem{diff, bigger, same, missing},
			want:     []string{"missing.mkv"},
			wantLine: "已存在 3，缺失 1",
		},
		{
			name:     "verify=size：云端更大视为半截，本地更大保留",
			taskJSON: `{"verify":"size"}`,
			items:    []downloadItem{diff, bigger, same, missing},
			want:     []string{"diff.mkv", "missing.mkv"},
			wantLine: "已存在（同名同大小） 1，大小不符，将重下 1，本地更大，保留（云端可能不是更新版本） 1，缺失 1",
		},
		{
			name:     "refresh=update：大小相同仍跳过",
			taskJSON: `{"refresh":"update"}`,
			items:    []downloadItem{same},
			want:     nil,
			wantLine: "已存在（同名同大小） 1，大小不符，将重下 0，本地更大，保留（云端可能不是更新版本） 0，缺失 0",
		},
		{
			name:     "refresh=update：云端更大覆盖重下",
			taskJSON: `{"refresh":"update"}`,
			items:    []downloadItem{diff},
			want:     []string{"diff.mkv"},
			wantLine: "已存在（同名同大小） 0，大小不符，将重下 1，本地更大，保留（云端可能不是更新版本） 0，缺失 0",
		},
		{
			name:     "refresh=update：本地更大不覆盖用户的高码率版本",
			taskJSON: `{"refresh":"update"}`,
			items:    []downloadItem{bigger},
			want:     nil,
			wantLine: "已存在（同名同大小） 0，大小不符，将重下 0，本地更大，保留（云端可能不是更新版本） 1，缺失 0",
		},
		{
			name:     "verify=size + refresh=update",
			taskJSON: `{"verify":"size","refresh":"update"}`,
			items:    []downloadItem{diff, bigger, same, missing},
			want:     []string{"diff.mkv", "missing.mkv"},
			wantLine: "已存在（同名同大小） 1，大小不符，将重下 1，本地更大，保留（云端可能不是更新版本） 1，缺失 1",
		},
		{
			name:     "未知取值退回默认，不误重下",
			taskJSON: `{"verify":"sha256","refresh":"always"}`,
			items:    []downloadItem{diff, bigger},
			want:     nil,
			wantLine: "已存在 2，缺失 0",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task := taskFrom(t, c.taskJSON)
			compareSize := task.ComparesSize()
			kept, verdicts := filterLocalCopies(root, c.items, compareSize, false)
			var got []string
			for _, item := range kept {
				got = append(got, item.RelPath)
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("kept = %v, want %v", got, c.want)
			}
			if line := verdicts.line(compareSize); line != c.wantLine {
				t.Fatalf("verdict line = %q, want %q", line, c.wantLine)
			}
		})
	}

	// The per-task overwrite switch keeps re-downloading everything, including a
	// larger local file: that is the documented escape hatch for a user who
	// wants the cloud copy to win.
	task := taskFrom(t, `{"verify":"size"}`)
	kept, verdicts := filterLocalCopies(root, []downloadItem{diff, bigger, same, missing}, task.ComparesSize(), true)
	if len(kept) != 4 || verdicts.Same != 1 || verdicts.Differs != 1 || verdicts.Larger != 1 || verdicts.Missing != 1 {
		t.Fatalf("overwrite kept = %v, verdicts = %+v", kept, verdicts)
	}
}

// consistencyServer builds a console whose cloud client serves a source
// directory with the four fixture files. extraTaskFields is appended to the
// task object, e.g. `,"verify":"size"`. When gate is non-nil the file endpoint
// blocks until it is closed, which lets a test keep a batch unfinished.
func consistencyServer(t *testing.T, extraTaskFields string) (*Server, *httptest.Server, string) {
	return consistencyServerWithGate(t, extraTaskFields, nil)
}

func consistencyServerWithGate(t *testing.T, extraTaskFields string, gate <-chan struct{}) (*Server, *httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"same.mkv":   consistencySameBody,
		"diff.mkv":   consistencyDiffLocal,
		"bigger.mkv": consistencyBiggerLocal,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	contents := map[string]string{
		"fid-same":    consistencySameBody,
		"fid-diff":    consistencyDiffBody,
		"fid-bigger":  consistencyBiggerBody,
		"fid-missing": consistencyMissingBody,
	}
	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/file/info/path_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"data": []map[string]string{{"file_path": "/tv/源目录", "fid": "fid-src"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/1/clouddrive/file/sort":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"metadata": map[string]any{"_total": 4},
				"data": map[string]any{"list": []map[string]any{
					{"fid": "fid-same", "file_name": "same.mkv", "size": len(consistencySameBody)},
					{"fid": "fid-diff", "file_name": "diff.mkv", "size": len(consistencyDiffBody)},
					{"fid": "fid-bigger", "file_name": "bigger.mkv", "size": len(consistencyBiggerBody)},
					{"fid": "fid-missing", "file_name": "missing.mkv", "size": len(consistencyMissingBody)},
				}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/file/download":
			var request struct {
				Fids []string `json:"fids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			fid := ""
			if len(request.Fids) > 0 {
				fid = request.Fids[0]
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"data": []map[string]string{{"download_url": upstream.URL + "/files/" + fid}},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/files/"):
			if gate != nil {
				select {
				case <-gate:
				case <-time.After(5 * time.Second):
				}
			}
			fid := strings.TrimPrefix(r.URL.Path, "/files/")
			body, ok := contents[fid]
			if !ok {
				t.Errorf("unknown fid %q requested", fid)
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, body)
		default:
			t.Errorf("unexpected upstream call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	config := fmt.Sprintf(`{
	  "cookie": ["__pus=consistency"],
	  "webui": {"username": "admin", "password": "test-pass"},
	  "crontab": "",
	  "local_download": {"dir": %[1]q, "min_free_gb": 0},
	  "tasklist": [{
	    "taskname": "一致性",
	    "savepath": "/tv/源目录",
	    "download_only": true,
	    "runweek": [1, 2, 3, 4, 5, 6, 7],
	    "local_download": {"enable": true, "dir": %[1]q}%[2]s
	  }]
	}`, root, extraTaskFields)

	instance, ts := newTestServerWithConfig(t, config)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	originalValidator := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() {
		// A queue worker reads localRootValidator inside prepare(); draining the
		// queue before the global is restored keeps the test from writing a
		// variable that a live goroutine still reads (reported by -race).
		deadline := time.Now().Add(5 * time.Second)
		for !downloadsSettled(instance) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		localRootValidator = originalValidator
	})
	return instance, ts, root
}

// downloadsSettled reports whether no batch is still waiting or transferring.
func downloadsSettled(instance *Server) bool {
	for _, view := range instance.downloads.Snapshot() {
		switch view.Status {
		case "queued", "running", "paused":
			return false
		}
	}
	return true
}

// runFirstTask starts a run for task 0 and returns its finished log.
func runFirstTask(t *testing.T, instance *Server, ts *httptest.Server, client *http.Client, write bool) string {
	t.Helper()
	response, body := postJSON(t, client, ts.URL+"/api/run", map[string]any{"tasks": []int{0}, "write": write})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("run(write=%v) = %d: %s", write, response.StatusCode, body)
	}
	var payload struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	return strings.Join(waitRun(t, instance, payload.RunID), "\n")
}

// waitLocalFile waits for an asynchronous download to finish.
func waitLocalFile(t *testing.T, path string, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		content, err := os.ReadFile(path)
		if err == nil && string(content) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q (err %v), want %q", path, content, err, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestDryRunShowsVerdicts is the P0-4 acceptance for the planning log: a drill
// run must name every verdict, and a task with local download enabled must see
// the plan without touching the disk.
func TestDryRunShowsVerdicts(t *testing.T) {
	instance, ts, root := consistencyServer(t, `,"verify":"size"`)
	client := loginClient(t, ts.URL)

	log := runFirstTask(t, instance, ts, client, false)
	t.Logf("dry-run log:\n%s", log)
	for _, want := range []string{
		"已存在（同名同大小） 1",
		"大小不符，将重下 1",
		"本地更大，保留（云端可能不是更新版本） 1",
		"缺失 1",
		"（演练）计划下载 2 个文件",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("dry-run log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "已加入本地下载队列") {
		t.Fatalf("dry run must not enqueue downloads:\n%s", log)
	}
	// A drill run must not touch the disk either.
	if content, err := os.ReadFile(filepath.Join(root, "diff.mkv")); err != nil || string(content) != consistencyDiffLocal {
		t.Fatalf("dry run modified diff.mkv: %q (%v)", content, err)
	}
	if _, err := os.Stat(filepath.Join(root, "missing.mkv")); !os.IsNotExist(err) {
		t.Fatalf("dry run created missing.mkv: %v", err)
	}
}

// TestVerifySizeRedownloadsMismatchedFile runs the same task for real: the
// truncated local file is replaced, the up-to-date one and the user's larger
// replacement are left alone.
func TestVerifySizeRedownloadsMismatchedFile(t *testing.T) {
	instance, ts, root := consistencyServer(t, `,"verify":"size"`)
	client := loginClient(t, ts.URL)

	log := runFirstTask(t, instance, ts, client, true)
	t.Logf("real-run log:\n%s", log)
	if !strings.Contains(log, "已加入本地下载队列：2 个文件") {
		t.Fatalf("run log missing enqueue line:\n%s", log)
	}
	if !strings.Contains(log, "本地比对：") || !strings.Contains(log, "大小不符，将重下 1") {
		t.Fatalf("run log missing verdict line:\n%s", log)
	}

	waitLocalFile(t, filepath.Join(root, "diff.mkv"), consistencyDiffBody)
	waitLocalFile(t, filepath.Join(root, "missing.mkv"), consistencyMissingBody)
	// The already complete file is not fetched again, and no partial data of a
	// skipped transfer is left behind.
	if content, err := os.ReadFile(filepath.Join(root, "same.mkv")); err != nil || string(content) != consistencySameBody {
		t.Fatalf("same.mkv disturbed: %q (%v)", content, err)
	}
	// A larger local file is the user's own copy: it must survive the run.
	if content, err := os.ReadFile(filepath.Join(root, "bigger.mkv")); err != nil || string(content) != consistencyBiggerLocal {
		t.Fatalf("bigger.mkv overwritten by a smaller cloud copy: %q (%v)", content, err)
	}
	for _, name := range []string{"same.mkv.part", "missing.mkv.part", "diff.mkv.part", "bigger.mkv.part"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Fatalf("leftover partial file %s", name)
		}
	}
}

// TestDefaultTaskKeepsNameOnlySkip is the regression guard: without the new
// fields the task behaves exactly like before P0-4 and only fetches what is
// missing by name, even though the sizes differ.
func TestDefaultTaskKeepsNameOnlySkip(t *testing.T) {
	instance, ts, root := consistencyServer(t, "")
	client := loginClient(t, ts.URL)

	log := runFirstTask(t, instance, ts, client, true)
	if !strings.Contains(log, "已加入本地下载队列：1 个文件") {
		t.Fatalf("default task must queue only the missing file:\n%s", log)
	}
	if !strings.Contains(log, "本地比对：已存在 3，缺失 1") {
		t.Fatalf("default log must not claim a size comparison:\n%s", log)
	}

	waitLocalFile(t, filepath.Join(root, "missing.mkv"), consistencyMissingBody)
	if content, err := os.ReadFile(filepath.Join(root, "diff.mkv")); err != nil || string(content) != consistencyDiffLocal {
		t.Fatalf("default task must not replace diff.mkv: %q (%v)", content, err)
	}
}

// TestCollectLocalCopiesAppliesSizeVerify checks the repair walk directly: the
// whole cloud save path is compared, not just this run's transfers.
func TestCollectLocalCopiesAppliesSizeVerify(t *testing.T) {
	instance, _, root := consistencyServer(t, `,"verify":"size"`)
	// Reuse the fixture's fake upstream through the server's own factory.
	client := instance.newClient("__pus=consistency")

	logf := func(string, ...any) {}
	sizeTask := &quark.Task{TaskName: "一致性", SavePath: "/tv/源目录", DownloadOnly: true, Verify: quark.VerifySize}
	items, verdicts := instance.collectLocalCopies(client, sizeTask, root, false, nil, logf)
	var got []string
	for _, item := range items {
		got = append(got, item.RelPath)
	}
	if strings.Join(got, ",") != "diff.mkv,missing.mkv" {
		t.Fatalf("verify=size items = %v", got)
	}
	if verdicts.Same != 1 || verdicts.Differs != 1 || verdicts.Larger != 1 || verdicts.Missing != 1 {
		t.Fatalf("verdicts = %+v", verdicts)
	}

	plain := &quark.Task{TaskName: "一致性", SavePath: "/tv/源目录", DownloadOnly: true}
	items, verdicts = instance.collectLocalCopies(client, plain, root, false, nil, logf)
	got = nil
	for _, item := range items {
		got = append(got, item.RelPath)
	}
	if strings.Join(got, ",") != "missing.mkv" {
		t.Fatalf("default items = %v", got)
	}
	if verdicts.Same != 3 || verdicts.Differs != 0 || verdicts.Larger != 0 || verdicts.Missing != 1 {
		t.Fatalf("default verdicts = %+v", verdicts)
	}
}

// TestEnqueueFlagsPerFileReplace pins the hand-off between the judgment above
// and the transfer: a size-checking batch must not be skipped again by name.
func TestEnqueueFlagsPerFileReplace(t *testing.T) {
	instance, _, root := consistencyServer(t, `,"verify":"size"`)
	client := instance.newClient("__pus=consistency")
	logf := func(string, ...any) {}
	finished := make(chan string, 2)
	onFinish := func(status string) { finished <- status }

	task := &quark.Task{
		TaskName:      "一致性",
		SavePath:      "/tv/源目录",
		DownloadOnly:  true,
		Verify:        quark.VerifySize,
		LocalDownload: &quark.TaskDownload{Enable: true, Dir: root},
	}
	snapshot := instance.store.Snapshot()
	queued, count := instance.enqueueTaskDownload(task, nil, snapshot, client, logf, onFinish)
	if !queued || count != 2 {
		t.Fatalf("enqueue = %v/%d, want true/2", queued, count)
	}

	// The queue worker reorders finished jobs, so look the batch up by root.
	findJob := func(root string) *downloadJob {
		for _, view := range instance.downloads.Snapshot() {
			if job := instance.downloads.get(view.ID); job != nil && job.Root == root {
				return job
			}
		}
		return nil
	}
	job := findJob(root)
	if job == nil {
		t.Fatal("verify=size job not found")
	}
	if job.Overwrite {
		t.Fatal("verify=size must not become a whole-batch overwrite")
	}
	replaced := 0
	job.mu.Lock()
	for _, item := range job.Items {
		if item.Replace {
			replaced++
		}
	}
	job.mu.Unlock()
	if replaced == 0 {
		t.Fatal("verify=size batch lost its per-file replace decision")
	}

	// The default task gets its own copy of the local state so the two jobs
	// never share a target path (the queue dedupes by path, and a same task +
	// root would be folded into the queued batch).
	otherRoot := t.TempDir()
	for _, name := range []string{"same.mkv", "diff.mkv", "bigger.mkv"} {
		content, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherRoot, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	defaultTask := &quark.Task{
		TaskName:      "一致性默认",
		SavePath:      "/tv/源目录",
		DownloadOnly:  true,
		LocalDownload: &quark.TaskDownload{Enable: true, Dir: otherRoot},
	}
	queued, count = instance.enqueueTaskDownload(defaultTask, nil, snapshot, client, logf, onFinish)
	if !queued || count != 1 {
		t.Fatalf("default enqueue = %v/%d, want true/1", queued, count)
	}
	job = findJob(otherRoot)
	if job == nil {
		t.Fatal("default job not found")
	}
	if job.Overwrite {
		t.Fatal("a default task must keep the old name-only skip in the transfer")
	}

	// Wait for both batches: the worker must be idle before the test ends.
	for i := 0; i < 2; i++ {
		select {
		case status := <-finished:
			if status != "done" {
				t.Fatalf("download batch status = %q, want done", status)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("download batch did not finish")
		}
	}
}

// TestEnqueueEmptyBatchReportsNothingNew covers the queue-level dedup from the
// run's point of view: nothing may be counted when every file already belongs
// to another unfinished batch.
func TestEnqueueEmptyBatchReportsNothingNew(t *testing.T) {
	gate := make(chan struct{})
	instance, _, root := consistencyServerWithGate(t, `,"verify":"size"`, gate)
	client := instance.newClient("__pus=consistency")
	finished := make(chan string, 1)
	snapshot := instance.store.Snapshot()

	// The first batch blocks inside the file endpoint, so it stays unfinished
	// while the second task is enqueued for the same root.
	first := &quark.Task{
		TaskName:      "批次甲",
		SavePath:      "/tv/源目录",
		DownloadOnly:  true,
		Verify:        quark.VerifySize,
		LocalDownload: &quark.TaskDownload{Enable: true, Dir: root},
	}
	if queued, count := instance.enqueueTaskDownload(first, nil, snapshot, client, func(string, ...any) {}, func(status string) { finished <- status }); !queued || count != 2 {
		t.Fatalf("first enqueue = %v/%d, want true/2", queued, count)
	}

	// Same root, same files, different task: everything is already owned.
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	second := &quark.Task{
		TaskName:      "批次乙",
		SavePath:      "/tv/源目录",
		DownloadOnly:  true,
		LocalDownload: &quark.TaskDownload{Enable: true, Dir: root},
	}
	queued, count := instance.enqueueTaskDownload(second, nil, snapshot, client, logf, nil)
	if queued || count != 0 {
		t.Fatalf("deduped enqueue = %v/%d, want false/0", queued, count)
	}
	log := strings.Join(lines, "\n")
	if !strings.Contains(log, "（本次没有新增：全部已在队列或被其它批次处理）") {
		t.Fatalf("run log missing the no-new-files line:\n%s", log)
	}

	close(gate)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("first batch did not finish")
	}
}

// TestEnqueuePartialDedupeCountsRealEntries covers the half-filtered batch: the
// run must report how many files really went into the queue, not how many it
// planned ("12 集只下 9 集" must add up in the run summary).
func TestEnqueuePartialDedupeCountsRealEntries(t *testing.T) {
	gate := make(chan struct{})
	instance, _, root := consistencyServerWithGate(t, `,"verify":"size"`, gate)
	client := instance.newClient("__pus=consistency")
	snapshot := instance.store.Snapshot()
	finished := make(chan string, 2)
	quiet := func(string, ...any) {}

	// The name-only batch owns just the missing file and blocks inside the file
	// endpoint, so it stays unfinished.
	blocking := &quark.Task{
		TaskName:      "批次甲",
		SavePath:      "/tv/源目录",
		DownloadOnly:  true,
		LocalDownload: &quark.TaskDownload{Enable: true, Dir: root},
	}
	if queued, count := instance.enqueueTaskDownload(blocking, nil, snapshot, client, quiet, func(status string) { finished <- status }); !queued || count != 1 {
		t.Fatalf("blocking enqueue = %v/%d, want true/1", queued, count)
	}

	// The second task wants two files, but one of them is already owned.
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	sizeTask := &quark.Task{
		TaskName:      "批次乙",
		SavePath:      "/tv/源目录",
		DownloadOnly:  true,
		Verify:        quark.VerifySize,
		LocalDownload: &quark.TaskDownload{Enable: true, Dir: root},
	}
	queued, count := instance.enqueueTaskDownload(sizeTask, nil, snapshot, client, logf, func(status string) { finished <- status })
	if !queued || count != 1 {
		t.Fatalf("partial enqueue = %v/%d, want true/1", queued, count)
	}
	log := strings.Join(lines, "\n")
	for _, want := range []string{
		"本地队列去重：1 个文件已在其它批次中，本次实际入队 1",
		"⬇ 已加入本地下载队列：1 个文件",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("run log missing %q:\n%s", want, log)
		}
	}

	close(gate)
	for i := 0; i < 2; i++ {
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Fatal("download batch did not finish")
		}
	}
}

// normalTaskServer serves a share whose four files map onto the four verdicts,
// so a drill run of an ordinary (share transfer) task can print its local plan.
func normalTaskServer(t *testing.T, root string) (*Server, *httptest.Server) {
	t.Helper()
	for name, content := range map[string]string{
		"S01E01.mkv": consistencySameBody,
		"S01E02.mkv": consistencyDiffLocal,
		"S01E03.mkv": consistencyBiggerLocal,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/share/sharepage/token"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"data": map[string]any{"stoken": "st", "title": "分享"},
			})
		case strings.HasSuffix(r.URL.Path, "/share/sharepage/detail"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"metadata": map[string]any{"_total": 4},
				"data": map[string]any{"list": []map[string]any{
					{"fid": "f1", "share_fid_token": "tk1", "file_name": "S01E01.mkv", "size": len(consistencySameBody)},
					{"fid": "f2", "share_fid_token": "tk2", "file_name": "S01E02.mkv", "size": len(consistencyDiffBody)},
					{"fid": "f3", "share_fid_token": "tk3", "file_name": "S01E03.mkv", "size": len(consistencyBiggerBody)},
					{"fid": "f4", "share_fid_token": "tk4", "file_name": "S01E04.mkv", "size": len(consistencyMissingBody)},
				}},
			})
		case strings.HasSuffix(r.URL.Path, "/file/info/path_list"):
			// The destination does not exist yet: the drill run plans it.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"data": []map[string]string{},
			})
		case strings.HasSuffix(r.URL.Path, "/file/sort"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"metadata": map[string]any{"_total": 0},
				"data":     map[string]any{"list": []any{}},
			})
		default:
			t.Errorf("unexpected upstream call %s %s", r.Method, r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 1, "message": "unexpected"})
		}
	}))
	t.Cleanup(upstream.Close)

	config := fmt.Sprintf(`{
	  "cookie": ["__pus=consistency"],
	  "webui": {"username": "admin", "password": "test-pass"},
	  "crontab": "",
	  "local_download": {"dir": %[1]q, "min_free_gb": 0},
	  "tasklist": [{
	    "taskname": "普通任务",
	    "shareurl": "https://pan.quark.cn/s/abc",
	    "savepath": "/tv/普通",
	    "pattern": ".*",
	    "runweek": [1, 2, 3, 4, 5, 6, 7],
	    "verify": "size",
	    "local_download": {"enable": true, "dir": %[1]q}
	  }]
	}`, root)

	instance, ts := newTestServerWithConfig(t, config)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	originalValidator := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for !downloadsSettled(instance) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		localRootValidator = originalValidator
	})
	return instance, ts
}

// TestDryRunOfShareTaskShowsLocalPlan covers the dry run of an ordinary task:
// the drill must show which transferred files would be re-downloaded and why,
// without enqueueing anything and without extra cloud listings.
func TestDryRunOfShareTaskShowsLocalPlan(t *testing.T) {
	root := t.TempDir()
	instance, ts := normalTaskServer(t, root)
	client := loginClient(t, ts.URL)

	log := runFirstTask(t, instance, ts, client, false)
	t.Logf("share-task dry-run log:\n%s", log)
	for _, want := range []string{
		"（演练）本地比对：已存在（同名同大小） 1，大小不符，将重下 1，本地更大，保留（云端可能不是更新版本） 1，缺失 1",
		"（演练）计划下载 2 个文件",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("dry-run log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "已加入本地下载队列") {
		t.Fatalf("dry run must not enqueue downloads:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(root, "S01E04.mkv")); !os.IsNotExist(err) {
		t.Fatalf("dry run created S01E04.mkv: %v", err)
	}
}
