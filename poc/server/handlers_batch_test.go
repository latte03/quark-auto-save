package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qas-poc/quark"
)

// ---------- batch file operations (P1-2) ----------

type batchAPIRecorder struct {
	deleted    []string
	renamed    map[string]string
	mkdirs     []string
	moveList   []string
	moveTo     string
	copyList   []string
	copyTo     string
	failWrite  bool
	failLookup bool
}

// newBatchTestServer stubs the cloud drive the same way newFileTestServer does
// (path_list for directories, file/sort for lookups) and adds the move/copy
// endpoints the batch handler needs.
func newBatchTestServer(t *testing.T) (*Server, *httptest.Server, *batchAPIRecorder) {
	t.Helper()
	recorder := &batchAPIRecorder{renamed: map[string]string{}}
	dirs := map[string]string{
		"/":         "0",
		"/video":    "fid-video",
		"/video/剧集": "fid-video-剧集",
	}
	entries := map[string][]map[string]any{
		"0": {{"fid": "fid-video", "file_name": "video", "dir": true}},
		"fid-video": {
			{"fid": "fid-video/a.mp4", "file_name": "a.mp4", "size": 12},
			{"fid": "fid-video-剧集", "file_name": "剧集", "dir": true},
		},
		"fid-video-剧集": {
			{"fid": "fid-video-剧集/b.mkv", "file_name": "b.mkv", "size": 34},
		},
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		fileList := func() []string {
			raw, _ := body["filelist"].([]any)
			out := make([]string, 0, len(raw))
			for _, item := range raw {
				out = append(out, item.(string))
			}
			return out
		}
		fail := func() bool {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 1, "message": "云端拒绝"})
			return true
		}
		switch r.URL.Path {
		case "/1/clouddrive/file/info/path_list":
			if recorder.failLookup {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 1, "message": "查询失败"})
				return
			}
			paths, _ := body["file_path"].([]any)
			items := make([]map[string]string, 0, len(paths))
			for _, item := range paths {
				path, _ := item.(string)
				if fid, ok := dirs[path]; ok && path != "/" {
					items = append(items, map[string]string{"file_path": path, "fid": fid})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": items})
		case "/1/clouddrive/file/sort":
			list := entries[r.URL.Query().Get("pdir_fid")]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   200,
				"code":     0,
				"metadata": map[string]any{"_total": len(list)},
				"data":     map[string]any{"list": list},
			})
		case "/1/clouddrive/file/delete":
			if recorder.failWrite {
				fail()
				return
			}
			recorder.deleted = append(recorder.deleted, fileList()...)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{"task_id": "del-1"}})
		case "/1/clouddrive/file/rename":
			if recorder.failWrite {
				fail()
				return
			}
			recorder.renamed[body["fid"].(string)] = body["file_name"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{}})
		case "/1/clouddrive/file":
			if recorder.failWrite {
				fail()
				return
			}
			path, _ := body["dir_path"].(string)
			fid := "fid-dir" + strings.ReplaceAll(path, "/", "-")
			recorder.mkdirs = append(recorder.mkdirs, path)
			dirs[path] = fid
			entries[fid] = []map[string]any{}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{"fid": fid}})
		case "/1/clouddrive/file/move":
			if recorder.failWrite {
				fail()
				return
			}
			recorder.moveList = append(recorder.moveList, fileList()...)
			recorder.moveTo = body["to_pdir_fid"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{}})
		case "/1/clouddrive/file/copy":
			if recorder.failWrite {
				fail()
				return
			}
			recorder.copyList = append(recorder.copyList, fileList()...)
			recorder.copyTo = body["to_pdir_fid"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{}})
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 1, "message": "unexpected"})
		}
	}))
	t.Cleanup(upstream.Close)

	instance, ts := newTestServer(t)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	return instance, ts, recorder
}

