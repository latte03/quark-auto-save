package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"qas-poc/quark"
)

// ---------- task field validation (P2-1) ----------

func putTask(t *testing.T, client *http.Client, url string, task map[string]any) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"task": task})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPut, url, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	return response, body
}

// decodeMessage reads the Chinese error message out of a failure body; checking
// the raw JSON would have to deal with the escaped quotes around a bad value.
func decodeMessage(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode error body %s: %v", body, err)
	}
	return payload.Message
}

// TestTaskRejectsUnknownVerifyRefresh is the save-time contract of P0-4 +
// P2-1: the API refuses an unknown mode (hash included) and lists what it can
// store, while the silent normalization stays for old config files.
func TestTaskRejectsUnknownVerifyRefresh(t *testing.T) {
	_, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	base := map[string]any{
		"taskname": "校验",
		"shareurl": "https://pan.quark.cn/s/abc",
		"savepath": "/tv/verify",
	}

	cases := []struct {
		name    string
		field   string
		value   string
		wantAll []string
	}{
		{"verify 未知取值", "verify", "sha256", []string{"verify", `"name"`, `"size"`}},
		{"verify=hash 已驳回", "verify", "hash", []string{"hash", "md5/sha"}},
		{"refresh 未知取值", "refresh", "always", []string{"refresh", `"missing"`, `"update"`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task := map[string]any{}
			for key, value := range base {
				task[key] = value
			}
			task[c.field] = c.value
			response, body := postJSON(t, client, ts.URL+"/api/tasks", map[string]any{"task": task})
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("create with %s=%q = %d, want 400: %s", c.field, c.value, response.StatusCode, body)
			}
			text := decodeMessage(t, body)
			for _, want := range c.wantAll {
				if !strings.Contains(text, want) {
					t.Fatalf("error %s does not mention %q", text, want)
				}
			}
		})
	}

	// A valid pair is stored as-is, and PUT rejects an unknown value the same way.
	response, body := postJSON(t, client, ts.URL+"/api/tasks", map[string]any{"task": map[string]any{
		"taskname": "校验", "shareurl": "https://pan.quark.cn/s/abc", "savepath": "/tv/verify",
		"verify": "size", "refresh": "update",
	}})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("valid verify/refresh = %d: %s", response.StatusCode, body)
	}
	stored := map[string]any{
		"taskname": "校验", "shareurl": "https://pan.quark.cn/s/abc", "savepath": "/tv/verify",
		"verify": "hash",
	}
	response, body = putTask(t, client, ts.URL+"/api/tasks/0", stored)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("update with verify=hash = %d, want 400: %s", response.StatusCode, body)
	}
}

// TestTaskEpisodesValidationAndRoundTrip covers the episodes field end to end:
// strict parsing on save, the normalized string kept verbatim, and an absent
// field staying absent.
func TestTaskEpisodesValidationAndRoundTrip(t *testing.T) {
	instance, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	create := func(episodes string) (*http.Response, []byte) {
		return postJSON(t, client, ts.URL+"/api/tasks", map[string]any{"task": map[string]any{
			"taskname": "集号", "shareurl": "https://pan.quark.cn/s/abc", "savepath": "/tv/episodes",
			"episodes": episodes,
		}})
	}

	for _, c := range []struct {
		episodes string
		want     []string
	}{
		{"abc", []string{"episodes", "第 1 段", `"abc"`}},
		{"11,30-10", []string{"第 2 段", "起点大于终点"}},
		{"0", []string{"超出范围"}},
		{"10000", []string{"超出范围"}},
		{"11,,17", []string{"第 2 段", "为空"}},
	} {
		t.Run(c.episodes, func(t *testing.T) {
			response, body := create(c.episodes)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("episodes=%q = %d, want 400: %s", c.episodes, response.StatusCode, body)
			}
			message := decodeMessage(t, body)
			for _, want := range c.want {
				if !strings.Contains(message, want) {
					t.Fatalf("error %s does not mention %q", message, want)
				}
			}
		})
	}

	response, body := create("11,17,18,24-51")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("valid episodes = %d: %s", response.StatusCode, body)
	}
	list, err := client.Get(ts.URL + "/api/tasks")
	if err != nil {
		t.Fatal(err)
	}
	defer list.Body.Close()
	var payload struct {
		Data struct {
			Tasks []map[string]any `json:"tasks"`
		} `json:"data"`
	}
	if err := json.NewDecoder(list.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if got := payload.Data.Tasks[0]["episodes"]; got != "11,17,18,24-51" {
		t.Fatalf("episodes view = %v", got)
	}
	if tasks := instance.store.Snapshot().Tasks; len(tasks) != 1 || tasks[0].Episodes != "11,17,18,24-51" {
		t.Fatalf("stored tasks = %#v", tasks)
	}

	// A task saved without episodes keeps the key out of config.json.
	response, body = postJSON(t, client, ts.URL+"/api/tasks", map[string]any{"task": map[string]any{
		"taskname": "无集号", "shareurl": "https://pan.quark.cn/s/abc", "savepath": "/tv/plain",
	}})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("plain create = %d: %s", response.StatusCode, body)
	}
	final, err := client.Get(ts.URL + "/api/tasks")
	if err != nil {
		t.Fatal(err)
	}
	defer final.Body.Close()
	raw, err := io.ReadAll(final.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), `"episodes"`) != 1 {
		t.Fatalf("episodes key leaked into the plain task: %s", raw)
	}
}

