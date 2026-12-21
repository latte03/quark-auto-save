package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"qas-poc/quark"
)

func TestCollectLocalCopiesStopsPagingAtMissingWalkBudget(t *testing.T) {
	const total = missingWalkBudget + 300
	var sortCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/file/info/path_list":
			_, _ = w.Write([]byte(`{"code":0,"data":[{"file_path":"/tv","fid":"root"}]}`))
		case "/1/clouddrive/file/sort":
			sortCalls.Add(1)
			page, _ := strconv.Atoi(r.URL.Query().Get("_page"))
			size, _ := strconv.Atoi(r.URL.Query().Get("_size"))
			if page < 1 {
				page = 1
			}
			if size < 1 {
				size = 50
			}
			start := (page - 1) * size
			end := min(start+size, total)
			list := make([]map[string]any, 0, max(0, end-start))
			for index := start; index < end; index++ {
				name := fmt.Sprintf("f%05d.mkv", index)
				list = append(list, map[string]any{
					"fid":       fmt.Sprintf("f%05d", index),
					"file_name": name,
					"size":      1,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":     0,
				"metadata": map[string]any{"_total": total},
				"data":     map[string]any{"list": list},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	client := quark.New("")
	client.SetBaseURL(upstream.URL, upstream.URL)

	// Keep the original full listing as the reference for page order and the
	// first-B prefix. Reset the counter so only collect's requests are counted.
	full, err := client.LsDir("root")
	if err != nil || len(full) != total {
		t.Fatalf("reference LsDir = %d entries, %v; want %d", len(full), err, total)
	}
	sortCalls.Store(0)

	var logs strings.Builder
	instance := &Server{}
	task := &quark.Task{TaskName: "大目录", SavePath: "/tv"}
	items, verdicts := instance.collectLocalCopies(client, task, t.TempDir(), false, nil, func(format string, args ...any) {
		fmt.Fprintf(&logs, format+"\n", args...)
	})

	// The root directory itself consumes one unit of the DFS budget, so the
	// same prefix as the old implementation holds the first budget-1 files.
	wantItems := missingWalkBudget - 1
	if len(items) != wantItems || verdicts.Missing != wantItems {
		t.Fatalf("candidates=%d missing=%d, want %d", len(items), verdicts.Missing, wantItems)
	}
	for index, item := range items {
		if item.FID != full[index].FID || item.RelPath != full[index].FileName {
			t.Fatalf("item[%d] = %+v, want %s/%s", index, item, full[index].FID, full[index].FileName)
		}
	}

	// 3999 files need 80 pages of 50. The 49th file on page 80 exactly fills
	// the budget and stops mid-page; with metadata total known, page 81 must
	// not be requested merely to discover that more entries exist.
	wantPages := int32((wantItems + 49) / 50)
	if got := sortCalls.Load(); got != wantPages {
		t.Fatalf("sort requests = %d, want %d", got, wantPages)
	}
	if !strings.Contains(logs.String(), "超过遍历上限") {
		t.Fatalf("large directory did not report truncation:\n%s", logs.String())
	}
}

func TestCollectLocalCopiesRollsBackDirectoryOnLaterPageError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/1/clouddrive/file/info/path_list":
			_, _ = w.Write([]byte(`{"code":0,"data":[{"file_path":"/tv","fid":"root"}]}`))
		case "/1/clouddrive/file/sort":
			if r.URL.Query().Get("_page") != "1" {
				_, _ = w.Write([]byte(`{"code":500,"message":"page two failed"}`))
				return
			}
			list := make([]map[string]any, 0, 50)
			for index := 0; index < 50; index++ {
				list = append(list, map[string]any{
					"fid":       fmt.Sprintf("f%03d", index),
					"file_name": fmt.Sprintf("f%03d.mkv", index),
					"size":      1,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":     0,
				"metadata": map[string]any{"_total": 51},
				"data":     map[string]any{"list": list},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	client := quark.New("")
	client.SetBaseURL(upstream.URL, upstream.URL)

	var logs strings.Builder
	instance := &Server{}
	task := &quark.Task{TaskName: "分页失败", SavePath: "/tv"}
	items, _ := instance.collectLocalCopies(client, task, t.TempDir(), false, nil, func(format string, args ...any) {
		fmt.Fprintf(&logs, format+"\n", args...)
	})
	// The old whole-directory LsDir returned no entries when any page failed;
	// the streaming path must not keep candidates seen on successful pages.
	if len(items) != 0 {
		t.Fatalf("items = %d after later-page failure, want 0", len(items))
	}
	if !strings.Contains(logs.String(), "读取云端目录失败") {
		t.Fatalf("missing directory error in log:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "超过遍历上限") {
		t.Fatalf("failed directory must not report truncation:\n%s", logs.String())
	}
}