type batchPayload struct {
	Success bool `json:"success"`
	Data    struct {
		Op        string `json:"op"`
		Total     int    `json:"total"`
		Succeeded int    `json:"succeeded"`
		Failed    int    `json:"failed"`
		Results   []struct {
			Index   int    `json:"index"`
			Path    string `json:"path"`
			FID     string `json:"fid"`
			Name    string `json:"name"`
			Skipped bool   `json:"skipped"`
			OK      bool   `json:"ok"`
			TaskID  string `json:"task_id"`
			Error   string `json:"error"`
		} `json:"results"`
	} `json:"data"`
}

func decodeBatchPayload(t *testing.T, body []byte) batchPayload {
	t.Helper()
	var payload batchPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestBatchDeleteReturnsPerItemResults(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":      "delete",
		"confirm": true,
		"items": []map[string]any{
			{"path": "/video/a.mp4"},
			{"path": "/video/missing.mp4"},
		},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch delete = %d: %s", response.StatusCode, body)
	}
	payload := decodeBatchPayload(t, body)
	data := payload.Data
	if !payload.Success || data.Total != 2 || data.Succeeded != 1 || data.Failed != 1 {
		t.Fatalf("summary = %+v", data)
	}
	if !data.Results[0].OK || data.Results[0].FID != "fid-video/a.mp4" || data.Results[0].TaskID != "del-1" {
		t.Fatalf("first result = %+v", data.Results[0])
	}
	if data.Results[1].OK || data.Results[1].Error == "" {
		t.Fatalf("second result = %+v", data.Results[1])
	}
	// Only the resolvable file is sent upstream; the batch is not rolled back.
	if len(recorder.deleted) != 1 || recorder.deleted[0] != "fid-video/a.mp4" {
		t.Fatalf("deleted = %v", recorder.deleted)
	}
}

func TestBatchDeleteRequiresConfirmAndValidItems(t *testing.T) {
	_, ts, _ := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":    "delete",
		"items": []map[string]any{{"path": "/video/a.mp4"}},
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete without confirm = %d: %s", response.StatusCode, body)
	}

	response, body = postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{"op": "delete", "items": []any{}})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty items = %d: %s", response.StatusCode, body)
	}

	response, body = postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{"op": "chmod", "items": []map[string]any{{"path": "/video/a.mp4"}}})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown op = %d: %s", response.StatusCode, body)
	}
}

func TestBatchDeleteUpstreamFailureMarksItems(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	recorder.failWrite = true
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   []map[string]any{{"path": "/video/a.mp4"}, {"path": "/video/剧集/b.mkv"}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch delete = %d: %s", response.StatusCode, body)
	}
	payload := decodeBatchPayload(t, body)
	if payload.Data.Succeeded != 0 || payload.Data.Failed != 2 {
		t.Fatalf("summary = %+v", payload.Data)
	}
	for _, result := range payload.Data.Results {
		if result.OK || result.Error != "云端拒绝" {
			t.Fatalf("result = %+v", result)
		}
	}
}

func TestBatchRenameUsesPerItemNames(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op": "rename",
		"items": []map[string]any{
			{"path": "/video/a.mp4", "name": "第一集.mp4"},
			{"path": "/video/剧集/b.mkv", "name": "第二集.mkv"},
			{"path": "/video/a.mp4", "name": `a\b.mp4`},
		},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch rename = %d: %s", response.StatusCode, body)
	}
	payload := decodeBatchPayload(t, body)
	data := payload.Data
	if data.Succeeded != 2 || data.Failed != 1 {
		t.Fatalf("summary = %+v", data)
	}
	if recorder.renamed["fid-video/a.mp4"] != "第一集.mp4" || recorder.renamed["fid-video-剧集/b.mkv"] != "第二集.mkv" {
		t.Fatalf("renamed = %v", recorder.renamed)
	}
	if data.Results[2].OK || data.Results[2].Error != "新名称不能包含反斜杠" {
		t.Fatalf("bad name result = %+v", data.Results[2])
	}
	if len(recorder.mkdirs) != 0 || len(recorder.moveList) != 0 {
		t.Fatalf("plain batch rename touched directories: mkdirs=%v moves=%v", recorder.mkdirs, recorder.moveList)
	}
}