// ---------- upgrade (P2-1) ----------

// upgradeUpstream fakes the Quark endpoints the share pipeline touches: share
// token/detail, destination lookup, directory listing, save, task polling and
// rename. It records what the run actually transferred.
type upgradeUpstream struct {
	mu       sync.Mutex
	share    []map[string]any
	saveTo   string
	dest     []map[string]any
	saves    []string
	deleted  []string
	savedTop []string
	renames  []string
	lists    int
}

const upgradeDestFID = "fid-dest"

func newUpgradeUpstream() *upgradeUpstream {
	return &upgradeUpstream{
		share: []map[string]any{
			{"fid": "sf-1", "share_fid_token": "tok-1", "file_name": "新源.S01E01.mkv", "size": 100},
			{"fid": "sf-2", "share_fid_token": "tok-2", "file_name": "新源.S01E02.mkv", "size": 200},
		},
	}
}

func (u *upgradeUpstream) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/share/sharepage/token":
			writeUpstream(t, w, map[string]any{"stoken": "fake-stoken", "title": "新源"})
		case r.Method == http.MethodGet && r.URL.Path == "/1/clouddrive/share/sharepage/detail":
			u.mu.Lock()
			list := append([]map[string]any(nil), u.share...)
			u.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"metadata": map[string]any{"_total": len(list)},
				"data":     map[string]any{"title": "新源", "list": list},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/file/info/path_list":
			var body struct {
				FilePaths []string `json:"file_path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			items := make([]map[string]string, 0, len(body.FilePaths))
			for _, path := range body.FilePaths {
				u.mu.Lock()
				want := u.saveTo
				u.mu.Unlock()
				if path == want {
					items = append(items, map[string]string{"file_path": path, "fid": upgradeDestFID})
				}
			}
			writeUpstream(t, w, items)
		case r.Method == http.MethodGet && r.URL.Path == "/1/clouddrive/file/sort":
			u.mu.Lock()
			u.lists++
			dest := append([]map[string]any(nil), u.dest...)
			u.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"metadata": map[string]any{"_total": len(dest)},
				"data":     map[string]any{"list": dest},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/share/sharepage/save":
			var body struct {
				FIDList      []string `json:"fid_list"`
				FIDTokenList []string `json:"fid_token_list"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			u.mu.Lock()
			u.saves = append(u.saves, body.FIDList...)
			u.savedTop = u.savedTop[:0]
			for index := range body.FIDList {
				u.savedTop = append(u.savedTop, fmt.Sprintf("top-%d", index+1))
			}
			u.mu.Unlock()
			writeUpstream(t, w, map[string]any{"task_id": "task-upgrade"})
		case r.Method == http.MethodGet && r.URL.Path == "/1/clouddrive/task":
			u.mu.Lock()
			top := append([]string(nil), u.savedTop...)
			u.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"data": map[string]any{"status": 2, "save_as": map[string]any{"save_as_top_fids": top}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/file/rename":
			var body struct {
				FID      string `json:"fid"`
				FileName string `json:"file_name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			u.mu.Lock()
			u.renames = append(u.renames, body.FileName)
			u.mu.Unlock()
			writeUpstream(t, w, map[string]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/file/delete":
			var body struct {
				FileList []string `json:"filelist"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			u.mu.Lock()
			u.deleted = append(u.deleted, body.FileList...)
			u.mu.Unlock()
			writeUpstream(t, w, map[string]any{"task_id": "task-delete"})
		case r.Method == http.MethodGet && r.URL.Path == "/1/clouddrive/file/recycle/list":
			u.mu.Lock()
			records := make([]map[string]string, 0, len(u.deleted))
			for _, fid := range u.deleted {
				records = append(records, map[string]string{"record_id": "record-" + fid, "fid": fid})
			}
			u.mu.Unlock()
			writeUpstream(t, w, map[string]any{"list": records})
		case r.Method == http.MethodPost && r.URL.Path == "/1/clouddrive/file/recycle/remove":
			writeUpstream(t, w, map[string]any{})
		default:
			t.Errorf("unexpected upstream call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
}

func writeUpstream(t *testing.T, w http.ResponseWriter, data any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 0, "data": data}); err != nil {
		t.Errorf("encode upstream body: %v", err)
	}
}

// newUpgradeServer builds a console with a normal task and a download-only task.
// The normal task carries an expired enddate: an upgrade must still run it.
// templateExtra is appended to the normal task's JSON.
func newUpgradeServer(t *testing.T, templateExtra string) (*Server, *httptest.Server, *upgradeUpstream) {
	t.Helper()
	upstream := newUpgradeUpstream()
	upstream.saveTo = "/tv/剧"
	server := httptest.NewServer(upstream.handler(t))
	t.Cleanup(server.Close)

	config := fmt.Sprintf(`{
	  "cookie": ["kps=placeholder; sign=placeholder; vcode=placeholder"],
	  "webui": {"username": "admin", "password": "test-pass"},
	  "crontab": "",
	  "tasklist": [{
	    "taskname": "剧集",
	    "shareurl": "https://pan.quark.cn/s/oldshare",
	    "savepath": "/tv/剧",
	    "pattern": "新源.*",
	    "replace": "剧集.S01E{E}.mkv",
	    "runweek": [1, 2, 3],
	    "enddate": "2020-01-01"%s
	  }, {
	    "taskname": "仅下载",
	    "savepath": "/tv/源目录",
	    "download_only": true,
	    "local_download": {"enable": true, "dir": "/vol1/media"}
	  }]
	}`, templateExtra)

	instance, ts := newTestServerWithConfig(t, config)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(server.URL, server.URL)
		return client
	}
	return instance, ts, upstream
}

