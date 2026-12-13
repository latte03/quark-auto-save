package quark

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseSharePath(t *testing.T) {
	first := strings.Repeat("a", 32)
	second := strings.Repeat("b", 32)
	raw := "https://pan.quark.cn/s/6f1d2a9c8b7e?pwd=ab12#/list/share/" + first + "-剧集/" + second + "-Season%201"

	paths := ParseSharePath(raw)
	if len(paths) != 2 {
		t.Fatalf("paths = %#v", paths)
	}
	if paths[0].FID != first || paths[0].Name != "剧集" {
		t.Fatalf("first = %#v", paths[0])
	}
	if paths[1].FID != second || paths[1].Name != "Season 1" {
		t.Fatalf("second = %#v", paths[1])
	}

	// ExtractShareURL starts at the deepest fragment entry.
	ref, err := ExtractShareURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ref.PdirFID != second || len(ref.Paths) != 2 {
		t.Fatalf("ref = %#v", ref)
	}
	// A link with a fragment but no /s/<id> is still rejected.
	if _, err := ExtractShareURL("#/list/share/" + first + "-剧集"); err == nil {
		t.Fatal("expected an error for a fragment without /s/<id>")
	}
}

func copyTestServer(t *testing.T, batches *[]int, failAt int) *httptest.Server {
	t.Helper()
	calls := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body := struct {
			Filelist []string `json:"filelist"`
		}{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		*batches = append(*batches, len(body.Filelist))
		w.Header().Set("content-type", "application/json")
		if calls == failAt {
			_, _ = w.Write([]byte(`{"status":200,"code":10002,"message":"操作失败，请稍后重试","data":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":200,"code":0,"message":"ok","data":{}}`))
	}))
}

func TestCopyFilesSplitsIntoServerSizedBatches(t *testing.T) {
	var batches []int
	server := copyTestServer(t, &batches, 0)
	defer server.Close()
	client := New("__pus=pc-only")
	client.SetBaseURL(server.URL, "http://app.invalid")

	if err := client.CopyFiles(fids(250), "target"); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 3 || batches[0] != 100 || batches[1] != 100 || batches[2] != 50 {
		t.Fatalf("batches = %v, want [100 100 50]", batches)
	}
}

func TestCopyFilesStopsAtFailingBatch(t *testing.T) {
	var batches []int
	server := copyTestServer(t, &batches, 2)
	defer server.Close()
	client := New("__pus=pc-only")
	client.SetBaseURL(server.URL, "http://app.invalid")

	err := client.CopyFiles(fids(250), "target")
	if err == nil {
		t.Fatal("expected the failing batch to be reported")
	}
	if !strings.Contains(err.Error(), "复制第 101-200 个文件") {
		t.Fatalf("error = %v", err)
	}
	if len(batches) != 2 {
		t.Fatalf("batches = %v, want the copy to stop at the failing one", batches)
	}
}
