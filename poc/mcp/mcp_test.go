package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type fakeAPI struct {
	mu            sync.Mutex
	runBodies     []map[string]any
	policyPatches []map[string]any
	backupRuns    int
	deletes       []map[string]any
	taskPosts     int
	patches       []map[string]any
	taskPuts      []fakePost
	tasks         []map[string]any
	// queue and cloud batch/exploration payloads, recorded to prove which path
	// and which query the tools actually hit.
	downloadQueries []string
	downloadOps     []string
	batchBodies     []map[string]any
	sharePosts      []fakePost
	archivePosts    []fakePost
	searchQueries   []url.Values
	resolveBodies   []map[string]any
	checkBodies     []map[string]any
	// checkStatus forces the "embedded pansou not ready" 503 the console
	// answers from /api/links/check; zero keeps the happy path.
	checkStatus  int
	checkMessage string
	// local batch / media index payloads and forced failures.
	localBatchBodies []map[string]any
	localStatus      int
	localMessage     string
	mediaQueries     []url.Values
	mediaStatus      int
	mediaMessage     string
}

type fakePost struct {
	path string
	body map[string]any
}

func (f *fakeAPI) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	write := func(w http.ResponseWriter, data any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}
	writeError := func(w http.ResponseWriter, status int, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": message})
	}
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			write(w, map[string]any{"task_count": 2, "banned_count": 0, "crontab": "0 8 * * *"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/tasks":
			tasks := f.tasks
			if tasks == nil {
				tasks = []map[string]any{
					{"index": 0, "taskname": "剧A", "shareurl": "https://pan.quark.cn/s/aaa", "savepath": "/tv/剧A"},
					{"index": 1, "taskname": "剧B", "shareurl": "https://pan.quark.cn/s/bbb", "savepath": "/tv/剧B"},
				}
			}
			write(w, map[string]any{"tasks": tasks})
		case r.Method == http.MethodGet && r.URL.Path == "/api/config":
			write(w, map[string]any{
				"cookie":    []string{"__pus=SECRET"},
				"api_token": "SECRETTOKEN",
				"crontab":   "0 8 * * *",
				"webui":     map[string]any{"username": "admin", "password": "pw"},
				"plugins": map[string]any{
					"alist": map[string]any{"url": "http://alist.local", "token": "alist-secret", "password": "pw2"},
				},
				"push_config": map[string]any{"CONSOLE": true, "TG_BOT_TOKEN": "tg-secret"},
				"magic_regex": map[string]any{"TV": map[string]any{"pattern": "x", "replace": "y"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/run":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.runBodies = append(f.runBodies, body)
			f.mu.Unlock()
			response := map[string]any{"success": true, "run_id": "run-1"}
			if ids, ok := body["task_ids"].([]any); ok && len(ids) > 0 {
				response["tasks"] = []map[string]any{{"index": 1, "id": ids[0], "taskname": "剧B"}}
			}
			_ = json.NewEncoder(w).Encode(response)
		case r.Method == http.MethodPost && r.URL.Path == "/api/sign":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "run_id": "sign-1"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/runs/run-1":
			write(w, map[string]any{"id": "run-1", "done": true, "saved_total": 3})
		case r.Method == http.MethodGet && r.URL.Path == "/api/runs/run-1/log":
			write(w, map[string]any{"run": map[string]any{"id": "run-1", "done": true}, "lines": []string{"第一行", "第二行"}, "done": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/files/delete":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.deletes = append(f.deletes, body)
			f.mu.Unlock()
			write(w, map[string]any{"fid": "f1", "task_id": "t1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks":
			f.mu.Lock()
			f.taskPosts++
			f.mu.Unlock()
			write(w, map[string]any{"tasks": []any{}})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/tasks/"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.taskPuts = append(f.taskPuts, fakePost{path: r.URL.Path, body: body})
			f.mu.Unlock()
			write(w, map[string]any{"tasks": []map[string]any{
				{"index": 0, "taskname": "剧A"},
			}})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/tasks/") && strings.HasSuffix(r.URL.Path, "/archive"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.archivePosts = append(f.archivePosts, fakePost{path: r.URL.Path, body: body})
			f.mu.Unlock()
			write(w, map[string]any{"tasks": []map[string]any{
				{"index": 0, "taskname": "剧A", "status": body["archived"].(bool)},
			}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/config":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.patches = append(f.patches, body)
			f.mu.Unlock()
			write(w, map[string]any{"cookie": []string{"__pus=SECRET"}, "api_token": "SECRETTOKEN", "crontab": body["crontab"]})
		case r.Method == http.MethodGet && r.URL.Path == "/api/backup":
			write(w, map[string]any{
				"internal_dir": "/secret/internal", "download_root": "/secret/root", "external_dir": "/secret/external",
				"external_available": true,
				"snapshots": []map[string]any{{
					"source": "internal", "name": "20261231-160000-000.json", "size": 123,
					"created_at": "2026-12-31T16:00:00Z", "redacted": false, "valid": true,
				}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/backup/run":
			f.mu.Lock()
			f.backupRuns++
			f.mu.Unlock()
			write(w, map[string]any{"snapshots": []map[string]any{}, "skipped": []any{}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/download/policy":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.policyPatches = append(f.policyPatches, body)
			f.mu.Unlock()
			write(w, map[string]any{
				"rate_limit_mibps": body["rate_limit_mibps"], "download_window": body["download_window"],
				"retries": body["retries"], "retry_interval_seconds": body["retry_interval_seconds"],
				"same_name": body["same_name"], "download_timezone": "Local (UTC+08:00)",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/downloads":
			f.mu.Lock()
			f.downloadQueries = append(f.downloadQueries, r.URL.RawQuery)
			f.mu.Unlock()
			view := map[string]any{
				"id": "dl-1", "task_name": "剧A", "status": "running",
				"total": 2, "done": 1, "eta_seconds": 42, "queue_pos": 1,
			}
			if detailRequested := r.URL.Query().Get("detail"); detailRequested == "1" {
				view["items"] = []map[string]any{
					{"rel": "a.mp4", "fid": "f1", "size": 100, "state": "done"},
					{"rel": "b.mp4", "fid": "f2", "size": 200, "state": "pending"},
				}
			}
			write(w, map[string]any{"jobs": []map[string]any{view}})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/downloads/"):
			action := strings.TrimPrefix(r.URL.Path, "/api/downloads/")
			f.mu.Lock()
			f.downloadOps = append(f.downloadOps, action)
			f.mu.Unlock()
			if action == "clear" {
				write(w, map[string]any{"removed": 2})
				return
			}
			// Unknown batch or a state that does not support the verb: the real
			// console answers 404 with this exact wording.
			if action != "dl-1/pause" && action != "dl-1/resume" && action != "dl-1/cancel" {
				writeError(w, http.StatusNotFound, "下载任务不存在或当前状态不支持该操作")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/files/batch":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.batchBodies = append(f.batchBodies, body)
			f.mu.Unlock()
			if body["op"] == "delete" && body["confirm"] != true {
				writeError(w, http.StatusBadRequest, "删除需要显式确认")
				return
			}
			write(w, map[string]any{
				"op": body["op"], "total": 1, "succeeded": 1, "failed": 0,
				"results": []map[string]any{{"index": 0, "path": "/a.mp4", "ok": true}},
			})
		case r.Method == http.MethodPost && (r.URL.Path == "/api/share/tree" || r.URL.Path == "/api/share/summary"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.sharePosts = append(f.sharePosts, fakePost{path: r.URL.Path, body: body})
			f.mu.Unlock()
			if body["pdir_fid"] != "" && body["startfid"] != "" && body["pdir_fid"] != body["startfid"] {
				writeError(w, http.StatusBadRequest, "pdir_fid 与 startfid 冲突，请只保留一个位置来源")
				return
			}
			if r.URL.Path == "/api/share/tree" {
				write(w, map[string]any{
					"title": "剧A", "fid": "d1", "depth": body["depth"], "nodes": 3, "truncated": false,
					"tree": map[string]any{"name": "剧A", "fid": "d1", "is_dir": true},
				})
				return
			}
			write(w, map[string]any{
				"title": "剧A", "file_count": 3, "episode_count": 2, "missing_episodes": []int{2},
				"size_distribution": map[string]any{"min": 100, "median": 150, "max": 200, "total": 300},
				"has_archive":       true, "truncated": false,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/search":
			f.mu.Lock()
			f.searchQueries = append(f.searchQueries, r.URL.Query())
			f.mu.Unlock()
			write(w, map[string]any{
				"keyword":          r.URL.Query().Get("keyword"),
				"results":          []map[string]any{{"title": "剧A 4K", "url": "https://pan.quark.cn/s/aaa", "source": "tg"}},
				"messages":         []string{},
				"filtered":         1,
				"verify_available": true,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/search/resolve":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.resolveBodies = append(f.resolveBodies, body)
			f.mu.Unlock()
			write(w, map[string]any{
				"source":     body["source"],
				"result_id":  body["result_id"],
				"disk_type":  body["disk_type"],
				"shareurl":   "https://pan.quark.cn/s/resolved",
				"password":   "abcd",
				"source_key": "xiageba",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/links/check":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.checkBodies = append(f.checkBodies, body)
			status, message := f.checkStatus, f.checkMessage
			f.mu.Unlock()
			if status != 0 {
				writeError(w, status, message)
				return
			}
			write(w, map[string]any{
				"results": []map[string]any{
					{"url": "https://pan.quark.cn/s/aaa", "state": "ok"},
					{"url": "https://pan.quark.cn/s/bad", "state": "bad"},
				},
				"summary": map[string]any{"ok": 1, "bad": 1, "locked": 0, "unsupported": 0, "uncertain": 0},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/pansou/health":
			write(w, map[string]any{
				"mode":          "embedded",
				"auth_disabled": true,
				"embedded": map[string]any{
					"ready": true, "plugins": 8, "proxy_source": "config",
					"outbound_concurrency": 8,
				},
				"remote": map[string]any{"reachable": false, "servers": []string{}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/local/batch":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.localBatchBodies = append(f.localBatchBodies, body)
			status, message := f.localStatus, f.localMessage
			f.mu.Unlock()
			if status != 0 {
				writeError(w, status, message)
				return
			}
			write(w, map[string]any{
				"op": body["op"], "total": 2, "succeeded": 1, "failed": 1, "hard": body["hard"],
				"results": []map[string]any{
					{"index": 0, "path": "/vol2/1000/a.mp4", "ok": true, "trashed_to": "/vol2/1000/.qas-trash/1700000000/a.mp4"},
					{"index": 1, "path": "/etc/passwd", "ok": false, "error": "路径不在允许的本地目录内：/etc/passwd"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/media/index":
			f.mu.Lock()
			f.mediaQueries = append(f.mediaQueries, r.URL.Query())
			status, message := f.mediaStatus, f.mediaMessage
			f.mu.Unlock()
			if status != 0 {
				writeError(w, status, message)
				return
			}
			write(w, map[string]any{
				"root": r.URL.Query().Get("path"), "total": 1, "below": 0,
				"entries": []map[string]any{{"path": "/vol2/1000/影视/01.mkv", "size": 1024, "bitrate": 800}},
				"summary": map[string]any{"count": 1, "min": 800, "median": 800, "max": 800, "below_count": 0},
			})
		default:
			t.Errorf("unexpected API call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}
}

func newTestServer(t *testing.T, readOnly bool) (*Server, *fakeAPI, *httptest.Server) {
	t.Helper()
	fake := &fakeAPI{}
	ts := httptest.NewServer(fake.handler(t))
	t.Cleanup(ts.Close)
	server := New(NewClient(ts.URL, "test-token"), Options{Version: "test", ReadOnly: readOnly})
	return server, fake, ts
}

func callTool(t *testing.T, server *Server, name string, args map[string]any) toolResult {
	t.Helper()
	params, err := json.Marshal(map[string]any{"name": name, "arguments": args})
	if err != nil {
		t.Fatal(err)
	}
	response := server.Handle(context.Background(), rpcRequest{
		ID: json.RawMessage(`1`), Method: "tools/call", Params: params,
	})
	if response.Error != nil {
		t.Fatalf("rpc error = %+v", response.Error)
	}
	result, ok := response.Result.(toolResult)
	if !ok {
		t.Fatalf("result type = %T", response.Result)
	}
	return result
}

func resultText(t *testing.T, result toolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("content = %#v", result.Content)
	}
	return result.Content[0].Text
}

func TestInitializeEchoesProtocol(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	response := server.Handle(context.Background(), rpcRequest{
		ID: json.RawMessage(`"init-1"`), Method: "initialize",
		Params: json.RawMessage(`{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"1"}}`),
	})
	if response.Error != nil {
		t.Fatal(response.Error)
	}
	result, _ := response.Result.(map[string]any)
	if result["protocolVersion"] != "2024-11-05" {
		t.Fatalf("protocolVersion = %v", result["protocolVersion"])
	}
	info, _ := result["serverInfo"].(map[string]any)
	if info["name"] != "qas" || info["version"] != "test" {
		t.Fatalf("serverInfo = %#v", info)
	}
	if string(response.ID) != `"init-1"` {
		t.Fatalf("id = %s", response.ID)
	}
}

func TestToolsListAndReadOnly(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	response := server.Handle(context.Background(), rpcRequest{ID: json.RawMessage(`1`), Method: "tools/list"})
	result, _ := response.Result.(map[string]any)
	tools, _ := result["tools"].([]map[string]any)
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool["name"].(string)] = true
	}
	for _, want := range []string{"get_status", "list_tasks", "run_tasks", "delete_file", "sign_in", "add_task", "archive_task"} {
		if !names[want] {
			t.Fatalf("missing tool %s", want)
		}
	}

	readOnlyServer, _, _ := newTestServer(t, true)
	response = readOnlyServer.Handle(context.Background(), rpcRequest{ID: json.RawMessage(`2`), Method: "tools/list"})
	result, _ = response.Result.(map[string]any)
	tools, _ = result["tools"].([]map[string]any)
	for _, tool := range tools {
		if name := tool["name"].(string); name == "run_tasks" || name == "delete_file" || name == "add_task" || name == "archive_task" {
			t.Fatalf("read-only list contains %s", name)
		}
	}
	blockedArchive := callTool(t, readOnlyServer, "archive_task", map[string]any{"index": 0})
	if !blockedArchive.IsError || !strings.Contains(resultText(t, blockedArchive), "只读") {
		t.Fatalf("read-only archive_task = %#v", blockedArchive)
	}
	blocked := callTool(t, readOnlyServer, "run_tasks", map[string]any{})
	if !blocked.IsError || !strings.Contains(resultText(t, blocked), "只读") {
		t.Fatalf("blocked = %#v", blocked)
	}
}

func TestGetStatusAndTaskLookup(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	status := resultText(t, callTool(t, server, "get_status", nil))
	if !strings.Contains(status, "task_count") {
		t.Fatalf("status = %s", status)
	}
	task := resultText(t, callTool(t, server, "get_task", map[string]any{"name": "剧B"}))
	if !strings.Contains(task, "剧B") {
		t.Fatalf("task = %s", task)
	}
	ambiguous := callTool(t, server, "get_task", map[string]any{"name": "剧"})
	if !ambiguous.IsError || !strings.Contains(resultText(t, ambiguous), "多个") {
		t.Fatalf("ambiguous = %#v", ambiguous)
	}
}

func TestGetConfigMasksSecrets(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	text := resultText(t, callTool(t, server, "get_config", nil))
	for _, secret := range []string{"__pus=SECRET", "SECRETTOKEN", "alist-secret", "pw2", "tg-secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("config leaked %q:\n%s", secret, text)
		}
	}
	for _, kept := range []string{"http://alist.local", "0 8 * * *", "CONSOLE"} {
		if !strings.Contains(text, kept) {
			t.Fatalf("config missing %q:\n%s", kept, text)
		}
	}
	if !strings.Contains(text, "***") {
		t.Fatalf("config has no mask:\n%s", text)
	}
	if strings.Contains(text, "cookie") || strings.Contains(text, "api_token") {
		t.Fatalf("config kept cookie/api_token:\n%s", text)
	}
}

func TestRunTasksRequiresConfirmForWrite(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	blocked := callTool(t, server, "run_tasks", map[string]any{"tasks": []any{0}, "write": true})
	if !blocked.IsError || !strings.Contains(resultText(t, blocked), "confirm") {
		t.Fatalf("blocked = %#v", blocked)
	}
	if len(fake.runBodies) != 0 {
		t.Fatalf("run was started without confirm: %#v", fake.runBodies)
	}

	dry := resultText(t, callTool(t, server, "run_tasks", map[string]any{"tasks": []any{0}}))
	if !strings.Contains(dry, "run-1") {
		t.Fatalf("dry run = %s", dry)
	}
	if fake.runBodies[0]["write"] != false {
		t.Fatalf("dry body = %#v", fake.runBodies[0])
	}

	confirmed := callTool(t, server, "run_tasks", map[string]any{
		"tasks": []any{1}, "write": true, "confirm": true, "wait_seconds": 1,
	})
	if confirmed.IsError {
		t.Fatal(resultText(t, confirmed))
	}
	if fake.runBodies[1]["write"] != true {
		t.Fatalf("confirmed body = %#v", fake.runBodies[1])
	}
	text := resultText(t, confirmed)
	if !strings.Contains(text, "第二行") || !strings.Contains(text, `"timeout": false`) {
		t.Fatalf("wait result = %s", text)
	}
}

func TestInlineTaskRun(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	result := callTool(t, server, "run_tasks", map[string]any{
		"task": map[string]any{"taskname": "临时", "shareurl": "https://pan.quark.cn/s/x", "savepath": "/x"},
	})
	if result.IsError {
		t.Fatal(resultText(t, result))
	}
	body := fake.runBodies[0]
	if body["write"] != false {
		t.Fatalf("body = %#v", body)
	}
	if _, ok := body["task"].(map[string]any); !ok {
		t.Fatalf("inline task missing: %#v", body)
	}
}

func TestDeleteFileRequiresConfirm(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	blocked := callTool(t, server, "delete_file", map[string]any{"path": "/a.mp4"})
	if !blocked.IsError {
		t.Fatal("delete without confirm should fail")
	}
	if len(fake.deletes) != 0 {
		t.Fatalf("delete sent without confirm")
	}
	ok := callTool(t, server, "delete_file", map[string]any{"path": "/a.mp4", "confirm": true})
	if ok.IsError {
		t.Fatal(resultText(t, ok))
	}
	if len(fake.deletes) != 1 || fake.deletes[0]["confirm"] != true {
		t.Fatalf("deletes = %#v", fake.deletes)
	}
}

func TestDeleteTaskRequiresConfirm(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	blocked := callTool(t, server, "delete_task", map[string]any{"index": 0})
	if !blocked.IsError {
		t.Fatal("delete task without confirm should fail")
	}
}

func TestArchiveTaskForwardsFlagAndDefaults(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	first := callTool(t, server, "archive_task", map[string]any{"index": 1})
	if first.IsError {
		t.Fatal(resultText(t, first))
	}
	second := callTool(t, server, "archive_task", map[string]any{"index": 1, "archived": false})
	if second.IsError {
		t.Fatal(resultText(t, second))
	}
	if len(fake.archivePosts) != 2 {
		t.Fatalf("archive posts = %#v", fake.archivePosts)
	}
	if fake.archivePosts[0].path != "/api/tasks/1/archive" || fake.archivePosts[0].body["archived"] != true {
		t.Fatalf("default archive = %#v", fake.archivePosts[0])
	}
	if fake.archivePosts[1].body["archived"] != false {
		t.Fatalf("undo archive = %#v", fake.archivePosts[1])
	}
	missing := callTool(t, server, "archive_task", map[string]any{})
	if !missing.IsError {
		t.Fatal("archive_task without index should fail")
	}
}

func TestSetCrontabSanitizesResult(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	result := callTool(t, server, "set_crontab", map[string]any{"crontab": "*/5 * * * *"})
	if result.IsError {
		t.Fatal(resultText(t, result))
	}
	if len(fake.patches) != 1 || fake.patches[0]["crontab"] != "*/5 * * * *" {
		t.Fatalf("patches = %#v", fake.patches)
	}
	text := resultText(t, result)
	if strings.Contains(text, "SECRET") {
		t.Fatalf("result leaked secrets: %s", text)
	}
}

func TestUpdateTaskMergesPartialAndNormalizesArrays(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	fake.tasks = []map[string]any{
		{
			"index":       0,
			"taskname":    "剧A",
			"shareurl":    "https://pan.quark.cn/s/aaa",
			"savepath":    "/tv/剧A",
			"addition":    map[string]any{"alist": map[string]any{"enable": true}},
			"custom_flag": "keep-me",
			"runweek":     []any{1, 2, 3},
			"runtime":     []any{"08:00"},
			"disabled":    false,
			"status":      "tracking",
			"next_run":    "明天 08:00",
			"next_run_at": "2026-12-30T08:00:00+08:00",
			"latest":      "—",
			"progress":    map[string]any{"saved": 0},
			"magic_name":  "$TV",
		},
		{
			"index":     1,
			"taskname":  "剧B",
			"shareurl":  "https://pan.quark.cn/s/bbb",
			"savepath":  "/tv/剧B",
			"runweek":   []any{4, 5},
			"runtime":   []any{"20:00"},
			"addition":  map[string]any{},
			"custom_id": "b",
		},
	}
	result := callTool(t, server, "update_task", map[string]any{
		"index": 1,
		"task": map[string]any{
			"runweek":  []any{"4", "6", "4"},
			"runtime":  "19:30, 21:00",
			"disabled": true,
		},
	})
	if result.IsError {
		t.Fatal(resultText(t, result))
	}
	if len(fake.taskPuts) != 1 {
		t.Fatalf("task puts = %d, want 1", len(fake.taskPuts))
	}
	put := fake.taskPuts[0]
	if put.path != "/api/tasks/1" {
		t.Fatalf("put path = %q", put.path)
	}
	task, _ := put.body["task"].(map[string]any)
	if task == nil {
		t.Fatalf("put body = %#v", put.body)
	}
	if task["taskname"] != "剧B" || task["shareurl"] != "https://pan.quark.cn/s/bbb" || task["savepath"] != "/tv/剧B" {
		t.Fatalf("omitted fields were reset: %#v", task)
	}
	if task["custom_id"] != "b" {
		t.Fatalf("unknown field was dropped: %#v", task)
	}
	if task["disabled"] != true {
		t.Fatalf("patched disabled = %v", task["disabled"])
	}
	if want := []any{float64(4), float64(6)}; !reflect.DeepEqual(task["runweek"], want) {
		t.Fatalf("runweek = %#v, want %#v", task["runweek"], want)
	}
	if want := []any{"19:30", "21:00"}; !reflect.DeepEqual(task["runtime"], want) {
		t.Fatalf("runtime = %#v, want %#v", task["runtime"], want)
	}
	for key := range derivedTaskKeys {
		if _, present := task[key]; present {
			t.Fatalf("derived field %q was sent back: %#v", key, task)
		}
	}
}

func TestNormalizeTaskFieldsAcceptsStringifiedArrays(t *testing.T) {
	cases := []struct {
		name    string
		task    map[string]any
		runweek []int
		runtime []string
	}{
		{
			name:    "string items",
			task:    map[string]any{"runweek": []any{"2", "4"}, "runtime": []any{"08:00", "\"20:00\""}},
			runweek: []int{2, 4},
			runtime: []string{"08:00", "20:00"},
		},
		{
			name:    "json array strings",
			task:    map[string]any{"runweek": "[1, 3, 5]", "runtime": "[\"08:00\", \"20:00\"]"},
			runweek: []int{1, 3, 5},
			runtime: []string{"08:00", "20:00"},
		},
		{
			name:    "comma strings",
			task:    map[string]any{"runweek": "1,3,3", "runtime": "08:00, 20:00"},
			runweek: []int{1, 3},
			runtime: []string{"08:00", "20:00"},
		},
		{
			name:    "empty clears",
			task:    map[string]any{"runweek": "", "runtime": []any{}},
			runweek: []int{},
			runtime: []string{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := normalizeTaskFields(c.task); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.task["runweek"], c.runweek) {
				t.Fatalf("runweek = %#v, want %#v", c.task["runweek"], c.runweek)
			}
			if !reflect.DeepEqual(c.task["runtime"], c.runtime) {
				t.Fatalf("runtime = %#v, want %#v", c.task["runtime"], c.runtime)
			}
		})
	}
	for _, invalid := range []any{[]any{"8"}, []any{"1.5"}, []any{"mon"}} {
		task := map[string]any{"runweek": invalid}
		if err := normalizeTaskFields(task); err == nil {
			t.Fatalf("runweek %#v should be rejected", invalid)
		}
	}
}

func TestTaskSchemaExposesRuntimeAndPersistedFields(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	catalog := toolCatalog(t, server)
	update := schemaOf(t, catalog, "update_task")
	taskProp := schemaProperty(t, update, "task")
	props, _ := taskProp["properties"].(map[string]any)
	for _, key := range []string{
		"runweek", "runtime", "magic_id", "mode", "verify", "refresh", "episodes",
		"resave", "priority", "local_download", "addition",
	} {
		if props[key] == nil {
			t.Fatalf("task schema missing %q", key)
		}
	}
	runtimeProp, _ := props["runtime"].(map[string]any)
	if runtimeProp["type"] != "array" {
		t.Fatalf("runtime schema = %#v", runtimeProp)
	}
	items, _ := runtimeProp["items"].(map[string]any)
	if items["type"] != "string" {
		t.Fatalf("runtime items schema = %#v", items)
	}
}

func TestUnknownTool(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	params := json.RawMessage(`{"name":"nope","arguments":{}}`)
	response := server.Handle(context.Background(), rpcRequest{ID: json.RawMessage(`1`), Method: "tools/call", Params: params})
	if response.Error == nil || response.Error.Code != -32602 {
		t.Fatalf("response = %#v", response)
	}
}

// ---------- HTTP transport ----------

func postMCP(t *testing.T, handler http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func decodeRPC(t *testing.T, recorder *httptest.ResponseRecorder) rpcResponse {
	t.Helper()
	var response rpcResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("response body = %s", recorder.Body.String())
	}
	return response
}

func TestHTTPInitializeAndToolsList(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	handler := server.HTTPHandler()

	recorder := postMCP(t, handler, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("initialize = %d: %s", recorder.Code, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("content type = %q", contentType)
	}
	response := decodeRPC(t, recorder)
	result, _ := response.Result.(map[string]any)
	if result == nil || result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize result = %#v", response.Result)
	}

	recorder = postMCP(t, handler, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("tools/list = %d", recorder.Code)
	}
	response = decodeRPC(t, recorder)
	result, _ = response.Result.(map[string]any)
	tools, _ := result["tools"].([]any)
	if len(tools) == 0 {
		t.Fatalf("tools empty")
	}
}

func TestTaskSchemaExposesWatchAndEnums(t *testing.T) {
	schema := taskSchema("test")
	properties, _ := schema["properties"].(map[string]any)
	id, _ := properties["id"].(map[string]any)
	if id == nil || id["readOnly"] != true {
		t.Fatalf("id schema = %#v", id)
	}
	watch, _ := properties["watch"].(map[string]any)
	watchProperties, _ := watch["properties"].(map[string]any)
	if watch == nil || watchProperties == nil {
		t.Fatalf("watch schema = %#v", watch)
	}
	for _, field := range []string{
		"kind", "title", "year", "season", "keywords", "aliases", "include_words",
		"exclude_words", "quality_pref", "expected_episodes", "duration_minutes",
		"pubdate", "cadence_days", "skip_units", "max_candidates", "max_saves", "auto_save",
	} {
		if _, exists := watchProperties[field]; !exists {
			t.Fatalf("watch schema is missing %q", field)
		}
	}
	kind, _ := watchProperties["kind"].(map[string]any)
	if values, _ := kind["enum"].([]string); !reflect.DeepEqual(values, []string{"tv", "movie", "anime"}) {
		t.Fatalf("kind enum = %#v", kind["enum"])
	}
	quality, _ := watchProperties["quality_pref"].(map[string]any)
	if values, _ := quality["enum"].([]string); !reflect.DeepEqual(values, []string{"auto", "4k", "1080p"}) {
		t.Fatalf("quality enum = %#v", quality["enum"])
	}
}

func TestMergeTaskPatchPreservesIDAndStripsDerivedWatchState(t *testing.T) {
	current := map[string]any{
		"id":          "0123456789abcdef0123456789abcdef",
		"taskname":    "天赋",
		"watch":       map[string]any{"title": "天赋"},
		"watch_state": map[string]any{"status": "ok"},
	}
	patch := map[string]any{
		"id":          "ffffffffffffffffffffffffffffffff",
		"watch":       map[string]any{"title": "天赋", "season": 2},
		"watch_state": map[string]any{"status": "failed"},
	}
	merged := mergeTaskPatch(current, patch)
	if merged["id"] != current["id"] {
		t.Fatalf("stable id was overwritten: %#v", merged["id"])
	}
	if _, exists := merged["watch_state"]; exists {
		t.Fatalf("derived watch_state was sent back: %#v", merged)
	}
	if watch, _ := merged["watch"].(map[string]any); watch["season"] != 2 {
		t.Fatalf("watch patch was not preserved: %#v", merged["watch"])
	}

	withoutID := mergeTaskPatch(
		map[string]any{"taskname": "经典任务"},
		map[string]any{"id": strings.Repeat("a", 32), "taskname": "经典任务改名"},
	)
	if _, exists := withoutID["id"]; exists {
		t.Fatalf("update introduced an id on a task without one: %#v", withoutID)
	}
}

func TestHTTPUnsupportedProtocolFallsBack(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	recorder := postMCP(t, server.HTTPHandler(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	response := decodeRPC(t, recorder)
	result, _ := response.Result.(map[string]any)
	if result["protocolVersion"] != protocolVersion {
		t.Fatalf("protocolVersion = %v, want %s", result["protocolVersion"], protocolVersion)
	}
}

func TestHTTPNotificationAccepted(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	recorder := postMCP(t, server.HTTPHandler(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("notification = %d, want 202", recorder.Code)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("notification body = %q", recorder.Body.String())
	}
}

func TestHTTPBatch(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	recorder := postMCP(t, server.HTTPHandler(), `[
		{"jsonrpc":"2.0","method":"notifications/initialized"},
		{"jsonrpc":"2.0","id":1,"method":"ping"},
		{"jsonrpc":"2.0","id":2,"method":"ping"}
	]`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("batch = %d", recorder.Code)
	}
	var responses []rpcResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &responses); err != nil {
		t.Fatalf("batch body = %s", recorder.Body.String())
	}
	if len(responses) != 2 {
		t.Fatalf("responses = %#v", responses)
	}

	allNotifications := postMCP(t, server.HTTPHandler(), `[{"jsonrpc":"2.0","method":"notifications/initialized"}]`)
	if allNotifications.Code != http.StatusAccepted {
		t.Fatalf("all notifications = %d, want 202", allNotifications.Code)
	}
}

func TestHTTPErrorsAndMethodNotAllowed(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	handler := server.HTTPHandler()

	recorder := postMCP(t, handler, `{broken`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("malformed = %d, want 400", recorder.Code)
	}
	response := decodeRPC(t, recorder)
	if response.Error == nil || response.Error.Code != -32700 {
		t.Fatalf("malformed response = %#v", response)
	}

	recorder = postMCP(t, handler, ``)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("empty = %d, want 400", recorder.Code)
	}

	request := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d, want 405", recorder.Code)
	}
	if allow := recorder.Header().Get("Allow"); allow != http.MethodPost {
		t.Fatalf("allow = %q", allow)
	}
}

func TestHandlerClientUsesInProcessMux(t *testing.T) {
	fake := &fakeAPI{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", fake.handler(t))
	client := NewHandlerClient(mux, func() string { return "test-token" })
	server := New(client, Options{Version: "test"})
	status := resultText(t, callTool(t, server, "get_status", nil))
	if !strings.Contains(status, "task_count") {
		t.Fatalf("status = %s", status)
	}
}

// ---------- download queue / batch / share exploration tools ----------

func toolCatalog(t *testing.T, server *Server) map[string]map[string]any {
	t.Helper()
	response := server.Handle(context.Background(), rpcRequest{ID: json.RawMessage(`1`), Method: "tools/list"})
	result, _ := response.Result.(map[string]any)
	tools, _ := result["tools"].([]map[string]any)
	catalog := make(map[string]map[string]any, len(tools))
	for _, tool := range tools {
		catalog[tool["name"].(string)] = tool
	}
	return catalog
}

func schemaOf(t *testing.T, catalog map[string]map[string]any, name string) map[string]any {
	t.Helper()
	tool := catalog[name]
	if tool == nil {
		t.Fatalf("missing tool %s", name)
	}
	schema, ok := tool["inputSchema"].(map[string]any)
	if !ok {
		t.Fatalf("%s inputSchema = %#v", name, tool["inputSchema"])
	}
	return schema
}

func schemaProperty(t *testing.T, schema map[string]any, key string) map[string]any {
	t.Helper()
	props, _ := schema["properties"].(map[string]any)
	prop, ok := props[key].(map[string]any)
	if !ok {
		t.Fatalf("property %q missing from %#v", key, props)
	}
	return prop
}

func hasRequired(schema map[string]any, key string) bool {
	switch typed := schema["required"].(type) {
	case []string:
		for _, item := range typed {
			if item == key {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if fmt.Sprint(item) == key {
				return true
			}
		}
	}
	return false
}

func TestToolsListExposesDownloadBatchAndShareTools(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	catalog := toolCatalog(t, server)
	// 22 original tools + 8 queue/batch/share tools + 2 pansou tools
	// + local_batch/media_index/archive_task + resolve_search_result
	// + list_backups/run_backup/set_download_policy.
	if len(catalog) != 39 {
		t.Fatalf("tool count = %d, want 39", len(catalog))
	}
	for _, name := range []string{
		"get_status", "list_tasks", "run_tasks", "delete_file", "add_task", "notify_test",
		"archive_task",
		"list_downloads", "pause_download", "resume_download", "cancel_download", "clear_downloads",
		"list_backups", "run_backup", "set_download_policy",
		"batch_files", "share_tree", "share_summary",
		"search_shares", "resolve_search_result", "check_links", "pansou_health",
		"local_batch", "media_index",
	} {
		if catalog[name] == nil {
			t.Fatalf("missing tool %s", name)
		}
	}
	for _, tool := range catalog {
		if description, _ := tool["description"].(string); description == "" {
			t.Fatalf("tool %v has no description", tool["name"])
		}
	}

	downloads := schemaOf(t, catalog, "list_downloads")
	if hasRequired(downloads, "detail") {
		t.Fatalf("list_downloads must not require detail")
	}
	if kind := schemaProperty(t, downloads, "detail")["type"]; kind != "boolean" {
		t.Fatalf("list_downloads detail type = %v", kind)
	}

	for _, name := range []string{"pause_download", "resume_download", "cancel_download"} {
		schema := schemaOf(t, catalog, name)
		if !hasRequired(schema, "id") {
			t.Fatalf("%s must require id: %#v", name, schema)
		}
		if kind := schemaProperty(t, schema, "id")["type"]; kind != "string" {
			t.Fatalf("%s id type = %v", name, kind)
		}
	}

	batch := schemaOf(t, catalog, "batch_files")
	for _, key := range []string{"op", "items"} {
		if !hasRequired(batch, key) {
			t.Fatalf("batch_files must require %s: %#v", key, batch)
		}
	}
	opSchema := schemaProperty(t, batch, "op")
	enum, _ := opSchema["enum"].([]string)
	if len(enum) != 4 || enum[0] != "delete" || enum[3] != "copy" {
		t.Fatalf("batch_files op enum = %#v", opSchema["enum"])
	}
	if kind := schemaProperty(t, batch, "items")["type"]; kind != "array" {
		t.Fatalf("batch_files items type = %v", kind)
	}
	for _, key := range []string{"name", "target_dir", "target_fid", "confirm"} {
		if prop := schemaProperty(t, batch, key); prop == nil {
			t.Fatalf("batch_files missing %s", key)
		}
	}

	tree := schemaOf(t, catalog, "share_tree")
	if !hasRequired(tree, "shareurl") {
		t.Fatalf("share_tree must require shareurl: %#v", tree)
	}
	if kind := schemaProperty(t, tree, "depth")["type"]; kind != "integer" {
		t.Fatalf("share_tree depth type = %v", kind)
	}
	summary := schemaOf(t, catalog, "share_summary")
	if !hasRequired(summary, "shareurl") {
		t.Fatalf("share_summary must require shareurl: %#v", summary)
	}
	summaryProps, _ := summary["properties"].(map[string]any)
	if _, ok := summaryProps["depth"]; ok {
		t.Fatalf("share_summary must not take depth: %#v", summaryProps)
	}

	search := schemaOf(t, catalog, "search_shares")
	if !hasRequired(search, "keyword") {
		t.Fatalf("search_shares must require keyword: %#v", search)
	}
	for key, want := range map[string]string{
		"verify": "boolean", "refresh": "boolean", "src": "string", "conc": "integer",
		"channels": "array", "plugins": "array", "cloud_types": "array",
	} {
		if kind := schemaProperty(t, search, key)["type"]; kind != want {
			t.Fatalf("search_shares %s type = %v, want %s", key, kind, want)
		}
		if hasRequired(search, key) {
			t.Fatalf("search_shares must not require %s", key)
		}
	}

	resolve := schemaOf(t, catalog, "resolve_search_result")
	if !hasRequired(resolve, "result_id") {
		t.Fatalf("resolve_search_result must require result_id: %#v", resolve)
	}
	if hasRequired(resolve, "source") {
		t.Fatalf("resolve_search_result must default source: %#v", resolve)
	}
	for key, want := range map[string]string{"source": "string", "result_id": "string", "disk_type": "string"} {
		if kind := schemaProperty(t, resolve, key)["type"]; kind != want {
			t.Fatalf("resolve_search_result %s type = %v, want %s", key, kind, want)
		}
	}

	check := schemaOf(t, catalog, "check_links")
	if !hasRequired(check, "items") {
		t.Fatalf("check_links must require items: %#v", check)
	}
	itemsSchema := schemaProperty(t, check, "items")
	if kind := itemsSchema["type"]; kind != "array" {
		t.Fatalf("check_links items type = %v", kind)
	}
	itemSchema, _ := itemsSchema["items"].(map[string]any)
	itemProps, _ := itemSchema["properties"].(map[string]any)
	for _, key := range []string{"disk_type", "url", "password"} {
		if _, ok := itemProps[key]; !ok {
			t.Fatalf("check_links item schema lacks %s: %#v", key, itemSchema)
		}
	}
	if kind := schemaProperty(t, check, "proxy_url")["type"]; kind != "string" {
		t.Fatalf("check_links proxy_url type = %v", kind)
	}
	if hasRequired(check, "proxy_url") {
		t.Fatalf("check_links must not require proxy_url")
	}

	localBatch := schemaOf(t, catalog, "local_batch")
	for _, key := range []string{"op", "items"} {
		if !hasRequired(localBatch, key) {
			t.Fatalf("local_batch must require %s: %#v", key, localBatch)
		}
	}
	localOp := schemaProperty(t, localBatch, "op")
	localEnum, _ := localOp["enum"].([]string)
	if len(localEnum) != 4 || localEnum[0] != "delete" || localEnum[3] != "copy" {
		t.Fatalf("local_batch op enum = %#v", localOp["enum"])
	}
	localItems := schemaProperty(t, localBatch, "items")
	if kind := localItems["type"]; kind != "array" {
		t.Fatalf("local_batch items type = %v", kind)
	}
	localItemSchema, _ := localItems["items"].(map[string]any)
	localItemProps, _ := localItemSchema["properties"].(map[string]any)
	if _, ok := localItemProps["path"]; !ok {
		t.Fatalf("local_batch item schema = %#v", localItemSchema)
	}
	for key, want := range map[string]string{
		"hard": "boolean", "confirm": "boolean", "target_dir": "string", "name": "string",
	} {
		if kind := schemaProperty(t, localBatch, key)["type"]; kind != want {
			t.Fatalf("local_batch %s type = %v, want %s", key, kind, want)
		}
		if hasRequired(localBatch, key) {
			t.Fatalf("local_batch must not require %s", key)
		}
	}
	localAnnotations, _ := catalog["local_batch"]["annotations"].(map[string]any)
	if localAnnotations["readOnlyHint"] != false || localAnnotations["destructiveHint"] != true {
		t.Fatalf("local_batch annotations = %#v", localAnnotations)
	}

	media := schemaOf(t, catalog, "media_index")
	if !hasRequired(media, "path") {
		t.Fatalf("media_index must require path: %#v", media)
	}
	for key, want := range map[string]string{"below": "integer", "limit": "integer", "sort": "string"} {
		prop := schemaProperty(t, media, key)
		if kind := prop["type"]; kind != want {
			t.Fatalf("media_index %s type = %v, want %s", key, kind, want)
		}
		if hasRequired(media, key) {
			t.Fatalf("media_index must not require %s", key)
		}
	}
	sortEnum, _ := schemaProperty(t, media, "sort")["enum"].([]string)
	if len(sortEnum) != 2 || sortEnum[0] != "bitrate" || sortEnum[1] != "path" {
		t.Fatalf("media_index sort enum = %#v", schemaProperty(t, media, "sort")["enum"])
	}
	mediaAnnotations, _ := catalog["media_index"]["annotations"].(map[string]any)
	if mediaAnnotations["readOnlyHint"] != true {
		t.Fatalf("media_index annotations = %#v", mediaAnnotations)
	}

	// Only the queue controls and batch writes are hidden in read-only mode;
	// the two share walkers stay available because they never mutate anything.
	readOnlyServer, _, _ := newTestServer(t, true)
	readOnlyCatalog := toolCatalog(t, readOnlyServer)
	for _, name := range []string{"pause_download", "resume_download", "cancel_download", "clear_downloads", "batch_files", "local_batch"} {
		if readOnlyCatalog[name] != nil {
			t.Fatalf("read-only list contains %s", name)
		}
	}
	for _, name := range []string{"list_downloads", "share_tree", "share_summary", "search_shares", "resolve_search_result", "check_links", "pansou_health", "media_index"} {
		if readOnlyCatalog[name] == nil {
			t.Fatalf("read-only list missing %s", name)
		}
	}
}

func TestListDownloadsDetailSwitch(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	plain := resultText(t, callTool(t, server, "list_downloads", map[string]any{}))
	if !strings.Contains(plain, "dl-1") || !strings.Contains(plain, "eta_seconds") {
		t.Fatalf("plain view = %s", plain)
	}
	if strings.Contains(plain, `"items"`) {
		t.Fatalf("plain view must not carry items: %s", plain)
	}
	detailed := resultText(t, callTool(t, server, "list_downloads", map[string]any{"detail": true}))
	if !strings.Contains(detailed, `"state": "pending"`) {
		t.Fatalf("detail view = %s", detailed)
	}
	if len(fake.downloadQueries) != 2 {
		t.Fatalf("download queries = %#v", fake.downloadQueries)
	}
	if fake.downloadQueries[0] != "" {
		t.Fatalf("plain query = %q, want none", fake.downloadQueries[0])
	}
	if fake.downloadQueries[1] != "detail=1" {
		t.Fatalf("detail query = %q, want detail=1", fake.downloadQueries[1])
	}
}

func TestDownloadControlsHitQueueRoutes(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	for _, name := range []string{"pause_download", "resume_download", "cancel_download"} {
		result := callTool(t, server, name, map[string]any{"id": "dl-1"})
		if result.IsError {
			t.Fatalf("%s failed: %s", name, resultText(t, result))
		}
		if text := resultText(t, result); !strings.Contains(text, "dl-1") {
			t.Fatalf("%s result = %s", name, text)
		}
	}
	wantOps := []string{"dl-1/pause", "dl-1/resume", "dl-1/cancel"}
	if fmt.Sprint(fake.downloadOps[:3]) != fmt.Sprint(wantOps) {
		t.Fatalf("download ops = %#v", fake.downloadOps)
	}

	// An unknown id must surface the server's own wording, not a bare 404.
	unknown := callTool(t, server, "pause_download", map[string]any{"id": "dl-404"})
	if !unknown.IsError || !strings.Contains(resultText(t, unknown), "下载任务不存在") {
		t.Fatalf("unknown id = %#v", unknown)
	}
	missing := callTool(t, server, "resume_download", map[string]any{})
	if !missing.IsError || !strings.Contains(resultText(t, missing), "id 不能为空") {
		t.Fatalf("missing id = %#v", missing)
	}

	cleared := resultText(t, callTool(t, server, "clear_downloads", nil))
	if !strings.Contains(cleared, "removed") {
		t.Fatalf("clear = %s", cleared)
	}
	if fake.downloadOps[len(fake.downloadOps)-1] != "clear" {
		t.Fatalf("download ops = %#v", fake.downloadOps)
	}
}

func TestBatchFilesRequiresConfirmAndForwardsPayload(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	blocked := callTool(t, server, "batch_files", map[string]any{
		"op":    "delete",
		"items": []any{map[string]any{"path": "/a.mp4"}},
	})
	if !blocked.IsError || !strings.Contains(resultText(t, blocked), "confirm") {
		t.Fatalf("blocked = %#v", blocked)
	}
	if len(fake.batchBodies) != 0 {
		t.Fatalf("delete was sent without confirm: %#v", fake.batchBodies)
	}

	confirmed := callTool(t, server, "batch_files", map[string]any{
		"op":      "delete",
		"items":   []any{map[string]any{"path": "/a.mp4"}, map[string]any{"fid": "f2"}},
		"confirm": true,
	})
	if confirmed.IsError {
		t.Fatal(resultText(t, confirmed))
	}
	if len(fake.batchBodies) != 1 {
		t.Fatalf("batch bodies = %#v", fake.batchBodies)
	}
	body := fake.batchBodies[0]
	if body["op"] != "delete" || body["confirm"] != true {
		t.Fatalf("delete body = %#v", body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %#v", body["items"])
	}
	if first, _ := items[0].(map[string]any); first["path"] != "/a.mp4" {
		t.Fatalf("items[0] = %#v", items[0])
	}

	rename := callTool(t, server, "batch_files", map[string]any{
		"op":    "rename",
		"items": []any{map[string]any{"path": "/a.mp4", "name": "b.mp4"}},
		"name":  "统一名.mp4",
	})
	if rename.IsError {
		t.Fatal(resultText(t, rename))
	}
	renameBody := fake.batchBodies[1]
	if renameBody["name"] != "统一名.mp4" {
		t.Fatalf("rename body = %#v", renameBody)
	}
	renameItems, _ := renameBody["items"].([]any)
	item, _ := renameItems[0].(map[string]any)
	if item["name"] != "b.mp4" {
		t.Fatalf("per-item name = %#v", item)
	}

	moved := callTool(t, server, "batch_files", map[string]any{
		"op":         "move",
		"items":      []any{map[string]any{"path": "/a.mp4"}},
		"target_dir": "/video/新目录",
	})
	if moved.IsError {
		t.Fatal(resultText(t, moved))
	}
	if fake.batchBodies[2]["target_dir"] != "/video/新目录" {
		t.Fatalf("move body = %#v", fake.batchBodies[2])
	}

	badOp := callTool(t, server, "batch_files", map[string]any{
		"op": "chmod", "items": []any{map[string]any{"path": "/a.mp4"}},
	})
	if !badOp.IsError || !strings.Contains(resultText(t, badOp), "op 只支持") {
		t.Fatalf("bad op = %#v", badOp)
	}
	emptyItems := callTool(t, server, "batch_files", map[string]any{"op": "delete", "confirm": true})
	if !emptyItems.IsError || !strings.Contains(resultText(t, emptyItems), "items") {
		t.Fatalf("empty items = %#v", emptyItems)
	}
	tooMany := make([]any, 201)
	for index := range tooMany {
		tooMany[index] = map[string]any{"path": fmt.Sprintf("/a%d.mp4", index)}
	}
	oversized := callTool(t, server, "batch_files", map[string]any{"op": "copy", "items": tooMany, "target_dir": "/x"})
	if !oversized.IsError || !strings.Contains(resultText(t, oversized), "最多") {
		t.Fatalf("oversized = %#v", oversized)
	}
	if len(fake.batchBodies) != 3 {
		t.Fatalf("unexpected extra batch calls: %#v", fake.batchBodies)
	}
}

func TestShareTreeAndSummaryForwardTarget(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	tree := resultText(t, callTool(t, server, "share_tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/aaa",
		"depth":    2,
	}))
	if !strings.Contains(tree, `"truncated": false`) {
		t.Fatalf("tree = %s", tree)
	}
	if len(fake.sharePosts) != 1 || fake.sharePosts[0].path != "/api/share/tree" {
		t.Fatalf("share posts = %#v", fake.sharePosts)
	}
	if fmt.Sprint(fake.sharePosts[0].body["depth"]) != "2" {
		t.Fatalf("depth = %#v", fake.sharePosts[0].body["depth"])
	}

	summary := resultText(t, callTool(t, server, "share_summary", map[string]any{
		"shareurl": "https://pan.quark.cn/s/aaa",
		"subpath":  "/剧集/Season 1",
	}))
	if !strings.Contains(summary, "episode_count") {
		t.Fatalf("summary = %s", summary)
	}
	if fake.sharePosts[1].path != "/api/share/summary" || fake.sharePosts[1].body["subpath"] != "/剧集/Season 1" {
		t.Fatalf("summary post = %#v", fake.sharePosts[1])
	}

	conflict := callTool(t, server, "share_tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/aaa",
		"pdir_fid": "d1",
		"startfid": "d2",
	})
	if !conflict.IsError || !strings.Contains(resultText(t, conflict), "冲突") {
		t.Fatalf("conflict = %#v", conflict)
	}
	noURL := callTool(t, server, "share_summary", map[string]any{"subpath": "/x"})
	if !noURL.IsError || !strings.Contains(resultText(t, noURL), "shareurl") {
		t.Fatalf("no shareurl = %#v", noURL)
	}
}

// ---------- pansou search filters / link checking / health ----------

func TestSearchSharesForwardsFilters(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	text := resultText(t, callTool(t, server, "search_shares", map[string]any{
		"keyword":     "剧A",
		"verify":      true,
		"refresh":     true,
		"src":         "tg",
		"conc":        4,
		"channels":    []any{"tg-channel", " "},
		"plugins":     []any{"quark4k", "panlian"},
		"cloud_types": []any{"quark", "uc"},
	}))
	if !strings.Contains(text, "filtered") || !strings.Contains(text, "verify_available") {
		t.Fatalf("search result = %s", text)
	}
	if len(fake.searchQueries) != 1 {
		t.Fatalf("search queries = %#v", fake.searchQueries)
	}
	query := fake.searchQueries[0]
	for key, want := range map[string]string{
		"keyword":     "剧A",
		"verify":      "1",
		"refresh":     "1",
		"src":         "tg",
		"conc":        "4",
		"channels":    "tg-channel",
		"plugins":     "quark4k,panlian",
		"cloud_types": "quark,uc",
	} {
		if got := query.Get(key); got != want {
			t.Fatalf("query %s = %q, want %q (all: %s)", key, got, want, query.Encode())
		}
	}
	if query.Get("deep") != "" {
		t.Fatalf("deep must stay unset when not asked: %s", query.Encode())
	}

	// The pre-P3 call shape must keep sending nothing but keyword/deep.
	plain := callTool(t, server, "search_shares", map[string]any{"keyword": "剧B", "deep": true})
	if plain.IsError {
		t.Fatal(resultText(t, plain))
	}
	plainQuery := fake.searchQueries[1]
	if plainQuery.Get("deep") != "1" || plainQuery.Get("keyword") != "剧B" {
		t.Fatalf("plain query = %s", plainQuery.Encode())
	}
	for _, key := range []string{"verify", "refresh", "src", "conc", "channels", "plugins", "cloud_types"} {
		if plainQuery.Get(key) != "" {
			t.Fatalf("plain query set %s: %s", key, plainQuery.Encode())
		}
	}
}

func TestResolveSearchResultForwardsSourceAndDefaults(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	text := resultText(t, callTool(t, server, "resolve_search_result", map[string]any{
		"result_id": "txoqadfxqhkqtb2coha827mp",
		"disk_type": "quark",
	}))
	if !strings.Contains(text, "https://pan.quark.cn/s/resolved") || !strings.Contains(text, "xiageba") {
		t.Fatalf("resolve result = %s", text)
	}
	if len(fake.resolveBodies) != 1 {
		t.Fatalf("resolve bodies = %#v", fake.resolveBodies)
	}
	body := fake.resolveBodies[0]
	if body["source"] != "xiageba" || body["result_id"] != "txoqadfxqhkqtb2coha827mp" || body["disk_type"] != "quark" {
		t.Fatalf("resolve body = %#v", body)
	}

	missing := callTool(t, server, "resolve_search_result", map[string]any{})
	if !missing.IsError || !strings.Contains(resultText(t, missing), "result_id") {
		t.Fatalf("missing result_id = %#v", missing)
	}
}

func TestCheckLinksForwardsPayloadAndRejectsOversize(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	text := resultText(t, callTool(t, server, "check_links", map[string]any{
		"items": []any{
			map[string]any{"disk_type": "quark", "url": "https://pan.quark.cn/s/aaa"},
			map[string]any{"disk_type": "uc", "url": "https://drive.uc.cn/s/bbb", "password": "abcd"},
		},
		"proxy_url": "http://127.0.0.1:7890",
	}))
	if !strings.Contains(text, `"state": "ok"`) || !strings.Contains(text, "summary") {
		t.Fatalf("check result = %s", text)
	}
	if len(fake.checkBodies) != 1 {
		t.Fatalf("check bodies = %#v", fake.checkBodies)
	}
	body := fake.checkBodies[0]
	if body["proxy_url"] != "http://127.0.0.1:7890" {
		t.Fatalf("proxy_url = %#v", body["proxy_url"])
	}
	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %#v", body["items"])
	}
	first, _ := items[0].(map[string]any)
	if first["disk_type"] != "quark" || first["url"] != "https://pan.quark.cn/s/aaa" {
		t.Fatalf("items[0] = %#v", items[0])
	}
	if _, ok := first["password"]; ok {
		t.Fatalf("empty password must not be sent: %#v", first)
	}
	second, _ := items[1].(map[string]any)
	if second["password"] != "abcd" {
		t.Fatalf("items[1] = %#v", items[1])
	}

	// 257 items must fail locally with the limit named, without any request.
	tooMany := make([]any, maxCheckLinks+1)
	for index := range tooMany {
		tooMany[index] = map[string]any{"disk_type": "quark", "url": fmt.Sprintf("https://pan.quark.cn/s/%d", index)}
	}
	oversized := callTool(t, server, "check_links", map[string]any{"items": tooMany})
	if !oversized.IsError || !strings.Contains(resultText(t, oversized), "256") {
		t.Fatalf("oversized = %#v", oversized)
	}
	if len(fake.checkBodies) != 1 {
		t.Fatalf("oversized batch was sent: %#v", fake.checkBodies)
	}

	missingURL := callTool(t, server, "check_links", map[string]any{
		"items": []any{map[string]any{"disk_type": "quark"}},
	})
	if !missingURL.IsError || !strings.Contains(resultText(t, missingURL), "url") {
		t.Fatalf("missing url = %#v", missingURL)
	}
	empty := callTool(t, server, "check_links", map[string]any{})
	if !empty.IsError || !strings.Contains(resultText(t, empty), "items") {
		t.Fatalf("empty items = %#v", empty)
	}
}

func TestCheckLinksSurfacesServer503(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	message := "内置 pansou 未就绪：请改用远程模式（servers）或在「设置 → 搜索源」里配置"
	fake.checkStatus = http.StatusServiceUnavailable
	fake.checkMessage = message
	result := callTool(t, server, "check_links", map[string]any{
		"items": []any{map[string]any{"disk_type": "quark", "url": "https://pan.quark.cn/s/aaa"}},
	})
	if !result.IsError {
		t.Fatalf("503 must be an error: %#v", result)
	}
	if got := resultText(t, result); !strings.Contains(got, message) {
		t.Fatalf("503 message not forwarded verbatim: %s", got)
	}
}

func TestPansouHealthTool(t *testing.T) {
	server, _, _ := newTestServer(t, false)
	text := resultText(t, callTool(t, server, "pansou_health", nil))
	for _, want := range []string{"embedded", "ready", "plugins", "proxy_source"} {
		if !strings.Contains(text, want) {
			t.Fatalf("health = %s", text)
		}
	}
}

// ---------- local batch / media index ----------

func TestLocalBatchConfirmAndHardPassthrough(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	// Without confirm nothing leaves the tool, even before the server's own 400.
	blocked := callTool(t, server, "local_batch", map[string]any{
		"op":    "delete",
		"items": []any{map[string]any{"path": "/vol2/1000/a.mp4"}},
	})
	if !blocked.IsError || !strings.Contains(resultText(t, blocked), "confirm") {
		t.Fatalf("blocked = %#v", blocked)
	}
	if len(fake.localBatchBodies) != 0 {
		t.Fatalf("local delete was sent without confirm: %#v", fake.localBatchBodies)
	}

	trashed := resultText(t, callTool(t, server, "local_batch", map[string]any{
		"op":      "delete",
		"items":   []any{map[string]any{"path": "/vol2/1000/a.mp4"}},
		"confirm": true,
	}))
	if !strings.Contains(trashed, "trashed_to") {
		t.Fatalf("trash result = %s", trashed)
	}
	if fake.localBatchBodies[0]["hard"] != false {
		t.Fatalf("default hard = %#v", fake.localBatchBodies[0]["hard"])
	}

	hard := resultText(t, callTool(t, server, "local_batch", map[string]any{
		"op":      "delete",
		"items":   []any{map[string]any{"path": "/vol2/1000/a.mp4"}},
		"confirm": true,
		"hard":    true,
	}))
	if !strings.Contains(hard, "路径不在允许的本地目录内") {
		t.Fatalf("per-item error not forwarded: %s", hard)
	}
	if fake.localBatchBodies[1]["hard"] != true || fake.localBatchBodies[1]["confirm"] != true {
		t.Fatalf("hard delete body = %#v", fake.localBatchBodies[1])
	}

	renamed := callTool(t, server, "local_batch", map[string]any{
		"op":    "rename",
		"items": []any{map[string]any{"path": "/vol2/1000/a.mp4", "name": "b.mp4"}},
		"name":  "统一名.mp4",
	})
	if renamed.IsError {
		t.Fatal(resultText(t, renamed))
	}
	renameBody := fake.localBatchBodies[2]
	if renameBody["name"] != "统一名.mp4" {
		t.Fatalf("rename body = %#v", renameBody)
	}
	renameItems, _ := renameBody["items"].([]any)
	renameItem, _ := renameItems[0].(map[string]any)
	if renameItem["name"] != "b.mp4" {
		t.Fatalf("per-item name = %#v", renameItem)
	}

	// move/copy need a destination; a missing target_dir fails before the call.
	noTarget := callTool(t, server, "local_batch", map[string]any{
		"op":    "move",
		"items": []any{map[string]any{"path": "/vol2/1000/a.mp4"}},
	})
	if !noTarget.IsError || !strings.Contains(resultText(t, noTarget), "target_dir") {
		t.Fatalf("missing target = %#v", noTarget)
	}
	copied := callTool(t, server, "local_batch", map[string]any{
		"op":         "copy",
		"items":      []any{map[string]any{"path": "/vol2/1000/a.mp4"}},
		"target_dir": "/vol2/1000/备份",
	})
	if copied.IsError {
		t.Fatal(resultText(t, copied))
	}
	if fake.localBatchBodies[3]["target_dir"] != "/vol2/1000/备份" {
		t.Fatalf("copy body = %#v", fake.localBatchBodies[3])
	}

	badOp := callTool(t, server, "local_batch", map[string]any{
		"op": "chmod", "items": []any{map[string]any{"path": "/vol2/1000/a.mp4"}},
	})
	if !badOp.IsError || !strings.Contains(resultText(t, badOp), "op 只支持") {
		t.Fatalf("bad op = %#v", badOp)
	}
	if len(fake.localBatchBodies) != 4 {
		t.Fatalf("unexpected local batch calls: %#v", fake.localBatchBodies)
	}
}

func TestLocalBatchSurfacesRunConflict(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	message := "任务运行中，请稍后再操作文件"
	fake.localStatus = http.StatusConflict
	fake.localMessage = message
	result := callTool(t, server, "local_batch", map[string]any{
		"op":      "delete",
		"items":   []any{map[string]any{"path": "/vol2/1000/a.mp4"}},
		"confirm": true,
	})
	if !result.IsError {
		t.Fatalf("409 must be an error: %#v", result)
	}
	if got := resultText(t, result); !strings.Contains(got, message) {
		t.Fatalf("409 message not forwarded verbatim: %s", got)
	}
}

func TestMediaIndexMapsParamsAndSurfaces404(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	text := resultText(t, callTool(t, server, "media_index", map[string]any{
		"path":  "/vol2/1000/影视",
		"below": 9000,
		"sort":  "path",
		"limit": 50,
	}))
	if !strings.Contains(text, "summary") || !strings.Contains(text, "bitrate") {
		t.Fatalf("index result = %s", text)
	}
	if len(fake.mediaQueries) != 1 {
		t.Fatalf("media queries = %#v", fake.mediaQueries)
	}
	query := fake.mediaQueries[0]
	for key, want := range map[string]string{
		"path": "/vol2/1000/影视", "below": "9000", "sort": "path", "limit": "50",
	} {
		if got := query.Get(key); got != want {
			t.Fatalf("query %s = %q, want %q (all: %s)", key, got, want, query.Encode())
		}
	}

	// Defaults: only path is sent, so the console applies its own ordering.
	plain := callTool(t, server, "media_index", map[string]any{"path": "/vol2/1000/影视"})
	if plain.IsError {
		t.Fatal(resultText(t, plain))
	}
	plainQuery := fake.mediaQueries[1]
	for _, key := range []string{"below", "sort", "limit"} {
		if plainQuery.Get(key) != "" {
			t.Fatalf("default query set %s: %s", key, plainQuery.Encode())
		}
	}

	missingPath := callTool(t, server, "media_index", map[string]any{})
	if !missingPath.IsError || !strings.Contains(resultText(t, missingPath), "path") {
		t.Fatalf("missing path = %#v", missingPath)
	}
	negative := callTool(t, server, "media_index", map[string]any{"path": "/vol2/1000/影视", "below": -1})
	if !negative.IsError || !strings.Contains(resultText(t, negative), "below") {
		t.Fatalf("negative below = %#v", negative)
	}
	badSort := callTool(t, server, "media_index", map[string]any{"path": "/vol2/1000/影视", "sort": "size"})
	if !badSort.IsError || !strings.Contains(resultText(t, badSort), "sort") {
		t.Fatalf("bad sort = %#v", badSort)
	}
	if len(fake.mediaQueries) != 2 {
		t.Fatalf("rejected calls reached the API: %#v", fake.mediaQueries)
	}

	message := "索引不存在：先运行 qas probe --dir /vol2/1000/影视（索引文件 /vol1/@appdata/qas/media-index/xxx.json）"
	fake.mediaStatus = http.StatusNotFound
	fake.mediaMessage = message
	missingIndex := callTool(t, server, "media_index", map[string]any{"path": "/vol2/1000/影视"})
	if !missingIndex.IsError {
		t.Fatalf("404 must be an error: %#v", missingIndex)
	}
	if got := resultText(t, missingIndex); !strings.Contains(got, message) {
		t.Fatalf("404 message not forwarded verbatim: %s", got)
	}
}

func TestRunTasksSupportsStableTaskIDs(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	result := callTool(t, server, "run_tasks", map[string]any{"task_ids": []any{"abc123"}})
	if result.IsError {
		t.Fatalf("run_tasks task_ids failed: %s", resultText(t, result))
	}
	text := resultText(t, result)
	if !strings.Contains(text, "abc123") || !strings.Contains(text, "剧B") {
		t.Fatalf("resolved tasks missing from result: %s", text)
	}
	if len(fake.runBodies) != 1 {
		t.Fatalf("run bodies = %#v", fake.runBodies)
	}
	body := fake.runBodies[0]
	if fmt.Sprint(body["task_ids"]) != "[abc123]" {
		t.Fatalf("task_ids body = %#v", body["task_ids"])
	}
	if _, hasIndices := body["tasks"]; hasIndices {
		t.Fatalf("task_ids call must not send tasks: %#v", body)
	}

	both := callTool(t, server, "run_tasks", map[string]any{
		"task_ids": []any{"abc123"}, "tasks": []any{0},
	})
	if !both.IsError || !strings.Contains(resultText(t, both), "不能同时指定") {
		t.Fatalf("task_ids + tasks = %#v", both)
	}
	inline := callTool(t, server, "run_tasks", map[string]any{
		"task_ids": []any{"abc123"},
		"task":     map[string]any{"taskname": "临时", "savepath": "/tv", "watch": map[string]any{"title": "临时"}},
	})
	if !inline.IsError || !strings.Contains(resultText(t, inline), "不能同时指定") {
		t.Fatalf("task_ids + task = %#v", inline)
	}
	blank := callTool(t, server, "run_tasks", map[string]any{"task_ids": []any{"  "}})
	if !blank.IsError || !strings.Contains(resultText(t, blank), "无效 id") {
		t.Fatalf("blank task id = %#v", blank)
	}
	if len(fake.runBodies) != 1 {
		t.Fatalf("rejected calls reached the API: %#v", fake.runBodies)
	}
}

func TestBackupToolsAndDownloadPolicyTool(t *testing.T) {
	server, fake, _ := newTestServer(t, false)
	catalog := toolCatalog(t, server)
	if kind := schemaProperty(t, schemaOf(t, catalog, "run_tasks"), "task_ids")["type"]; kind != "array" {
		t.Fatalf("run_tasks.task_ids type = %v", kind)
	}

	listed := resultText(t, callTool(t, server, "list_backups", nil))
	if strings.Contains(listed, "/secret/") {
		t.Fatalf("list_backups leaked server paths: %s", listed)
	}
	if !strings.Contains(listed, "20261231-160000-000.json") {
		t.Fatalf("list_backups = %s", listed)
	}
	if run := callTool(t, server, "run_backup", nil); run.IsError || fake.backupRuns != 1 {
		t.Fatalf("run_backup = %#v runs=%d", run, fake.backupRuns)
	}

	applied := callTool(t, server, "set_download_policy", map[string]any{
		"rate_limit_mibps": 5.5, "same_name": "keep",
	})
	if applied.IsError {
		t.Fatalf("set_download_policy failed: %s", resultText(t, applied))
	}
	if got := resultText(t, applied); !strings.Contains(got, "UTC+08:00") {
		t.Fatalf("policy result missing timezone: %s", got)
	}
	if len(fake.policyPatches) != 1 {
		t.Fatalf("policy patches = %#v", fake.policyPatches)
	}
	patch := fake.policyPatches[0]
	if len(patch) != 2 || patch["rate_limit_mibps"] != 5.5 || patch["same_name"] != "keep" {
		t.Fatalf("policy patch must carry only supplied keys: %#v", patch)
	}

	for _, args := range []map[string]any{
		{"same_name": "rename"},
		{"retries": 21},
		{"rate_limit_mibps": -1},
		{"retry_interval_seconds": 601},
		{"download_window": "9:00-10:00"},
		{},
	} {
		bad := callTool(t, server, "set_download_policy", args)
		if !bad.IsError {
			t.Fatalf("invalid policy %v must be rejected: %#v", args, bad)
		}
	}
	if len(fake.policyPatches) != 1 {
		t.Fatalf("rejected policies reached the API: %#v", fake.policyPatches)
	}
}
