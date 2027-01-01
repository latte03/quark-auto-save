package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qas-poc/quark"
	"qas-poc/signin"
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

func TestNoUpdateRunDoesNotPush(t *testing.T) {
	// 没有新增、也没有故障的运行不再发送“任务跑完了”心跳。
	instance, ts := newRunNotifyServer(t, `{"CONSOLE": true}`)
	client := loginClient(t, ts.URL)
	log := runForNotify(t, instance, ts, client, true)
	if strings.Contains(log, "推送通知") || strings.Contains(log, "【夸克自动转存】") {
		t.Fatalf("no-change run pushed a message:\n%s", log)
	}
	if results := instance.notifications.Flush(context.Background()); results != nil {
		t.Fatalf("no-change run queued a digest: %+v", results)
	}
}

func TestRunSummaryDisabledKeepsEventOnly(t *testing.T) {
	// 关闭成功摘要仍然保留实时故障；没有事件时保持静默。
	instance, ts := newRunNotifyServer(t, `{"CONSOLE": true, "QUARK_RUN_NOTIFY": false}`)
	client := loginClient(t, ts.URL)
	log := runForNotify(t, instance, ts, client, true)
	if strings.Contains(log, "推送通知") || strings.Contains(log, "【夸克自动转存】") {
		t.Fatalf("disabled run must not push:\n%s", log)
	}
}

func TestDisabledRunNotifyStillResolvesCleanTaskOutcome(t *testing.T) {
	recorder, encoded := eventChannel(t, nil)
	var push map[string]any
	if err := json.Unmarshal(encoded, &push); err != nil {
		t.Fatal(err)
	}
	push["QUARK_RUN_NOTIFY"] = false
	encoded, err := json.Marshal(push)
	if err != nil {
		t.Fatal(err)
	}
	instance, ts := newRunNotifyServer(t, string(encoded))
	t.Cleanup(instance.FlushNotifications)
	failure := instance.notifications.RecordFailure(
		"task_failed", "task:同步已有", "旧配置", "同步已有", "任务：同步已有\n原因：旧配置",
	)
	if len(failure) != 1 {
		t.Fatalf("seeded failure = %+v", failure)
	}

	client := loginClient(t, ts.URL)
	if log := runForNotify(t, instance, ts, client, true); strings.Contains(log, "推送通知") {
		t.Fatalf("disabled run notify pushed:\n%s", log)
	}
	if results := instance.notifications.Flush(context.Background()); len(results) != 1 ||
		results[0].Err != nil {
		t.Fatalf("recovery digest = %+v", results)
	}
	titles, bodies := recorder.seen()
	if len(titles) != 2 || !strings.Contains(bodies[1], "已恢复（1 项）") ||
		strings.Contains(bodies[1], "转存（") {
		t.Fatalf("clean disabled run recovery = %v / %q", titles, bodies)
	}
	again := instance.notifications.RecordFailure(
		"task_failed", "task:同步已有", "旧配置", "同步已有", "任务：同步已有\n原因：旧配置",
	)
	if len(again) != 1 {
		t.Fatalf("clean disabled run did not resolve incident: %+v", again)
	}
	if seen, _ := recorder.seen(); len(seen) != 3 {
		t.Fatalf("failure pushes = %v", seen)
	}
}

