package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qas-poc/quark"
)

// newRunNotifyServer builds a console whose only task is download-only and
// already fully synced: the cloud lists a.mkv, which exists locally. A run
// therefore executes one task with zero transfers and zero event messages —
// exactly the "nothing new" case the run-summary push must cover.
func newRunNotifyServer(t *testing.T, pushConfig string) (*Server, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.mkv"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				"metadata": map[string]any{"_total": 1},
				"data": map[string]any{"list": []map[string]any{
					{"fid": "fid-a", "file_name": "a.mkv", "size": 8},
				}},
			})
		default:
			t.Errorf("unexpected upstream call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	config := fmt.Sprintf(`{
	  "cookie": ["__pus=only"],
	  "webui": {"username": "admin", "password": "test-pass"},
	  "crontab": "",
	  "push_config": %s,
	  "tasklist": [{
	    "taskname": "同步已有",
	    "savepath": "/tv/源目录",
	    "download_only": true,
	    "runweek": [1, 2, 3, 4, 5, 6, 7],
	    "local_download": {"enable": true, "dir": %q}
	  }]
	}`, pushConfig, root)

	instance, ts := newTestServerWithConfig(t, config)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	originalValidator := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() { localRootValidator = originalValidator })
	return instance, ts
}

func runForNotify(t *testing.T, instance *Server, ts *httptest.Server, client *http.Client, write bool) string {
	t.Helper()
	response, body := postJSON(t, client, ts.URL+"/api/run", map[string]any{"tasks": []int{0}, "write": write})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("run = %d: %s", response.StatusCode, body)
	}
	var started struct {
		RunID string `json:"run_id"`
	}
	_ = json.Unmarshal(body, &started)
	return strings.Join(waitRun(t, instance, started.RunID), "\n")
}

func TestRunSummaryPushedWithoutUpdates(t *testing.T) {
	// 默认开启：无更新、无失败事件的正式运行也推一条执行摘要。
	instance, ts := newRunNotifyServer(t, `{"CONSOLE": true}`)
	client := loginClient(t, ts.URL)
	log := runForNotify(t, instance, ts, client, true)
	if !strings.Contains(log, "===============推送通知===============") {
		t.Fatalf("run log missing push section:\n%s", log)
	}
	if !strings.Contains(log, "【夸克自动转存】") || !strings.Contains(log, "执行 1 个任务，0 个文件已转存") {
		t.Fatalf("push body missing run summary:\n%s", log)
	}
	if !strings.Contains(log, "1/1 个渠道推送成功") {
		t.Fatalf("push result missing:\n%s", log)
	}
}

func TestRunSummaryDisabledKeepsEventOnly(t *testing.T) {
	// QUARK_RUN_NOTIFY=false：回到旧行为，无事件就不推。
	instance, ts := newRunNotifyServer(t, `{"CONSOLE": true, "QUARK_RUN_NOTIFY": false}`)
	client := loginClient(t, ts.URL)
	log := runForNotify(t, instance, ts, client, true)
	if strings.Contains(log, "推送通知") || strings.Contains(log, "【夸克自动转存】") {
		t.Fatalf("disabled run must not push:\n%s", log)
	}
}

func TestRunSummaryMergesTaskFailedEvent(t *testing.T) {
	// 同一次运行里的 task_failed 事件和运行摘要合并成一条推送，不再各发一条。
	// 下载到 NAS 缺配置的任务会直接失败，不需要真实的云端请求。
	config := `{
	  "cookie": ["__pus=only"],
	  "webui": {"username": "admin", "password": "test-pass"},
	  "crontab": "",
	  "push_config": {"CONSOLE": true},
	  "tasklist": [{
	    "taskname": "缺配置任务",
	    "download_only": true,
	    "runweek": [1, 2, 3, 4, 5, 6, 7]
	  }]
	}`
	instance, ts := newTestServerWithConfig(t, config)
	client := loginClient(t, ts.URL)
	log := runForNotify(t, instance, ts, client, true)

	if count := strings.Count(log, "===============推送通知==============="); count != 1 {
		t.Fatalf("同一次运行只应推送一次，实际 %d 次:\n%s", count, log)
	}
	if count := strings.Count(log, "【夸克自动转存】任务失败"); count != 1 {
		t.Fatalf("合并标题应为【夸克自动转存】任务失败，实际 %d 次:\n%s", count, log)
	}
	for _, want := range []string{
		"执行 1 个任务，0 个文件已转存，1 个任务失败",
		"—— 任务失败 ——",
		"任务：缺配置任务",
		"原因：仅下载任务缺少「下载到 NAS」配置",
		"1/1 个渠道推送成功",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("合并推送缺少 %q:\n%s", want, log)
		}
	}
}

func TestRunSummarySkippedOnDryRun(t *testing.T) {
	// 演练不推送，即使开关开启。
	instance, ts := newRunNotifyServer(t, `{"CONSOLE": true}`)
	client := loginClient(t, ts.URL)
	log := runForNotify(t, instance, ts, client, false)
	if strings.Contains(log, "推送通知") || strings.Contains(log, "【夸克自动转存】") {
		t.Fatalf("dry run must not push:\n%s", log)
	}
}