type upgradePayload struct {
	RunID    string         `json:"run_id"`
	Planned  int            `json:"planned"`
	Replace  bool           `json:"replace"`
	Replaces []string       `json:"replaces"`
	Plan     []string       `json:"plan"`
	Episodes string         `json:"episodes"`
	Task     map[string]any `json:"task"`
	Message  string         `json:"message"`
}

func postUpgrade(t *testing.T, client *http.Client, url string, body map[string]any) (*http.Response, []byte) {
	t.Helper()
	return postJSON(t, client, url, body)
}

// TestTaskUpgradeRunsTemporaryTaskWithOverwrite pins the endpoint contract: a
// temporary task (never stored) is built from the task at index, episodes are
// overridden, overwrite is on, the run reports the planned count, and the task
// table keeps the original share.
func TestTaskUpgradeRunsTemporaryTaskWithOverwrite(t *testing.T) {
	instance, ts, upstream := newUpgradeServer(t, "")
	client := loginClient(t, ts.URL)

	response, body := postUpgrade(t, client, ts.URL+"/api/tasks/0/upgrade", map[string]any{
		"shareurl": "https://pan.quark.cn/s/newshare",
		"episodes": "2",
		"confirm":  true,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("upgrade = %d: %s", response.StatusCode, body)
	}
	var payload upgradePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.RunID == "" {
		t.Fatalf("upgrade returned no run_id: %s", body)
	}
	if payload.Planned != 1 {
		t.Fatalf("planned = %d, want 1（episodes=2 只挑第 2 集）", payload.Planned)
	}
	if payload.Episodes != "2" {
		t.Fatalf("episodes echo = %q", payload.Episodes)
	}
	if got := payload.Task["shareurl"]; got != "https://pan.quark.cn/s/newshare" {
		t.Fatalf("temp task shareurl = %v", got)
	}
	local, _ := payload.Task["local_download"].(map[string]any)
	if local == nil || local["overwrite"] != true {
		t.Fatalf("temp task local_download = %#v, want overwrite=true", payload.Task["local_download"])
	}
	// resave stays off by default: this upgrade only fills the gaps.
	if payload.Replace || payload.Task["resave"] != nil || len(payload.Plan) != 0 {
		t.Fatalf("default upgrade must not replace: replace=%v resave=%v plan=%v",
			payload.Replace, payload.Task["resave"], payload.Plan)
	}

	log := strings.Join(waitRun(t, instance, payload.RunID), "\n")
	for _, want := range []string{
		"临时任务：执行后不写入任务列表",
		"任务名称: 剧集",
		"按 episodes 过滤：保留 1，剔除 1",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("run log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "任务不在运行周期内") {
		t.Fatalf("upgrade inherited the template's enddate:\n%s", log)
	}

	upstream.mu.Lock()
	renames := append([]string(nil), upstream.renames...)
	saves := append([]string(nil), upstream.saves...)
	upstream.mu.Unlock()
	if strings.Join(renames, ",") != "剧集.S01E02.mkv" {
		t.Fatalf("renames = %v, want only episode 2", renames)
	}
	if len(saves) != 1 || saves[0] != "sf-2" {
		t.Fatalf("saves = %v, want only sf-2", saves)
	}

	// The task table is untouched: same share, still no episodes field.
	tasks := instance.store.Snapshot().Tasks
	if len(tasks) != 2 {
		t.Fatalf("task count = %d", len(tasks))
	}
	if tasks[0].ShareURL != "https://pan.quark.cn/s/oldshare" || tasks[0].Episodes != "" {
		t.Fatalf("stored task was modified: %#v", tasks[0])
	}
}

// seedUpgradeDest puts one already-transferred episode into the fake
// destination: 剧集.S01E02.mkv with fid old-2.
func seedUpgradeDest(upstream *upgradeUpstream) {
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	upstream.dest = []map[string]any{{"fid": "old-2", "file_name": "剧集.S01E02.mkv", "size": 90}}
}

// TestTaskUpgradeWithoutReplaceSkipsExistingEpisodes documents the default: an
// episode already sitting in the destination is skipped, so the endpoint only
// fills gaps unless replace is asked for.
func TestTaskUpgradeWithoutReplaceSkipsExistingEpisodes(t *testing.T) {
	_, ts, upstream := newUpgradeServer(t, "")
	seedUpgradeDest(upstream)
	client := loginClient(t, ts.URL)

	response, body := postUpgrade(t, client, ts.URL+"/api/tasks/0/upgrade", map[string]any{
		"episodes": "2",
		"confirm":  true,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("upgrade = %d: %s", response.StatusCode, body)
	}
	var payload upgradePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Planned != 0 {
		t.Fatalf("planned = %d, want 0（不 replace 就不碰已存在的集）", payload.Planned)
	}
	upstream.mu.Lock()
	deleted := append([]string(nil), upstream.deleted...)
	upstream.mu.Unlock()
	if len(deleted) != 0 {
		t.Fatalf("default upgrade deleted %v", deleted)
	}
}

// TestTaskUpgradeReplaceResavesExistingEpisode is the P2-1 upgrade purpose: the
// same episode is replaced by a copy from another share, so the old cloud file is
// deleted once and the episode is transferred again.
func TestTaskUpgradeReplaceResavesExistingEpisode(t *testing.T) {
	instance, ts, upstream := newUpgradeServer(t, "")
	seedUpgradeDest(upstream)
	client := loginClient(t, ts.URL)

	response, body := postUpgrade(t, client, ts.URL+"/api/tasks/0/upgrade", map[string]any{
		"episodes": "2",
		"replace":  true,
		"confirm":  true,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("upgrade = %d: %s", response.StatusCode, body)
	}
	var payload upgradePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Replace || payload.Task["resave"] != true {
		t.Fatalf("temp task must resave: replace=%v resave=%v", payload.Replace, payload.Task["resave"])
	}
	if payload.Planned != 1 {
		t.Fatalf("planned = %d, want 1", payload.Planned)
	}
	if len(payload.Replaces) != 1 || payload.Replaces[0] != "剧集.S01E02.mkv" {
		t.Fatalf("replaces = %v", payload.Replaces)
	}
	// 演练计划里能看到"将删除并重存"的那一行。
	if len(payload.Plan) != 1 || payload.Plan[0] != "（演练）将删除并重存 剧集.S01E02.mkv" {
		t.Fatalf("plan = %v", payload.Plan)
	}

	log := strings.Join(waitRun(t, instance, payload.RunID), "\n")
	for _, want := range []string{
		"重存：删除 剧集.S01E02.mkv（旧 old-2）",
		"按 episodes 过滤：保留 1，剔除 1",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("run log missing %q:\n%s", want, log)
		}
	}

	// 删除是正式运行（异步）里发生的，所以等运行结束再断言。
	upstream.mu.Lock()
	deleted := append([]string(nil), upstream.deleted...)
	upstream.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != "old-2" {
		t.Fatalf("deleted = %v, want [old-2]", deleted)
	}

	// The task table still has no resave flag: the switch belonged to this run.
	if tasks := instance.store.Snapshot().Tasks; tasks[0].Resave {
		t.Fatalf("stored task picked up resave: %#v", tasks[0])
	}
}

// TestTaskUpgradeKeepsTemplateEpisodes covers the default: without an episodes
// override the task's own filter applies.
func TestTaskUpgradeKeepsTemplateEpisodes(t *testing.T) {
	instance, ts, _ := newUpgradeServer(t, `,"episodes":"1"`)
	client := loginClient(t, ts.URL)

	response, body := postUpgrade(t, client, ts.URL+"/api/tasks/0/upgrade", map[string]any{"confirm": true})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("upgrade = %d: %s", response.StatusCode, body)
	}
	var payload upgradePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Episodes != "1" || payload.Planned != 1 {
		t.Fatalf("episodes/planned = %q/%d", payload.Episodes, payload.Planned)
	}
	// The template's own share is the default shareurl.
	if got := payload.Task["shareurl"]; got != "https://pan.quark.cn/s/oldshare" {
		t.Fatalf("temp task shareurl = %v", got)
	}
	waitRun(t, instance, payload.RunID)
}

// TestTaskUpgradeRejectsUnsupportedRequests covers the four documented refusals.
func TestTaskUpgradeRejectsUnsupportedRequests(t *testing.T) {
	_, ts, _ := newUpgradeServer(t, "")
	client := loginClient(t, ts.URL)
	cases := []struct {
		name string
		url  string
		body map[string]any
		want []string
	}{
		{
			"max_bitrate 未实现",
			"/api/tasks/0/upgrade",
			map[string]any{"confirm": true, "strategy": "max_bitrate"},
			[]string{"max_bitrate", "P2-2", "episodes"},
		},
		{
			"未知 strategy",
			"/api/tasks/0/upgrade",
			map[string]any{"confirm": true, "strategy": "fastest"},
			[]string{"strategy", `"fastest"`},
		},
		{
			"缺少 confirm",
			"/api/tasks/0/upgrade",
			map[string]any{"episodes": "1"},
			[]string{"confirm=true"},
		},
		{
			"序号越界",
			"/api/tasks/9/upgrade",
			map[string]any{"confirm": true},
			[]string{"任务序号无效"},
		},
		{
			"仅下载任务没有分享",
			"/api/tasks/1/upgrade",
			map[string]any{"confirm": true},
			[]string{"仅下载任务"},
		},
		{
			"非法 episodes",
			"/api/tasks/0/upgrade",
			map[string]any{"confirm": true, "episodes": "11,abc"},
			[]string{"第 2 段", `"abc"`},
		},
		{
			"replace 缺 episodes",
			"/api/tasks/0/upgrade",
			map[string]any{"confirm": true, "replace": true},
			[]string{"replace=true", "episodes", "整库重存"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			response, body := postUpgrade(t, client, ts.URL+c.url, c.body)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s = %d, want 400: %s", c.name, response.StatusCode, body)
			}
			message := decodeMessage(t, body)
			for _, want := range c.want {
				if !strings.Contains(message, want) {
					t.Fatalf("error %s does not mention %q", message, want)
				}
			}
		})
	}

	// 空 body 应当报"缺 confirm"，而不是"请求格式错误"。
	response, err := client.Post(ts.URL+"/api/tasks/0/upgrade", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(decodeMessage(t, raw), "confirm=true") {
		t.Fatalf("empty body = %d: %s", response.StatusCode, raw)
	}
}

// ---------- 队列优先级 (P1-1) ----------

// TestValidateTaskPriorityValues pins the write-path rule of P1-1: an empty
// priority stays empty (so an old config keeps its bytes), a known value is
// canonicalized, and anything else is rejected instead of silently becoming
// normal.
func TestValidateTaskPriorityValues(t *testing.T) {
	cases := []struct {
		input string
		want  string
		bad   bool
	}{
		{"", "", false},
		{"high", "high", false},
		{"HIGH", "high", false},
		{"  normal  ", "normal", false},
		{"low", "low", false},
		{"urgent", "", true},
		{"high2", "", true},
	}
	for _, tc := range cases {
		task := &quark.Task{
			TaskName: "优先级",
			SavePath: "/tv/优先级",
			ShareURL: "https://pan.quark.cn/s/abc",
			Priority: tc.input,
		}
		err := validateTask(task)
		if tc.bad {
			if err == nil || !strings.Contains(err.Error(), "priority") {
				t.Fatalf("priority=%q 没有被拒绝：%v", tc.input, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("priority=%q 被拒：%v", tc.input, err)
		}
		if task.Priority != tc.want {
			t.Fatalf("priority=%q 规范化后 = %q，want %q", tc.input, task.Priority, tc.want)
		}
	}
}

// TestTaskPrioritySaveValidation covers the two API entry points that share
// validateTask: saving a task and the inline task of POST /api/run.
func TestTaskPrioritySaveValidation(t *testing.T) {
	instance, ts := newTestServer(t)
	client := loginClient(t, ts.URL)

	task := func(priority string) map[string]any {
		payload := map[string]any{
			"taskname": "优先级",
			"shareurl": "https://pan.quark.cn/s/abc",
			"savepath": "/tv/优先级",
			"runweek":  []int{1, 2, 3, 4, 5, 6, 7},
		}
		if priority != "" {
			payload["priority"] = priority
		}
		return payload
	}

	// 未知值在保存时 400 并列出合法值，不是悄悄降级成 normal。
	response, body := postJSON(t, client, ts.URL+"/api/tasks", map[string]any{"task": task("urgent")})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 priority 状态 = %d：%s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "priority") || !strings.Contains(string(body), "high / normal / low") {
		t.Fatalf("错误信息没有列出合法值：%s", body)
	}

	// 没选优先级的任务不能长出 priority 键（旧配置字节不变）。
	response, body = postJSON(t, client, ts.URL+"/api/tasks", map[string]any{"task": task("")})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("无 priority 的任务保存失败 = %d：%s", response.StatusCode, body)
	}
	configBytes, err := os.ReadFile(instance.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configBytes), `"priority"`) {
		t.Fatalf("未设置优先级却写入了 priority 键：\n%s", configBytes)
	}

	// 合法值存成规范形式，任务列表里能看到。
	response, body = postJSON(t, client, ts.URL+"/api/tasks", map[string]any{"task": task("HIGH")})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("合法 priority 被拒 = %d：%s", response.StatusCode, body)
	}
	var payload struct {
		Data struct {
			Tasks []map[string]any `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("任务列表不是合法 JSON: %v", err)
	}
	if len(payload.Data.Tasks) != 2 {
		t.Fatalf("任务数 = %d，want 2", len(payload.Data.Tasks))
	}
	if got := payload.Data.Tasks[1]["priority"]; got != "high" {
		t.Fatalf("保存后的 priority = %v，want high", got)
	}
	if _, ok := payload.Data.Tasks[0]["priority"]; ok {
		t.Fatalf("没设优先级的任务不应带 priority 键：%+v", payload.Data.Tasks[0])
	}

	// POST /api/run 的 inline 临时任务走同一套校验。
	response, body = postJSON(t, client, ts.URL+"/api/run", map[string]any{"task": task("urgent"), "write": false})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("inline 非法 priority 状态 = %d：%s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "high / normal / low") {
		t.Fatalf("inline 错误信息没有列出合法值：%s", body)
	}
}