func TestTaskFailedIsImmediateAndDeduplicated(t *testing.T) {
	// 首次故障立即发送；同任务、同原因的后续运行不再重复轰炸。
	// 下载到 NAS 缺配置的任务会直接失败，不需要真实的云端请求。
	recorder, encoded := eventChannel(t, nil)
	config := fmt.Sprintf(`{
	  "cookie": ["__pus=only"],
	  "webui": {"username": "admin", "password": "test-pass"},
	  "crontab": "",
	  "push_config": %s,
	  "tasklist": [{
	    "taskname": "缺配置任务",
	    "download_only": true,
	    "runweek": [1, 2, 3, 4, 5, 6, 7]
	  }]
	}`, encoded)
	instance, ts := newTestServerWithConfig(t, config)
	t.Cleanup(instance.FlushNotifications)
	client := loginClient(t, ts.URL)
	runForNotify(t, instance, ts, client, true)

	titles, bodies := recorder.seen()
	if len(titles) != 1 || titles[0] != "【夸克自动转存】任务失败" {
		t.Fatalf("titles = %v", titles)
	}
	for _, want := range []string{
		"任务：缺配置任务",
		"原因：仅下载任务缺少「下载到 NAS」配置",
	} {
		if !strings.Contains(bodies[0], want) {
			t.Fatalf("failure push missing %q:\n%s", want, bodies[0])
		}
	}

	runForNotify(t, instance, ts, client, true)
	if titles, _ := recorder.seen(); len(titles) != 1 {
		t.Fatalf("same incident pushed again: %v", titles)
	}
	if results := instance.notifications.Flush(context.Background()); results != nil {
		t.Fatalf("failed task was incorrectly queued as success: %+v", results)
	}
}

func TestPersistedShareBanKeepsIncidentActive(t *testing.T) {
	recorder, encoded := eventChannel(t, nil)
	config := fmt.Sprintf(`{
	  "cookie": ["__pus=only"],
	  "webui": {"username": "admin", "password": "test-pass"},
	  "crontab": "",
	  "push_config": %s,
	  "tasklist": [{
	    "taskname": "失效任务",
	    "shareurl": "https://pan.quark.cn/s/abc",
	    "savepath": "/tv",
	    "shareurl_ban": "分享已失效",
	    "runweek": [1, 2, 3, 4, 5, 6, 7]
	  }]
	}`, encoded)
	instance, ts := newTestServerWithConfig(t, config)
	t.Cleanup(instance.FlushNotifications)
	client := loginClient(t, ts.URL)
	var logs []string
	for range 2 {
		logs = append(logs, runForNotify(t, instance, ts, client, true))
	}
	titles, bodies := recorder.seen()
	if len(titles) != 1 || !strings.Contains(bodies[0], "分享已失效") {
		t.Fatalf("persisted ban pushes = %v / %q\n%s", titles, bodies, strings.Join(logs, "\n---\n"))
	}
	if results := instance.notifications.Flush(context.Background()); results != nil {
		t.Fatalf("persisted ban was falsely recovered into digest: %+v", results)
	}
}

