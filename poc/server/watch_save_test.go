package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"qas-poc/quark"
)

func TestWatchSaveBatchesAndOnlyUsesExactAcceptedFIDs(t *testing.T) {
	var saveCalls, taskCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/save":
			saveCalls.Add(1)
			var body struct {
				FIDs   []string `json:"fid_list"`
				Parent string   `json:"pdir_fid"`
				Target string   `json:"to_pdir_fid"`
				PwdID  string   `json:"pwd_id"`
				Stoken string   `json:"stoken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.FIDs) != 2 || body.Parent != "parent" ||
				body.Target != "target" || body.PwdID != "pwd" || body.Stoken != "st" {
				t.Errorf("save body = %+v", body)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-1"}}`))
		case "/1/clouddrive/task":
			taskCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"status":2,"save_as":{"save_as_top_fids":["new-1"]}}}`))
		case "/1/clouddrive/file/info/path_list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					map[string]any{"file_path": "/tv/01.mp4", "fid": "new-1"},
					map[string]any{"file_path": "/tv/02.mp4", "fid": "new-2"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	client := quark.New("")
	client.SetBaseURL(upstream.URL, upstream.URL)
	task := &quark.Task{SavePath: "/tv"}
	saves := []quark.WatchSave{
		{Unit: "S01E01", PwdID: "pwd", Stoken: "st", File: quark.WatchFile{
			FID: "fid-1", Token: "tok-1", Name: "01.mp4", ParentFID: "parent",
		}},
		{Unit: "S01E02", PwdID: "pwd", Stoken: "st", File: quark.WatchFile{
			FID: "fid-2", Token: "tok-2", Name: "02.mp4", ParentFID: "parent",
		}},
	}
	var logs strings.Builder
	failed, mapped := (&Server{}).saveWatchBatches(client, task, "target", saves, func(format string, args ...any) {
		logs.WriteString(format)
	})
	if failed != 0 || saveCalls.Load() != 1 || taskCalls.Load() != 1 {
		t.Fatalf("failed=%d saves=%d tasks=%d logs=%s", failed, saveCalls.Load(), taskCalls.Load(), logs.String())
	}
	if mapped[0] != "new-1" || mapped[1] != "" {
		t.Fatalf("mapped = %v logs=%s", mapped, logs.String())
	}
	if !strings.Contains(logs.String(), "不改名") {
		t.Fatalf("missing unmapped warning: %s", logs.String())
	}
}