// A per-item name with "/" is relative to that item's own directory: new
// directories are created per item, existing ones reused, then move + rename.
func TestBatchRenameIntoSubdirectories(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op": "rename",
		"items": []map[string]any{
			{"path": "/video/a.mp4", "name": "Season 01/E01.mp4"},
			{"path": "/video/剧集/b.mkv", "name": "Extras/S01E02.mkv"},
		},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch rename = %d: %s", response.StatusCode, body)
	}
	payload := decodeBatchPayload(t, body)
	data := payload.Data
	if data.Succeeded != 2 || data.Failed != 0 {
		t.Fatalf("summary = %+v", data)
	}
	wantMkdirs := []string{"/video/Season 01", "/video/剧集/Extras"}
	if len(recorder.mkdirs) != 2 || recorder.mkdirs[0] != wantMkdirs[0] || recorder.mkdirs[1] != wantMkdirs[1] {
		t.Fatalf("mkdirs = %v, want %v", recorder.mkdirs, wantMkdirs)
	}
	if recorder.renamed["fid-video/a.mp4"] != "E01.mp4" || recorder.renamed["fid-video-剧集/b.mkv"] != "S01E02.mkv" {
		t.Fatalf("renamed = %v", recorder.renamed)
	}
	if len(recorder.moveList) != 2 {
		t.Fatalf("moves = %v", recorder.moveList)
	}
	if data.Results[0].Name != "E01.mp4" || data.Results[0].Skipped {
		t.Fatalf("first result = %+v", data.Results[0])
	}
}

// A same-named file already in the target directory makes that item a skip:
// ok=true, skipped=true, nothing moved or renamed.
func TestBatchRenameIntoSubdirectorySkipsExisting(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":    "rename",
		"items": []map[string]any{{"path": "/video/a.mp4", "name": "剧集/b.mkv"}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch rename = %d: %s", response.StatusCode, body)
	}
	payload := decodeBatchPayload(t, body)
	result := payload.Data.Results[0]
	if !result.OK || !result.Skipped {
		t.Fatalf("result = %+v", result)
	}
	if result.Name != "a.mp4" {
		t.Fatalf("skipped item name = %q, want unchanged a.mp4", result.Name)
	}
	if len(recorder.moveList) != 0 || recorder.renamed["fid-video/a.mp4"] != "" {
		t.Fatalf("skipped item wrote: moves=%v renamed=%v", recorder.moveList, recorder.renamed)
	}
}

func TestBatchRenameAcceptsSharedName(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":    "rename",
		"name":  "重命名.mp4",
		"items": []map[string]any{{"path": "/video/a.mp4"}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch rename = %d: %s", response.StatusCode, body)
	}
	if recorder.renamed["fid-video/a.mp4"] != "重命名.mp4" {
		t.Fatalf("renamed = %v", recorder.renamed)
	}
}

func TestBatchMoveAndCopyTargetsDirectory(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":         "move",
		"target_dir": "/video/剧集",
		"items":      []map[string]any{{"path": "/video/a.mp4"}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch move = %d: %s", response.StatusCode, body)
	}
	if recorder.moveTo != "fid-video-剧集" || len(recorder.moveList) != 1 || recorder.moveList[0] != "fid-video/a.mp4" {
		t.Fatalf("move = %q %v", recorder.moveTo, recorder.moveList)
	}

	response, body = postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":         "copy",
		"target_dir": "/",
		"items":      []map[string]any{{"fid": "fid-video/a.mp4"}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch copy = %d: %s", response.StatusCode, body)
	}
	if recorder.copyTo != "0" || len(recorder.copyList) != 1 || recorder.copyList[0] != "fid-video/a.mp4" {
		t.Fatalf("copy = %q %v", recorder.copyTo, recorder.copyList)
	}
}

func TestBatchMoveRejectsBadTarget(t *testing.T) {
	_, ts, _ := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":         "move",
		"target_dir": "/nope",
		"items":      []map[string]any{{"path": "/video/a.mp4"}},
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing target = %d: %s", response.StatusCode, body)
	}

	response, body = postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":         "move",
		"target_dir": "/video",
		"target_fid": "fid-video-剧集",
		"items":      []map[string]any{{"path": "/video/a.mp4"}},
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("conflicting target = %d: %s", response.StatusCode, body)
	}
}

