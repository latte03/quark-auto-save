package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"qas-poc/quark"
	"qas-poc/source"
)

func TestWatchRunPreviewThenFormalOnlySavesMissingEpisode(t *testing.T) {
	originalCloudLimits := cloudWatchLimits
	defer func() { cloudWatchLimits = originalCloudLimits }()
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"merged_by_type":{"quark":[
			{"url":"https://pan.quark.cn/s/watch","note":"天赋 2026 更新至01集 1080P","datetime":"2026-12-31T10:00:00Z","source":"test"}
		]}}}`))
	}))
	defer search.Close()

	var mu sync.Mutex
	saves, renames := 0, 0
	saved, renamed := false, false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"s1","title":"天赋"}}`))
		case "/1/clouddrive/share/sharepage/detail":
			_, _ = w.Write([]byte(`{"code":0,"metadata":{"_total":1},"data":{"list":[
				{"fid":"fid-1","share_fid_token":"tok-1","file_name":"01.mp4","size":31457280}
			]}}`))
		case "/1/clouddrive/file/info/path_list":
			var body struct {
				Paths []string `json:"file_path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			var data []map[string]string
			for _, path := range body.Paths {
				switch path {
				case "/tv":
					data = append(data, map[string]string{"file_path": path, "fid": "target-root"})
				case "/tv/01.mp4":
					if saved {
						data = append(data, map[string]string{"file_path": path, "fid": "new-fid"})
					}
				case "/tv/天赋 (2026) S01E01.mp4":
					if renamed {
						data = append(data, map[string]string{"file_path": path, "fid": "new-fid"})
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
		case "/1/clouddrive/file/sort":
			list := []map[string]any{}
			mu.Lock()
			if renamed {
				list = append(list, map[string]any{
					"fid": "new-fid", "file_name": "天赋 (2026) S01E01.mp4", "size": 31457280,
				})
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "metadata": map[string]any{"_total": len(list)},
				"data": map[string]any{"list": list},
			})
		case "/1/clouddrive/share/sharepage/save":
			mu.Lock()
			saves++
			saved = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-1"}}`))
		case "/1/clouddrive/task":
			_, _ = w.Write([]byte(`{"code":0,"data":{"status":2,"save_as":{"save_as_top_fids":["new-fid"]}}}`))
		case "/1/clouddrive/file/rename":
			mu.Lock()
			renames++
			renamed = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	instance, done := newTestServerWithConfig(t, searchConfigWithPanSou(search.URL))
	defer done.Close()
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	task := &quark.Task{
		TaskName: "天赋", SavePath: "/tv",
		Watch: &quark.WatchSpec{Title: "天赋", Year: "2026", MaxCandidates: 1},
	}
	if err := instance.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		return append(tasks, task), nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded := instance.store.Tasks()[0]
	if len(loaded.ID) != 32 {
		t.Fatalf("watch id = %q", loaded.ID)
	}
	client := instance.newClient("")
	var logs strings.Builder
	logf := func(format string, args ...any) {
		fmt.Fprintf(&logs, format+"\n", args...)
	}

	preview := instance.executeWatchTask(nil, loaded, 0, instance.store.Snapshot(), client, false, logf, nil)
	if preview.Failed || preview.Planned != 1 || saves != 0 || renames != 0 {
		t.Fatalf("preview=%+v saves=%d renames=%d logs=%s", preview, saves, renames, logs.String())
	}
	if state := instance.watchState.Summary(loaded.ID); state.Status != "preview" || len(state.Planned) != 1 {
		t.Fatalf("preview state = %+v", state)
	}

	cloudWatchLimits.Pages = 0
	blocked := instance.executeWatchTask(nil, loaded, 0, instance.store.Snapshot(), client, true, logf, nil)
	if !blocked.Failed || saves != 0 || renames != 0 {
		t.Fatalf("truncated formal=%+v saves=%d renames=%d logs=%s", blocked, saves, renames, logs.String())
	}
	if state := instance.watchState.Summary(loaded.ID); state.Status != "failed" {
		t.Fatalf("truncated formal state = %+v", state)
	}
	cloudWatchLimits = originalCloudLimits

	formal := instance.executeWatchTask(nil, loaded, 0, instance.store.Snapshot(), client, true, logf, nil)
	if formal.Failed || formal.Saved != 1 || saves != 1 || renames != 1 {
		t.Fatalf("formal=%+v saves=%d renames=%d logs=%s", formal, saves, renames, logs.String())
	}
	if state := instance.watchState.Summary(loaded.ID); state.Status != "ok" {
		t.Fatalf("formal state = %+v", state)
	}

	again := instance.executeWatchTask(nil, loaded, 0, instance.store.Snapshot(), client, false, logf, nil)
	if again.Failed || again.Planned != 0 || saves != 1 {
		t.Fatalf("second preview=%+v saves=%d logs=%s", again, saves, logs.String())
	}
}

