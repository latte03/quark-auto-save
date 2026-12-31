package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"qas-poc/quark"
)

func sendJSONRequest(t *testing.T, client *http.Client, method, url string, payload any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("%s %s: invalid JSON %q", method, url, body)
	}
	return response.StatusCode, decoded
}

func createTaskViaAPI(t *testing.T, client *http.Client, base string, task map[string]any) map[string]any {
	t.Helper()
	status, payload := sendJSONRequest(t, client, http.MethodPost, base+"/api/tasks", map[string]any{"task": task})
	if status != http.StatusOK {
		t.Fatalf("create task = %d: %v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	tasks, _ := data["tasks"].([]any)
	if len(tasks) == 0 {
		t.Fatalf("create task response missing tasks: %v", payload)
	}
	view, _ := tasks[len(tasks)-1].(map[string]any)
	return view
}

func TestRunByTaskIDsResolvesAndRejectsInvalid(t *testing.T) {
	instance, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	watch := createTaskViaAPI(t, client, ts.URL, map[string]any{
		"taskname": "追更剧", "savepath": "/tv",
		"watch": map[string]any{"title": "追更剧"},
	})
	id, _ := watch["id"].(string)
	if id == "" {
		t.Fatalf("watch task has no stable id: %v", watch)
	}
	classic := createTaskViaAPI(t, client, ts.URL, map[string]any{
		"taskname": "经典任务", "shareurl": "https://pan.quark.cn/s/classic", "savepath": "/tv2",
	})
	if classic["id"] != nil && classic["id"] != "" {
		t.Fatalf("classic task unexpectedly has an id: %v", classic["id"])
	}

	status, payload := sendJSONRequest(t, client, http.MethodPost, ts.URL+"/api/run", map[string]any{
		"task_ids": []string{id}, "write": false,
	})
	if status != http.StatusOK {
		t.Fatalf("run by id = %d: %v", status, payload)
	}
	runID, _ := payload["run_id"].(string)
	if runID == "" {
		t.Fatalf("run response missing run_id: %v", payload)
	}
	tasks, _ := payload["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("run response tasks = %v", payload["tasks"])
	}
	hit, _ := tasks[0].(map[string]any)
	if hit["id"] != id || hit["taskname"] != "追更剧" {
		t.Fatalf("resolved task view = %v", hit)
	}
	waitRun(t, instance, runID)

	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"unknown", map[string]any{"task_ids": []string{strings.Repeat("0", 32)}}, "任务 id 无效"},
		{"empty", map[string]any{"task_ids": []string{"  "}}, "任务 id 不能为空"},
		{"both selectors", map[string]any{"task_ids": []string{id}, "tasks": []int{0}}, "不能同时指定"},
		{"inline", map[string]any{"task_ids": []string{id}, "task": map[string]any{
			"taskname": "临时", "savepath": "/tv", "watch": map[string]any{"title": "临时"},
		}}, "不能同时指定"},
	}
	for _, tc := range cases {
		status, payload := sendJSONRequest(t, client, http.MethodPost, ts.URL+"/api/run", tc.body)
		if status != http.StatusBadRequest || !strings.Contains(strings.TrimSpace(jsonText(payload["message"])), tc.want) {
			t.Fatalf("%s: status=%d payload=%v", tc.name, status, payload)
		}
	}

	status, payload = sendJSONRequest(t, client, http.MethodPost, ts.URL+"/api/tasks/0/archive", map[string]any{"archived": true})
	if status != http.StatusOK {
		t.Fatalf("archive = %d: %v", status, payload)
	}
	status, payload = sendJSONRequest(t, client, http.MethodPost, ts.URL+"/api/run", map[string]any{
		"task_ids": []string{id}, "write": false,
	})
	if status != http.StatusBadRequest || !strings.Contains(jsonText(payload["message"]), "已归档") {
		t.Fatalf("archived task by id = %d: %v", status, payload)
	}
}

func jsonText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestResolveRunTaskIDsDropsDuplicatesAndSkipsClassic(t *testing.T) {
	id := strings.Repeat("a", 32)
	tasks := []*quark.Task{{ID: id}, {TaskName: "classic"}}
	indices, err := resolveRunTaskIDs(tasks, []string{id, id})
	if err != nil {
		t.Fatal(err)
	}
	if len(indices) != 1 || indices[0] != 0 {
		t.Fatalf("indices = %v, want [0]", indices)
	}
	if _, err := resolveRunTaskIDs(tasks, []string{strings.Repeat("b", 32)}); err == nil {
		t.Fatal("unknown id must be rejected")
	}
}

func TestDownloadPolicyPatchMergesAndValidates(t *testing.T) {
	config := `{
		"cookie": ["kps=placeholder; sign=placeholder; vcode=placeholder"],
		"webui": {"username": "admin", "password": "test-pass"},
		"crontab": "0 8 * * *",
		"local_download": {"dir": "/downloads", "concurrency": 2, "min_free_gb": 5},
		"tasklist": []
	}`
	instance, ts := newTestServerWithConfig(t, config)
	client := loginClient(t, ts.URL)

	status, payload := sendJSONRequest(t, client, http.MethodPut, ts.URL+"/api/download/policy", map[string]any{
		"rate_limit_mibps": 5.5, "retries": 2,
	})
	if status != http.StatusOK {
		t.Fatalf("policy patch = %d: %v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["rate_limit_mibps"] != 5.5 || data["retries"] != float64(2) || data["same_name"] != "skip" ||
		data["retry_interval_seconds"] != float64(15) {
		t.Fatalf("policy response = %v", data)
	}
	if tz, _ := data["download_timezone"].(string); tz == "" || !strings.Contains(tz, "UTC") {
		t.Fatalf("download_timezone = %v", data["download_timezone"])
	}

	settings := instance.store.LocalDownload()
	if settings.RateLimitMiBPS != 5.5 || settings.Retries != 2 {
		t.Fatalf("stored settings = %+v", settings)
	}
	if settings.Dir != "/downloads" || settings.Concurrency != 2 || settings.MinFreeGB != 5 {
		t.Fatalf("unrelated local_download settings changed: %+v", settings)
	}
	var stored map[string]any
	if err := json.Unmarshal(instance.store.cfg.Raw("local_download"), &stored); err != nil {
		t.Fatal(err)
	}
	if _, exists := stored["download_window"]; exists {
		t.Fatalf("unspecified policy key was materialised: %v", stored)
	}
	if _, exists := stored["same_name"]; exists {
		t.Fatalf("unspecified same_name was materialised: %v", stored)
	}
	policy := instance.downloads.currentDownloadPolicy()
	if policy.RateLimitMiBPS != 5.5 || policy.Retries != 2 || policy.SameName != "skip" {
		t.Fatalf("queue policy = %+v", policy)
	}

	invalid := []map[string]any{
		{"retries": 21},
		{"rate_limit_mibps": 10001},
		{"download_window": "25:00-26:00"},
		{"same_name": "rename"},
		{"retry_interval_seconds": 0},
		{"dir": "/elsewhere"},
		{},
	}
	for _, patch := range invalid {
		status, payload := sendJSONRequest(t, client, http.MethodPut, ts.URL+"/api/download/policy", patch)
		if status != http.StatusBadRequest {
			t.Fatalf("invalid policy %v = %d: %v", patch, status, payload)
		}
	}
	after := instance.store.LocalDownload()
	if after.RateLimitMiBPS != 5.5 || after.Retries != 2 || after.Dir != "/downloads" {
		t.Fatalf("invalid patches changed settings: %+v", after)
	}
}
