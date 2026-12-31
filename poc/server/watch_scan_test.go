package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"qas-poc/quark"
)

func TestWalkShareFilesFromProvesExhaustionWithinLimits(t *testing.T) {
	file := map[string]any{
		"fid": "fid-1", "share_fid_token": "token-1",
		"file_name": "01.mp4", "size": 31457280,
	}
	tests := []struct {
		name      string
		limits    watchLimits
		list      []map[string]any
		total     int
		truncated bool
	}{
		{
			name:   "empty page proves exhaustion",
			limits: watchLimits{Depth: 1, Dirs: 2, Nodes: 10, Files: 10, Requests: 10, Pages: 2},
		},
		{
			name:   "known total proves exhaustion",
			limits: watchLimits{Depth: 1, Dirs: 2, Nodes: 10, Files: 10, Requests: 10, Pages: 2},
			list:   []map[string]any{file}, total: 1,
		},
		{
			name:   "page budget truncates unknown full page",
			limits: watchLimits{Depth: 1, Dirs: 2, Nodes: 10, Files: 10, Requests: 10, Pages: 1},
			list:   []map[string]any{file}, total: 2, truncated: true,
		},
		{
			name:   "request budget",
			limits: watchLimits{Depth: 1, Dirs: 2, Nodes: 10, Files: 10, Requests: 0, Pages: 2},
			list:   []map[string]any{file}, total: 1, truncated: true,
		},
		{
			name:   "node budget",
			limits: watchLimits{Depth: 1, Dirs: 2, Nodes: 1, Files: 10, Requests: 10, Pages: 2},
			list: []map[string]any{
				file,
				{"fid": "fid-2", "share_fid_token": "token-2", "file_name": "02.mp4", "size": 31457280},
			},
			total: 2, truncated: true,
		},
		{
			name:   "file budget",
			limits: watchLimits{Depth: 1, Dirs: 2, Nodes: 10, Files: 0, Requests: 10, Pages: 2},
			list:   []map[string]any{file}, total: 1, truncated: true,
		},
		{
			name:   "directory budget",
			limits: watchLimits{Depth: 2, Dirs: 0, Nodes: 10, Files: 10, Requests: 10, Pages: 2},
			list:   []map[string]any{{"fid": "dir-1", "file_name": "sub", "dir": true}},
			total:  1, truncated: true,
		},
		{
			name:   "depth budget",
			limits: watchLimits{Depth: 0, Dirs: 2, Nodes: 10, Files: 10, Requests: 10, Pages: 2},
			list:   []map[string]any{{"fid": "dir-1", "file_name": "sub", "dir": true}},
			total:  1, truncated: true,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				page, _ := strconv.Atoi(r.URL.Query().Get("_page"))
				var list []map[string]any
				if page == 1 {
					list = testCase.list
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "metadata": map[string]any{"_total": testCase.total},
					"data": map[string]any{"list": list},
				})
			}))
			defer upstream.Close()
			client := quark.New("")
			client.SetBaseURL(upstream.URL, upstream.URL)
			_, truncated, _, err := walkShareFilesFrom(
				client, "pwd", "stoken", "0", testCase.limits,
			)
			if err != nil {
				t.Fatal(err)
			}
			if truncated != testCase.truncated {
				t.Fatalf("truncated = %v, want %v", truncated, testCase.truncated)
			}
		})
	}
}

func TestWalkShareFilesFromReturnsReadErrors(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "message": "temporary failure"})
	}))
	defer upstream.Close()
	client := quark.New("")
	client.SetBaseURL(upstream.URL, upstream.URL)
	_, truncated, _, err := walkShareFilesFrom(client, "pwd", "stoken", "0", watchLimits{
		Depth: 1, Dirs: 1, Nodes: 10, Files: 10, Requests: 2, Pages: 2,
	})
	if err == nil || !truncated {
		t.Fatalf("err=%v truncated=%v", err, truncated)
	}
}

func TestListCloudMediaPathsMarksUnprovenPaginationTruncated(t *testing.T) {
	original := cloudWatchLimits
	defer func() { cloudWatchLimits = original }()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/file/info/path_list":
			_, _ = w.Write([]byte(`{"code":0,"data":[{"file_path":"/tv","fid":"root"}]}`))
		case "/1/clouddrive/file/sort":
			_, _ = w.Write([]byte(`{"code":0,"metadata":{"_total":2},"data":{"list":[
				{"fid":"f1","file_name":"01.mp4","size":31457280}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	client := quark.New("")
	client.SetBaseURL(upstream.URL, upstream.URL)

	cloudWatchLimits = watchLimits{Depth: 1, Dirs: 1, Nodes: 10, Files: 10, Requests: 10, Pages: 1}
	root, _, exists, truncated, err := listCloudMediaPaths(client, "/tv")
	if err != nil || root != "root" || !exists || !truncated {
		t.Fatalf("root=%q exists=%v truncated=%v err=%v", root, exists, truncated, err)
	}
}