func TestWatchFormalRunLearnsAliasFromExistingDateAndSelectedCandidate(t *testing.T) {
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"merged_by_type":{"quark":[
			{"url":"https://pan.quark.cn/s/watch-alias","note":"天赋 2026 更新至02集","datetime":"2026-12-31T10:00:00Z","source":"test"}
		]}}}`))
	}))
	defer search.Close()

	var saved, renamed bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"s1","title":"天赋"}}`))
		case "/1/clouddrive/share/sharepage/detail":
			_, _ = w.Write([]byte(`{"code":0,"metadata":{"_total":2},"data":{"list":[
				{"fid":"fid-1","share_fid_token":"tok-1","file_name":"01.mp4","size":31457280},
				{"fid":"fid-2","share_fid_token":"tok-2","file_name":"02.mp4","size":31457280}
			]}}`))
		case "/1/clouddrive/file/info/path_list":
			var body struct {
				Paths []string `json:"file_path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			data := []map[string]string{}
			for _, path := range body.Paths {
				switch {
				case path == "/tv":
					data = append(data, map[string]string{"file_path": path, "fid": "target-root"})
				case path == "/tv/02.mp4" && saved:
					data = append(data, map[string]string{"file_path": path, "fid": "new-fid"})
				case path == "/tv/天赋 (2026) S01E02.mp4" && renamed:
					data = append(data, map[string]string{"file_path": path, "fid": "new-fid"})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
		case "/1/clouddrive/file/sort":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "metadata": map[string]any{"_total": 1},
				"data": map[string]any{"list": []map[string]any{{
					"fid": "date-fid", "file_name": "2026.12.26.mp4", "size": 31457280,
				}}},
			})
		case "/1/clouddrive/share/sharepage/save":
			saved = true
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-1"}}`))
		case "/1/clouddrive/task":
			_, _ = w.Write([]byte(`{"code":0,"data":{"status":2,"save_as":{"save_as_top_fids":["new-fid"]}}}`))
		case "/1/clouddrive/file/rename":
			renamed = true
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	instance, done := newTestServerWithConfig(t, searchConfigWithPanSou(search.URL))
	defer done.Close()
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	task := &quark.Task{
		TaskName: "天赋", SavePath: "/tv",
		Watch: &quark.WatchSpec{
			Title: "天赋", Year: "2026", Pubdate: "20261226",
			CadenceDays: 1, MaxCandidates: 1,
		},
	}
	if err := instance.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		return append(tasks, task), nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded := instance.store.Tasks()[0]
	client := instance.newClient("")
	result := instance.executeWatchTask(
		nil, loaded, 0, instance.store.Snapshot(), client, true,
		func(string, ...any) {}, nil,
	)
	if result.Failed || result.Saved != 1 || !saved || !renamed {
		t.Fatalf("result=%+v saved=%v renamed=%v", result, saved, renamed)
	}
	identity := loaded.Watch.EffectiveIdentity(loaded.TaskName)
	aliases, mode := instance.watchState.Alignment(loaded.ID, identity)
	if aliases["D20261226"] != "S01E01" || mode != "episode" {
		t.Fatalf("learned aliases=%v mode=%q", aliases, mode)
	}
}

