package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"qas-poc/quark"
)

func TestWatchAPICreateIgnoresIDAndUpdateKeepsStableID(t *testing.T) {
	instance, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	request := func(method, path string, task map[string]any) (int, []map[string]any) {
		body, _ := json.Marshal(map[string]any{"task": task})
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var payload struct {
			Data struct {
				Tasks []map[string]any `json:"tasks"`
			} `json:"data"`
		}
		_ = json.NewDecoder(response.Body).Decode(&payload)
		return response.StatusCode, payload.Data.Tasks
	}

	status, views := request(http.MethodPost, "/api/tasks", map[string]any{
		"id": strings.Repeat("f", 32), "taskname": "天赋", "savepath": "/tv",
		"watch": map[string]any{"title": "天赋", "year": "2026"},
		"watch_state": map[string]any{
			"status": "ok", "planned": []string{"S01E01"},
		},
	})
	if status != http.StatusOK || len(views) != 1 {
		t.Fatalf("create status=%d views=%v", status, views)
	}
	id, _ := views[0]["id"].(string)
	if !validWatchTaskID(id) || id == strings.Repeat("f", 32) {
		t.Fatalf("generated id = %q", id)
	}
	if _, exists := views[0]["watch_state"]; !exists {
		t.Fatal("task view is missing derived watch_state")
	}
	for _, task := range instance.store.Tasks() {
		raw, _ := json.Marshal(task)
		if strings.Contains(string(raw), "watch_state") {
			t.Fatal("derived watch_state entered persisted config")
		}
	}

	status, _ = request(http.MethodPut, "/api/tasks/0", map[string]any{
		"taskname": "改名", "savepath": "/tv", "id": strings.Repeat("e", 32),
		"watch": map[string]any{"title": "天赋"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("changing id status = %d, want 400", status)
	}
	status, views = request(http.MethodPut, "/api/tasks/0", map[string]any{
		"taskname": "改名", "savepath": "/tv",
		"watch": map[string]any{"title": "天赋"},
	})
	if status != http.StatusOK || len(views) != 1 || views[0]["id"] != id {
		t.Fatalf("update status=%d views=%v", status, views)
	}
}

func TestWatchIdentityUpdatePreservesLastAndClearsOnlyAliases(t *testing.T) {
	instance, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	request := func(method, path string, task map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"task": task})
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var payload struct {
			Data struct {
				Tasks []map[string]any `json:"tasks"`
			} `json:"data"`
		}
		if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || len(payload.Data.Tasks) != 1 {
			t.Fatalf("%s %s = %d, tasks=%v", method, path, response.StatusCode, payload.Data.Tasks)
		}
		return payload.Data.Tasks[0]
	}

	view := request(http.MethodPost, "/api/tasks", map[string]any{
		"taskname": "任务名", "savepath": "/tv",
		"watch": map[string]any{"title": "天赋", "year": "2026"},
	})
	id, _ := view["id"].(string)
	oldIdentity := (&quark.Task{
		TaskName: "任务名", Watch: &quark.WatchSpec{Title: "天赋", Year: "2026"},
	}).Watch.EffectiveIdentity("任务名")
	instance.watchState.SaveSuccess(id, oldIdentity, watchSummary{Status: "ok"}, map[string]string{
		"D20261226": "S01E01",
	}, "episode")
	instance.watchState.AddSaved(id, map[string]any{"fid": "fid-1", "file": "old.mp4"})

	view = request(http.MethodPut, "/api/tasks/0", map[string]any{
		"id": id, "taskname": "新任务名", "savepath": "/tv",
		"watch": map[string]any{"title": "天赋", "year": "2026"},
	})
	state := instance.watchState.Summary(id)
	aliases, _ := instance.watchState.Alignment(id, oldIdentity)
	if state.Status != "ok" || aliases["D20261226"] != "S01E01" {
		t.Fatalf("explicit title rename lost aliases: state=%+v aliases=%v view=%v", state, aliases, view)
	}

	request(http.MethodPut, "/api/tasks/0", map[string]any{
		"id": id, "taskname": "新任务名", "savepath": "/tv",
		"watch": map[string]any{"title": "新片名", "year": "2026"},
	})
	newIdentity := (&quark.Task{
		TaskName: "新任务名", Watch: &quark.WatchSpec{Title: "新片名", Year: "2026"},
	}).Watch.EffectiveIdentity("新任务名")
	aliases, _ = instance.watchState.Alignment(id, newIdentity)
	state = instance.watchState.Summary(id)
	if len(aliases) != 0 || instance.watchState.Identity(id) != newIdentity ||
		state.Status != "ok" || instance.watchState.data.Tasks[id].Saved == nil {
		t.Fatalf("identity change state=%+v aliases=%v", state, aliases)
	}

	instance.watchState.SyncIdentity(id, oldIdentity, "sha256:stale")
	if got := instance.watchState.Identity(id); got != newIdentity {
		t.Fatalf("stale identity sync rolled state back to %s", got)
	}
}

func TestWatchConcurrentIdentityUpdatesMatchPersistedTask(t *testing.T) {
	instance, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	createBody, _ := json.Marshal(map[string]any{"task": map[string]any{
		"taskname": "并发任务", "savepath": "/tv",
		"watch": map[string]any{"title": "初始片名", "year": "2026"},
	}})
	response, err := client.Post(ts.URL+"/api/tasks", "application/json", bytes.NewReader(createBody))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("create status = %d", response.StatusCode)
	}
	id := instance.store.Tasks()[0].ID

	const updates = 8
	var wait sync.WaitGroup
	errs := make(chan error, updates)
	for index := 0; index < updates; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			body, _ := json.Marshal(map[string]any{"task": map[string]any{
				"id": id, "taskname": "并发任务", "savepath": "/tv",
				"watch": map[string]any{
					"title": "片名-" + strconv.Itoa(index), "year": "2026",
				},
			}})
			request, requestErr := http.NewRequest(
				http.MethodPut, ts.URL+"/api/tasks/0", bytes.NewReader(body),
			)
			if requestErr == nil {
				request.Header.Set("Content-Type", "application/json")
			}
			var response *http.Response
			if requestErr == nil {
				response, requestErr = client.Do(request)
			}
			if requestErr == nil {
				defer response.Body.Close()
				if response.StatusCode != http.StatusOK {
					requestErr = fmt.Errorf("status %d", response.StatusCode)
				}
			}
			errs <- requestErr
		}(index)
	}
	wait.Wait()
	close(errs)
	for updateErr := range errs {
		if updateErr != nil {
			t.Fatal(updateErr)
		}
	}
	current := instance.store.Tasks()[0]
	identity := current.Watch.EffectiveIdentity(current.TaskName)
	if got := instance.watchState.Identity(id); got != identity {
		t.Fatalf("state identity = %s, persisted task identity = %s", got, identity)
	}
}
