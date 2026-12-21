package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"qas-poc/quark"
)

func TestArchivedTaskRoundTrip(t *testing.T) {
	task := mustTask(t, `{"taskname":"a","archived_at":"2026-12-21T10:00:00+08:00"}`)
	if !task.Archived() {
		t.Fatal("archived_at should mark the task archived")
	}
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		ArchivedAt string `json:"archived_at"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.ArchivedAt != task.ArchivedAt {
		t.Fatalf("round trip = %+v", out)
	}

	task.ArchivedAt = ""
	raw, err = json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["archived_at"]; ok {
		t.Fatal("empty archived_at must not be written")
	}
}

func TestArchivedTaskStatusAndSchedule(t *testing.T) {
	monday := time.Date(2026, 10, 26, 8, 0, 0, 0, time.Local)
	archived := mustTask(t, `{"taskname":"archived","runtime":["08:00"],"archived_at":"2026-10-26T07:00:00+08:00"}`)
	archivedDone := mustTask(t, `{"taskname":"archived-once","mode":"once","once_done_at":"2026-10-25T07:00:00+08:00","disabled":true,"shareurl_ban":"分享失效","archived_at":"2026-10-26T07:00:00+08:00"}`)
	daily := mustTask(t, `{"taskname":"daily","runtime":["08:00"]}`)

	if status := statusOf(archived, monday); status != "archived" {
		t.Fatalf("status = %q", status)
	}
	if status := statusOf(archivedDone, monday); status != "archived" {
		t.Fatalf("archived must outrank paused/once_done/banned, got %q", status)
	}
	if got := dueTaskIndices([]*quark.Task{archived, daily}, "0 8 * * *", monday); !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("due indices = %v", got)
	}
	if got := legacyTaskIndices([]*quark.Task{archived}, "*/5 * * * *", monday); len(got) != 0 {
		t.Fatalf("legacy indices = %v", got)
	}
	if times := nextTimesForTask(archived, "", monday, 3); len(times) != 0 {
		t.Fatalf("next times = %v", times)
	}
	if label := nextRunLabel(archived, "", monday); label != "—" {
		t.Fatalf("next label = %q", label)
	}
	if ok, err := runnableTask(archived, monday); err != nil || ok {
		t.Fatalf("archived runnable = %v, %v", ok, err)
	}
}

func TestArchiveTaskAPI(t *testing.T) {
	_, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	send := func(method, path string, payload any) (int, map[string]any) {
		var body io.Reader
		if payload != nil {
			encoded, _ := json.Marshal(payload)
			body = bytes.NewReader(encoded)
		}
		request, _ := http.NewRequest(method, ts.URL+path, body)
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var decoded map[string]any
		_ = json.NewDecoder(response.Body).Decode(&decoded)
		return response.StatusCode, decoded
	}
	tasksOf := func(payload map[string]any) []map[string]any {
		data, _ := payload["data"].(map[string]any)
		raw, _ := data["tasks"].([]any)
		out := make([]map[string]any, 0, len(raw))
		for _, item := range raw {
			out = append(out, item.(map[string]any))
		}
		return out
	}

	task := map[string]any{
		"taskname": "追更",
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"savepath": "video/archive",
		"runweek":  []int{1, 2, 3, 4, 5, 6, 7},
		"runtime":  []string{"08:00"},
		"addition": map[string]any{},
	}
	if code, payload := send(http.MethodPost, "/api/tasks", map[string]any{"task": task}); code != http.StatusOK {
		t.Fatalf("create = %d: %v", code, payload)
	}

	code, payload := send(http.MethodPost, "/api/tasks/0/archive", map[string]any{"archived": true})
	if code != http.StatusOK {
		t.Fatalf("archive = %d: %v", code, payload)
	}
	view := tasksOf(payload)[0]
	if view["status"] != "archived" || view["next_run"] != "—" || view["archived_at"] == nil || view["archived_at"] == "" {
		t.Fatalf("archived view = %v / %v / %v", view["status"], view["next_run"], view["archived_at"])
	}

	// Editing an archived task is rejected.
	edited := map[string]any{}
	for key, value := range view {
		edited[key] = value
	}
	edited["taskname"] = "改名"
	if code, payload := send(http.MethodPut, "/api/tasks/0", map[string]any{"task": edited}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(payload["message"]), "已归档") {
		t.Fatalf("edit archived = %d: %v", code, payload)
	}

	// Running an archived task is rejected.
	if code, payload := send(http.MethodPost, "/api/run", map[string]any{"tasks": []int{0}, "write": false}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(payload["message"]), "已归档") {
		t.Fatalf("run archived = %d: %v", code, payload)
	}

	// The archive endpoint needs an explicit archived flag.
	if code, _ := send(http.MethodPost, "/api/tasks/0/archive", map[string]any{}); code != http.StatusBadRequest {
		t.Fatalf("missing archived field = %d", code)
	}

	// Unarchiving restores the task and editing works again.
	code, payload = send(http.MethodPost, "/api/tasks/0/archive", map[string]any{"archived": false})
	if code != http.StatusOK {
		t.Fatalf("unarchive = %d: %v", code, payload)
	}
	restored := tasksOf(payload)[0]
	if restored["status"] == "archived" || (restored["archived_at"] != nil && restored["archived_at"] != "") {
		t.Fatalf("restored view = %v / %v", restored["status"], restored["archived_at"])
	}
	edited["archived_at"] = ""
	if code, payload := send(http.MethodPut, "/api/tasks/0", map[string]any{"task": edited}); code != http.StatusOK {
		t.Fatalf("edit restored = %d: %v", code, payload)
	}
}

func TestAutoArchiveOnceSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	config := `{"tasklist":[{"taskname":"once","mode":"once"}]}`
	if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	store, _, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := store.ConfigView("test", "token")["task_archive"].(map[string]any); !ok || value["auto_once"] != false {
		t.Fatalf("default task_archive = %v", store.ConfigView("test", "token")["task_archive"])
	}

	// Off by default: finishing a one-shot task only marks it done.
	if err := store.MarkOnceDone("once"); err != nil {
		t.Fatal(err)
	}
	if task := store.Tasks()[0]; task.OnceDoneAt == "" || task.Archived() {
		t.Fatalf("default archive state = done %q archived %v", task.OnceDoneAt, task.Archived())
	}
}

func TestAutoArchiveOnceEnabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	config := `{"tasklist":[{"taskname":"once","mode":"once"}],"task_archive":{"auto_once":true}}`
	if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	store, _, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkOnceDone("once"); err != nil {
		t.Fatal(err)
	}
	task := store.Tasks()[0]
	if task.OnceDoneAt == "" || !task.Archived() || task.ArchivedAt != task.OnceDoneAt {
		t.Fatalf("auto archived = done %q archived %q", task.OnceDoneAt, task.ArchivedAt)
	}
}

func TestTaskArchiveConfigAPI(t *testing.T) {
	_, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	send := func(method, path string, payload any) (int, map[string]any) {
		encoded, _ := json.Marshal(payload)
		request, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(encoded))
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var decoded map[string]any
		_ = json.NewDecoder(response.Body).Decode(&decoded)
		return response.StatusCode, decoded
	}
	code, payload := send(http.MethodPut, "/api/config", map[string]any{"task_archive": map[string]any{"auto_once": true}})
	if code != http.StatusOK {
		t.Fatalf("save task_archive = %d: %v", code, payload)
	}
	data, _ := payload["data"].(map[string]any)
	archive, _ := data["task_archive"].(map[string]any)
	if archive["auto_once"] != true {
		t.Fatalf("saved task_archive = %v", data["task_archive"])
	}
}

func archiveRequest(t *testing.T, client *http.Client, base, method, path string, payload any) (int, map[string]any) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, base+path, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var decoded map[string]any
	_ = json.NewDecoder(response.Body).Decode(&decoded)
	return response.StatusCode, decoded
}

// configWithTasks 把 testConfig 的空 tasklist 换成给定任务，复用同一套 WebUI 口令。
func configWithTasks(tasks string) string {
	return strings.Replace(testConfig, `"tasklist": []`, `"tasklist": `+tasks, 1)
}

func TestArchivedAtOnlyViaArchiveEndpoint(t *testing.T) {
	_, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	base := map[string]any{
		"taskname": "拒绝归档字段",
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"savepath": "video/reject",
		"runweek":  []int{1, 2, 3, 4, 5, 6, 7},
		"runtime":  []string{"08:00"},
		"addition": map[string]any{},
	}
	withArchived := map[string]any{}
	for key, value := range base {
		withArchived[key] = value
	}
	withArchived["archived_at"] = "2026-12-21T10:00:00+08:00"

	if code, payload := archiveRequest(t, client, ts.URL, http.MethodPost, "/api/tasks", map[string]any{"task": withArchived}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(payload["message"]), "archived_at") {
		t.Fatalf("create with archived_at = %d: %v", code, payload)
	}
	if code, payload := archiveRequest(t, client, ts.URL, http.MethodPost, "/api/tasks", map[string]any{"task": base}); code != http.StatusOK {
		t.Fatalf("create = %d: %v", code, payload)
	}
	if code, payload := archiveRequest(t, client, ts.URL, http.MethodPut, "/api/tasks/0", map[string]any{"task": withArchived}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(payload["message"]), "archived_at") {
		t.Fatalf("update with archived_at = %d: %v", code, payload)
	}
	if code, payload := archiveRequest(t, client, ts.URL, http.MethodPost, "/api/run", map[string]any{"task": withArchived, "write": false}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(payload["message"]), "archived_at") {
		t.Fatalf("inline run with archived_at = %d: %v", code, payload)
	}
}

func TestUnarchiveKeepsOnceDone(t *testing.T) {
	instance, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	task := map[string]any{
		"taskname": "已完成单次",
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"savepath": "video/once",
		"mode":     "once",
		"addition": map[string]any{},
	}
	if code, payload := archiveRequest(t, client, ts.URL, http.MethodPost, "/api/tasks", map[string]any{"task": task}); code != http.StatusOK {
		t.Fatalf("create = %d: %v", code, payload)
	}
	if err := instance.store.ApplyRunResults(nil, nil, map[int]bool{0: true}); err != nil {
		t.Fatal(err)
	}
	if code, payload := archiveRequest(t, client, ts.URL, http.MethodPost, "/api/tasks/0/archive", map[string]any{"archived": true}); code != http.StatusOK {
		t.Fatalf("archive = %d: %v", code, payload)
	}
	code, payload := archiveRequest(t, client, ts.URL, http.MethodPost, "/api/tasks/0/archive", map[string]any{"archived": false})
	if code != http.StatusOK {
		t.Fatalf("unarchive = %d: %v", code, payload)
	}
	data, _ := payload["data"].(map[string]any)
	tasks, _ := data["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %v", tasks)
	}
	restored, _ := tasks[0].(map[string]any)
	if restored["status"] != "once_done" || restored["once_done_at"] == nil || restored["once_done_at"] == "" {
		t.Fatalf("restored = status %v once_done_at %v（取消归档必须保留完成标记）", restored["status"], restored["once_done_at"])
	}
}

func TestAutoArchiveOnceApplyRunResults(t *testing.T) {
	for _, auto := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "config.json")
		config := fmt.Sprintf(`{"tasklist":[{"taskname":"once","mode":"once"}],"task_archive":{"auto_once":%v}}`, auto)
		if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
		store, _, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.ApplyRunResults(nil, nil, map[int]bool{0: true}); err != nil {
			t.Fatal(err)
		}
		task := store.Tasks()[0]
		if task.OnceDoneAt == "" {
			t.Fatalf("auto=%v: once_done_at missing", auto)
		}
		if auto && task.ArchivedAt != task.OnceDoneAt {
			t.Fatalf("auto=%v: archived_at = %q, want %q", auto, task.ArchivedAt, task.OnceDoneAt)
		}
		if !auto && task.Archived() {
			t.Fatalf("auto=%v: archived_at = %q, want empty", auto, task.ArchivedAt)
		}
	}
}

func TestRunAllSkipsArchivedTask(t *testing.T) {
	config := configWithTasks(`[{
	  "taskname": "归档任务",
	  "shareurl": "https://pan.quark.cn/s/old",
	  "savepath": "/video/old",
	  "runtime": ["08:00"],
	  "archived_at": "2026-12-20T10:00:00+08:00",
	  "addition": {}
	}]`)
	instance, ts := newTestServerWithConfig(t, config)
	client := loginClient(t, ts.URL)
	response, body := postJSON(t, client, ts.URL+"/api/run", map[string]any{"write": false})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("run-all = %d: %s", response.StatusCode, body)
	}
	var payload struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(waitRun(t, instance, payload.RunID), "\n")
	if !strings.Contains(joined, "执行 0 个任务") {
		t.Fatalf("run-all must skip archived tasks:\n%s", joined)
	}
	if strings.Contains(joined, "归档任务") {
		t.Fatalf("run-all touched an archived task:\n%s", joined)
	}
}

func TestUpgradeRejectsArchivedTask(t *testing.T) {
	config := configWithTasks(`[{
	  "taskname": "归档任务",
	  "shareurl": "https://pan.quark.cn/s/old",
	  "savepath": "/video/old",
	  "archived_at": "2026-12-20T10:00:00+08:00",
	  "addition": {}
	}]`)
	_, ts := newTestServerWithConfig(t, config)
	client := loginClient(t, ts.URL)
	response, body := postJSON(t, client, ts.URL+"/api/tasks/0/upgrade", map[string]any{"confirm": true})
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "已归档") {
		t.Fatalf("upgrade archived = %d: %s", response.StatusCode, body)
	}
}

func TestStatusCountsExcludeArchived(t *testing.T) {
	config := configWithTasks(`[
	  {"taskname":"归档任务","shareurl":"https://pan.quark.cn/s/old","savepath":"/video/old","shareurl_ban":"分享失效","archived_at":"2026-12-20T10:00:00+08:00","addition":{}},
	  {"taskname":"活跃任务","shareurl":"https://pan.quark.cn/s/new","savepath":"/video/new","addition":{}}
	]`)
	_, ts := newTestServerWithConfig(t, config)
	client := loginClient(t, ts.URL)
	status, payload := getAPI(t, client, ts.URL, nil, "/api/status")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["task_count"] != float64(1) || data["archived_count"] != float64(1) || data["banned_count"] != float64(0) {
		t.Fatalf("status counts = task:%v archived:%v banned:%v", data["task_count"], data["archived_count"], data["banned_count"])
	}
}