func TestWatchRunFailureIsWrittenToTaskState(t *testing.T) {
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"merged_by_type":{"quark":[]}}}`))
	}))
	defer search.Close()
	instance, done := newTestServerWithConfig(t, searchConfigWithPanSou(search.URL))
	defer done.Close()
	task := &quark.Task{
		TaskName: "找不到", SavePath: "/tv",
		Watch: &quark.WatchSpec{Title: "找不到", Year: "2026"},
	}
	if err := instance.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		return append(tasks, task), nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded := instance.store.Tasks()[0]
	var logs strings.Builder
	result := instance.executeWatchTask(
		nil, loaded, 0, instance.store.Snapshot(), nil, false,
		func(format string, args ...any) { fmt.Fprintf(&logs, format+"\n", args...) }, nil,
	)
	if !result.Failed {
		t.Fatalf("result = %+v logs=%s", result, logs.String())
	}
	state := instance.watchState.Summary(loaded.ID)
	if state.Status != "failed" || len(state.Notes) == 0 {
		t.Fatalf("watch state = %+v", state)
	}
}

func TestWatchFailureUpdatesLastWithoutOverwritingStaleMappings(t *testing.T) {
	instance, done := newTestServer(t)
	defer done.Close()
	task := &quark.Task{
		TaskName: "外部改名前", SavePath: "/tv",
		Watch: &quark.WatchSpec{Title: "新片名", Year: "2026"},
	}
	if err := instance.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		return append(tasks, task), nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded := instance.store.Tasks()[0]
	instance.watchState.SaveSuccess(
		loaded.ID, "sha256:stale", watchSummary{Status: "ok"},
		map[string]string{"D20261225": "S01E01"}, "episode",
	)
	result := instance.executeWatchTask(
		nil, loaded, 0, instance.store.Snapshot(), nil, false,
		func(string, ...any) {}, nil,
	)
	if !result.Failed {
		t.Fatalf("result = %+v", result)
	}
	state := instance.watchState.Summary(loaded.ID)
	if state.Status != "failed" {
		t.Fatalf("last status = %+v", state)
	}
	if got := instance.watchState.Identity(loaded.ID); got != "sha256:stale" {
		t.Fatalf("failure overwrote identity hash with %s", got)
	}
	aliases, _ := instance.watchState.Alignment(loaded.ID, "sha256:stale")
	if aliases["D20261225"] != "S01E01" {
		t.Fatalf("failure overwrote stale mappings: %v", aliases)
	}
}

func TestWatchXiagebaPasswordPriorityAndDiskTypeMismatch(t *testing.T) {
	tests := []struct {
		name          string
		resolvedURL   string
		resolvedPass  string
		candidatePass string
		diskType      string
		wantPass      string
		wantError     bool
	}{
		{
			name: "payload password wins", resolvedURL: "https://pan.quark.cn/s/watch-a?pwd=url-pass",
			resolvedPass: "resolved-pass", candidatePass: "search-pass", diskType: "quark",
			wantPass: "resolved-pass",
		},
		{
			name: "search password beats URL fallback", resolvedURL: "https://pan.quark.cn/s/watch-b?pwd=url-pass",
			candidatePass: "search-pass", diskType: "quark", wantPass: "search-pass",
		},
		{
			name: "URL password is last fallback", resolvedURL: "https://pan.quark.cn/s/watch-c?pwd=url-pass",
			diskType: "quark", wantPass: "url-pass",
		},
		{
			name: "returned cloud type must match candidate", resolvedURL: "https://pan.quark.cn/s/watch-d",
			diskType: "xunlei", wantError: true,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			resultID := "watch-" + strings.ReplaceAll(testCase.name, " ", "-")
			resolver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"url": testCase.resolvedURL, "password": testCase.resolvedPass,
				})
			}))
			defer resolver.Close()

			var tokenCalls int
			passcode := ""
			quarkUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/1/clouddrive/share/sharepage/token":
					tokenCalls++
					var body struct {
						Passcode string `json:"passcode"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					passcode = body.Passcode
					_, _ = w.Write([]byte(`{"code":0,"data":{"stoken":"token","title":"天赋"}}`))
				case "/1/clouddrive/share/sharepage/detail":
					_, _ = w.Write([]byte(`{"code":0,"metadata":{"_total":1},"data":{"list":[
						{"fid":"fid-1","share_fid_token":"tok-1","file_name":"01.mp4","size":31457280}
					]}}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer quarkUpstream.Close()

			instance, api := newTestServerWithConfig(t, xiagebaTestConfig(resolver.URL, true))
			defer api.Close()
			client := quark.New("")
			client.SetBaseURL(quarkUpstream.URL, quarkUpstream.URL)
			candidate, err := instance.scanWatchCandidate(
				func(string, ...any) {},
				client,
				source.Result{
					Source: "xiageba", ResultID: resultID, TaskName: "天赋 2026",
					DiskType: testCase.diskType, Password: testCase.candidatePass,
					ResolveRequired: true,
				},
			)
			if (err != nil) != testCase.wantError {
				t.Fatalf("error = %v, wantError=%v", err, testCase.wantError)
			}
			if testCase.wantError {
				if tokenCalls != 0 {
					t.Fatalf("GetStoken called %d times after cloud type mismatch", tokenCalls)
				}
				return
			}
			if tokenCalls != 1 || passcode != testCase.wantPass {
				t.Fatalf("token calls=%d passcode=%q, want %q", tokenCalls, passcode, testCase.wantPass)
			}
			if candidate.Password != testCase.wantPass || candidate.DiskType != "quark" {
				t.Fatalf("candidate = %+v", candidate)
			}
		})
	}
}
