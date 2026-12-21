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
