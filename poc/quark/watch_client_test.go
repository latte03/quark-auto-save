package quark

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWatchPageMethodsReadExactlyOnePage(t *testing.T) {
	var detailCalls, lsCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/detail":
			detailCalls++
			if r.URL.Query().Get("_page") != "2" || r.URL.Query().Get("_size") != "50" {
				t.Errorf("share page query = %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "metadata": map[string]any{"_total": 99},
				"data": map[string]any{"list": []map[string]any{{
					"fid": "f1", "file_name": "episode.mkv", "size": 10,
				}}},
			})
		case "/1/clouddrive/file/sort":
			lsCalls++
			if r.URL.Query().Get("pdir_fid") != "root" {
				t.Errorf("cloud parent = %s", r.URL.Query().Get("pdir_fid"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "metadata": map[string]any{"_total": 1},
				"data": map[string]any{"list": []map[string]any{{
					"fid": "f2", "file_name": "episode.mkv", "size": 10,
				}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := New("")
	client.SetBaseURL(server.URL, server.URL)

	share, total, err := client.GetDetailPage("pwd", "token", "0", 2, 50)
	if err != nil || total != 99 || len(share) != 1 || detailCalls != 1 {
		t.Fatalf("share page = %+v total=%d calls=%d err=%v", share, total, detailCalls, err)
	}
	cloud, total, err := client.LsDirPage("root", 3, 50)
	if err != nil || total != 1 || len(cloud) != 1 || lsCalls != 1 {
		t.Fatalf("cloud page = %+v total=%d calls=%d err=%v", cloud, total, lsCalls, err)
	}
}

func TestSaveFileFromDirUsesSourceParentAndWaitFailsStatus3(t *testing.T) {
	var sourceParent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/share/sharepage/save":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			sourceParent, _ = body["pdir_fid"].(string)
			_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-1"}}`))
		case "/1/clouddrive/task":
			_, _ = w.Write([]byte(`{"code":0,"data":{"status":3}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := New("")
	client.SetBaseURL(server.URL, server.URL)
	taskID, err := client.SaveFileFromDir([]string{"fid"}, []string{"token"}, "target", "pwd", "stoken", "source-parent")
	if err != nil || taskID != "task-1" || sourceParent != "source-parent" {
		t.Fatalf("save task=%q parent=%q err=%v", taskID, sourceParent, err)
	}
	if _, err := client.WaitTask(taskID, 50_000_000); err == nil {
		t.Fatal("status=3 should fail immediately")
	}
}

func TestSaveFileFromDirOnlyFallsBackForExplicitUnsupportedParent(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		response   string
		wantCalls  int
		wantParent string
		wantErr    bool
	}{
		{
			name:       "unsupported source directory",
			response:   `{"code":40001,"message":"unsupported source pdir_fid"}`,
			wantCalls:  2,
			wantParent: "0",
		},
		{
			name:       "authorization failure",
			response:   `{"code":401,"message":"unauthorized pdir_fid"}`,
			wantCalls:  1,
			wantParent: "source-parent",
			wantErr:    true,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var parents []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				parent, _ := body["pdir_fid"].(string)
				parents = append(parents, parent)
				if len(parents) < 2 && testCase.wantCalls == 2 {
					_, _ = w.Write([]byte(testCase.response))
					return
				}
				if testCase.wantErr {
					_, _ = w.Write([]byte(testCase.response))
					return
				}
				_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"task-1"}}`))
			}))
			defer server.Close()
			client := New("")
			client.SetBaseURL(server.URL, server.URL)
			_, err := client.SaveFileFromDir(
				[]string{"fid"}, []string{"token"},
				"target", "pwd", "stoken", "source-parent",
			)
			if (err != nil) != testCase.wantErr {
				t.Fatalf("error = %v, wantErr=%v", err, testCase.wantErr)
			}
			if len(parents) != testCase.wantCalls || parents[len(parents)-1] != testCase.wantParent {
				t.Fatalf("parents = %v", parents)
			}
		})
	}
}