func TestSkippedTaskNoticeDoesNotCountAsRecovery(t *testing.T) {
	reasons, successes, held := noticeOutcomes([]quark.Notice{{
		Kind: quark.NoticeSaveSkipped, TaskName: "任务A", Reason: "网络异常：request error",
	}})
	if !held || len(reasons) != 0 || len(successes) != 0 {
		t.Fatalf("held=%v reasons=%v successes=%v", held, reasons, successes)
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

func TestSaveSuccessIsDigestedInsteadOfPushedImmediately(t *testing.T) {
	recorder, encoded := eventChannel(t, nil)
	instance, _ := newRunNotifyServer(t, string(encoded))
	t.Cleanup(instance.FlushNotifications)

	instance.recordSaveSuccess("剧集 A", 3, []string{"E01.mkv", "E02.mkv", "E03.mkv"})
	if titles, _ := recorder.seen(); len(titles) != 0 {
		t.Fatalf("success was pushed immediately: %v", titles)
	}
	results := instance.notifications.Flush(context.Background())
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("digest results = %+v", results)
	}
	titles, bodies := recorder.seen()
	if len(titles) != 1 || !strings.Contains(titles[0], "成功摘要") {
		t.Fatalf("titles = %v", titles)
	}
	for _, want := range []string{"转存（1 个任务，共 3 项）", "剧集 A：3 项", "E01.mkv"} {
		if !strings.Contains(bodies[0], want) {
			t.Fatalf("digest missing %q:\n%s", want, bodies[0])
		}
	}
}

func TestSignSuccessDigestsAndFailureIsImmediateOnce(t *testing.T) {
	recorder, encoded := eventChannel(t, nil)
	instance, _ := newRunNotifyServer(t, string(encoded))
	t.Cleanup(instance.FlushNotifications)

	instance.routeSignResults([]signin.Result{{
		Index: 1, Nickname: "账号甲", Signed: true, Reward: 10 << 20,
	}}, instance.store.Push())
	if titles, _ := recorder.seen(); len(titles) != 0 {
		t.Fatalf("sign success pushed immediately: %v", titles)
	}
	instance.notifications.Flush(context.Background())
	titles, bodies := recorder.seen()
	if len(titles) != 1 || !strings.Contains(titles[0], "成功摘要") ||
		!strings.Contains(bodies[0], "账号甲：+10 MB") {
		t.Fatalf("sign digest = %v / %q", titles, bodies)
	}

	failure := signin.Result{
		Index: 2, ErrorKind: signin.ErrorLogin,
		Err: "cookie 无效", Message: "账号登录失败，cookie无效",
	}
	instance.routeSignResults([]signin.Result{failure}, instance.store.Push())
	instance.routeSignResults([]signin.Result{failure}, instance.store.Push())
	titles, bodies = recorder.seen()
	if len(titles) != 2 || titles[1] != "【夸克自动转存】签到失败" ||
		!strings.Contains(bodies[1], "cookie无效") {
		t.Fatalf("sign failure = %v / %q", titles, bodies)
	}
}

func TestSignIncidentSurvivesAccountReorderByStableKey(t *testing.T) {
	recorder, encoded := eventChannel(t, nil)
	instance, _ := newRunNotifyServer(t, string(encoded))
	t.Cleanup(instance.FlushNotifications)
	push := instance.store.Push()
	failure := signin.Result{
		Index: 2, AccountKey: "acct-a", ErrorKind: signin.ErrorLogin,
		Err: "cookie 无效", Message: "账号登录失败，cookie无效",
	}
	instance.routeSignResults([]signin.Result{failure}, push)
	if seen, _ := recorder.seen(); len(seen) != 1 {
		t.Fatalf("initial sign failure = %v", seen)
	}

	// The account moved from position 2 to position 1. A successful account
	// check must still resolve the same stable account key; "already signed"
	// suppresses the new-success item but reuses this event to report recovery.
	instance.routeSignResults([]signin.Result{{
		Index: 1, AccountKey: "acct-a", Nickname: "账号甲", Active: true, Already: true,
	}}, push)
	if results := instance.notifications.Flush(context.Background()); len(results) != 1 ||
		results[0].Err != nil {
		t.Fatalf("already-signed recovery digest = %+v", results)
	}
	titles, bodies := recorder.seen()
	if len(titles) != 2 || !strings.Contains(bodies[1], "已恢复（1 项）") ||
		!strings.Contains(bodies[1], "签到失败") || strings.Contains(bodies[1], "签到（") {
		t.Fatalf("already-signed recovery = %v / %q", titles, bodies)
	}

	failure.Index = 3
	instance.routeSignResults([]signin.Result{failure}, push)
	if seen, _ := recorder.seen(); len(seen) != 3 {
		t.Fatalf("resolved sign failure did not alert again: %v", seen)
	}
}

func TestSignLoginCheckDoesNotClearUnprovenProgressFailure(t *testing.T) {
	recorder, encoded := eventChannel(t, nil)
	instance, _ := newRunNotifyServer(t, string(encoded))
	t.Cleanup(instance.FlushNotifications)
	push := instance.store.Push()
	failure := signin.Result{
		Index: 1, AccountKey: "acct-b", ErrorKind: signin.ErrorProgress,
		Err: "progress unavailable", Message: "签到进度读取失败",
	}
	instance.routeSignResults([]signin.Result{failure}, push)
	if seen, _ := recorder.seen(); len(seen) != 1 {
		t.Fatalf("initial progress failure = %v", seen)
	}

	// Account verification alone does not run the growth check when mobile
	// parameters are absent, so it cannot prove a progress failure recovered.
	instance.routeSignResults([]signin.Result{{
		Index: 1, AccountKey: "acct-b", Nickname: "账号乙", Active: true,
	}}, push)
	instance.routeSignResults([]signin.Result{failure}, push)
	if seen, _ := recorder.seen(); len(seen) != 1 {
		t.Fatalf("login-only success cleared progress failure: %v", seen)
	}

	instance.routeSignResults([]signin.Result{{
		Index: 1, AccountKey: "acct-b", Nickname: "账号乙", Active: true, Already: true,
	}}, push)
	if results := instance.notifications.Flush(context.Background()); len(results) != 1 ||
		results[0].Err != nil {
		t.Fatalf("proven progress recovery digest = %+v", results)
	}
	titles, bodies := recorder.seen()
	if len(titles) != 2 || !strings.Contains(bodies[1], "已恢复（1 项）") {
		t.Fatalf("progress recovery = %v / %q", titles, bodies)
	}
}

func TestSignLaterStageFailureResolvesProvenEarlierIncidents(t *testing.T) {
	recorder, encoded := eventChannel(t, nil)
	instance, _ := newRunNotifyServer(t, string(encoded))
	t.Cleanup(instance.FlushNotifications)
	push := instance.store.Push()

	loginFailure := signin.Result{
		Index: 1, AccountKey: "acct-c", ErrorKind: signin.ErrorLogin,
		Err: "cookie 无效", Message: "账号登录失败，cookie无效",
	}
	instance.routeSignResults([]signin.Result{loginFailure}, push)
	progressFailure := signin.Result{
		Index: 1, AccountKey: "acct-c", ErrorKind: signin.ErrorProgress,
		Err: "progress unavailable", Message: "签到进度读取失败",
	}
	instance.routeSignResults([]signin.Result{progressFailure}, push)
	if seen, _ := recorder.seen(); len(seen) != 2 ||
		seen[1] != "【夸克自动转存】签到失败" {
		t.Fatalf("progress failure was not immediate: %v", seen)
	}

	// Progress ran only after account verification, so the previous login
	// incident is resolved. A later login regression must therefore alert again
	// instead of being swallowed by the stale login incident.
	instance.routeSignResults([]signin.Result{loginFailure}, push)
	if seen, _ := recorder.seen(); len(seen) != 3 {
		t.Fatalf("login regression after proven recovery was deduplicated: %v", seen)
	}
	if results := instance.notifications.Flush(context.Background()); len(results) != 1 ||
		results[0].Err != nil {
		t.Fatalf("sign recovery digest = %+v", results)
	}
	titles, bodies := recorder.seen()
	if len(titles) != 4 || !strings.Contains(bodies[3], "已恢复（1 项）") {
		t.Fatalf("proven login recovery = %v / %q", titles, bodies)
	}

	instance.routeSignResults([]signin.Result{progressFailure}, push)
	if seen, _ := recorder.seen(); len(seen) != 4 {
		t.Fatalf("active progress incident was not deduplicated: %v", seen)
	}
	signFailure := signin.Result{
		Index: 1, AccountKey: "acct-c", ErrorKind: signin.ErrorSign,
		Err: "reward unavailable", Message: "签到失败",
	}
	instance.routeSignResults([]signin.Result{signFailure}, push)
	if seen, _ := recorder.seen(); len(seen) != 5 {
		t.Fatalf("sign-stage failure was not immediate: %v", seen)
	}
	instance.routeSignResults([]signin.Result{progressFailure}, push)
	if seen, _ := recorder.seen(); len(seen) != 6 {
		t.Fatalf("progress regression after proven recovery was deduplicated: %v", seen)
	}
	instance.routeSignResults([]signin.Result{loginFailure}, push)
	if seen, _ := recorder.seen(); len(seen) != 7 {
		t.Fatalf("login regression after proven recovery was deduplicated: %v", seen)
	}
}
