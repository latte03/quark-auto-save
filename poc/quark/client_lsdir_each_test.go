package quark

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
)

func lsEachTestServer(t *testing.T, total int, calls *atomic.Int32) *Client {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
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
			list = append(list, map[string]any{
				"fid":       fmt.Sprintf("f%03d", index),
				"file_name": fmt.Sprintf("f%03d.mkv", index),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":     0,
			"metadata": map[string]any{"_total": total},
			"data":     map[string]any{"list": list},
		})
	}))
	t.Cleanup(upstream.Close)
	client := New("")
	client.SetBaseURL(upstream.URL, upstream.URL)
	return client
}

func TestLsDirEachStopsAtLimitWithoutLookaheadPage(t *testing.T) {
	var calls atomic.Int32
	client := lsEachTestServer(t, 120, &calls)

	seen := 0
	more, err := client.LsDirEach("root", func(entry ShareFile) bool {
		if entry.FID != fmt.Sprintf("f%03d", seen) {
			t.Fatalf("entry %d = %s", seen, entry.FID)
		}
		seen++
		return seen < 50
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen != 50 || !more || calls.Load() != 1 {
		t.Fatalf("seen=%d more=%v calls=%d, want 50/true/1", seen, more, calls.Load())
	}

	// A full page that is also the whole directory must not look like overflow.
	calls.Store(0)
	seen = 0
	client = lsEachTestServer(t, 50, &calls)
	more, err = client.LsDirEach("root", func(ShareFile) bool {
		seen++
		return seen < 50
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen != 50 || more || calls.Load() != 1 {
		t.Fatalf("exact page: seen=%d more=%v calls=%d, want 50/false/1", seen, more, calls.Load())
	}
}

func TestLsDirEachStillReadsAllPagesWhenVisitorContinues(t *testing.T) {
	var calls atomic.Int32
	client := lsEachTestServer(t, 120, &calls)
	seen := 0
	more, err := client.LsDirEach("root", func(ShareFile) bool {
		seen++
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen != 120 || more || calls.Load() != 3 {
		t.Fatalf("seen=%d more=%v calls=%d, want 120/false/3", seen, more, calls.Load())
	}
}