func TestBatchMoveWithoutTargetIsRejected(t *testing.T) {
	_, ts, _ := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":    "move",
		"items": []map[string]any{{"path": "/video/a.mp4"}},
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("move without target = %d: %s", response.StatusCode, body)
	}
}

func TestBatchMoveTargetLookupFailureIsBadGateway(t *testing.T) {
	_, ts, recorder := newBatchTestServer(t)
	recorder.failLookup = true
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":         "move",
		"target_dir": "/video/剧集",
		"items":      []map[string]any{{"fid": "fid-video/a.mp4"}},
	})
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("lookup failure = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "查询失败") {
		t.Fatalf("message = %s", body)
	}
}

func TestBatchBlockedWhileRunning(t *testing.T) {
	instance, ts, _ := newBatchTestServer(t)
	client := loginClient(t, ts.URL)

	started := make(chan struct{})
	release := make(chan struct{})
	run, err := instance.runs.Start("占位", true, func(*Run) error {
		close(started)
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   []map[string]any{{"path": "/video/a.mp4"}},
	})
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("batch while running = %d: %s", response.StatusCode, body)
	}
	close(release)
	waitRun(t, instance, run.ID)
}

// A batch is supposed to save round trips. Resolving every path independently
// would cost two upstream calls per item; one request must list a shared parent
// directory once.
func TestBatchResolvesParentDirectoryOncePerRequest(t *testing.T) {
	const parent = "/批"
	dirs := map[string]string{parent: "fid-batch"}
	entries := make([]map[string]any, 0, 50)
	items := make([]map[string]any, 0, 50)
	for index := 0; index < 50; index++ {
		name := fmt.Sprintf("e%02d.mkv", index+1)
		entries = append(entries, map[string]any{
			"fid":       "fid-batch/" + name,
			"file_name": name,
			"size":      int64(index + 1),
		})
		items = append(items, map[string]any{"path": parent + "/" + name})
	}

	pathCalls, listCalls := 0, 0
	var deleted []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/file/info/path_list":
			pathCalls++
			paths, _ := body["file_path"].([]any)
			list := make([]map[string]string, 0, len(paths))
			for _, item := range paths {
				path, _ := item.(string)
				if fid, ok := dirs[path]; ok {
					list = append(list, map[string]string{"file_path": path, "fid": fid})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": list})
		case "/1/clouddrive/file/sort":
			listCalls++
			list := []map[string]any{}
			if r.URL.Query().Get("pdir_fid") == "fid-batch" {
				list = entries
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   200,
				"code":     0,
				"metadata": map[string]any{"_total": len(list)},
				"data":     map[string]any{"list": list},
			})
		case "/1/clouddrive/file/delete":
			raw, _ := body["filelist"].([]any)
			for _, item := range raw {
				deleted = append(deleted, item.(string))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": map[string]any{"task_id": "del-batch"}})
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 1, "message": "unexpected"})
		}
	}))
	t.Cleanup(upstream.Close)

	instance, ts := newTestServer(t)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/files/batch", map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   items,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("batch delete = %d: %s", response.StatusCode, body)
	}
	payload := decodeBatchPayload(t, body)
	if payload.Data.Succeeded != 50 || payload.Data.Failed != 0 {
		t.Fatalf("summary = %+v", payload.Data)
	}
	if pathCalls != 1 || listCalls != 1 {
		t.Fatalf("path_list=%d 次、file/sort=%d 次，同父目录 50 项应各 1 次", pathCalls, listCalls)
	}
	if len(deleted) != 50 {
		t.Fatalf("deleted = %d, want 50", len(deleted))
	}
	for index, result := range payload.Data.Results {
		if !result.OK || result.FID != "fid-batch/"+fmt.Sprintf("e%02d.mkv", index+1) {
			t.Fatalf("result %d = %+v", index, result)
		}
	}
}
