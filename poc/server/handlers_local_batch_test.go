package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---------- local batch file operations (P1-2 local side) ----------

type localBatchPayload struct {
	Success bool `json:"success"`
	Data    struct {
		Op        string `json:"op"`
		Total     int    `json:"total"`
		Succeeded int    `json:"succeeded"`
		Failed    int    `json:"failed"`
		Hard      bool   `json:"hard"`
		Results   []struct {
			Index       int    `json:"index"`
			Path        string `json:"path"`
			OK          bool   `json:"ok"`
			Name        string `json:"name"`
			Destination string `json:"destination"`
			TrashedTo   string `json:"trashed_to"`
			Error       string `json:"error"`
		} `json:"results"`
	} `json:"data"`
}

// jsonString keeps a temp path safe inside the hand-written config JSON.
func jsonString(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

// newLocalBatchServer configures a throwaway root as the only allowed local
// directory. The fnOS storage-space rule is loosened the same way the other
// local tests do it, so nothing here ever touches a real /vol path.
func newLocalBatchServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{
  "cookie": ["__pus=only"],
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "local_download": {"dir": %s, "min_free_gb": 0}
}`, jsonString(root))

	original := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() { localRootValidator = original })

	instance, ts := newTestServerWithConfig(t, config)
	return instance, ts, root
}

func writeLocalFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func postLocalBatch(t *testing.T, client *http.Client, base string, payload map[string]any) (*http.Response, localBatchPayload, []byte) {
	t.Helper()
	response, body := postJSON(t, client, base+"/api/local/batch", payload)
	var decoded localBatchPayload
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return response, decoded, body
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should not exist (err = %v)", path, err)
	}
}

func mustContent(t *testing.T, path, want string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(raw) != want {
		t.Fatalf("%s = %q, want %q", path, raw, want)
	}
}

func TestLocalBatchDeleteMovesToTrash(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	first := filepath.Join(root, "a.txt")
	second := filepath.Join(root, "sub", "b.txt")
	writeLocalFile(t, first, "alpha")
	writeLocalFile(t, second, "beta")

	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   []map[string]any{{"path": first}, {"path": second}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d: %s", response.StatusCode, body)
	}
	if payload.Data.Succeeded != 2 || payload.Data.Failed != 0 || payload.Data.Hard {
		t.Fatalf("summary = %+v", payload.Data)
	}
	trashRoot := filepath.Join(root, localBatchTrashDir)
	for index, want := range []struct {
		source, content, suffix string
	}{{first, "alpha", "a.txt"}, {second, "beta", filepath.Join("sub", "b.txt")}} {
		result := payload.Data.Results[index]
		if !result.OK || result.TrashedTo == "" {
			t.Fatalf("result %d = %+v", index, result)
		}
		if !strings.HasPrefix(result.TrashedTo, trashRoot+string(os.PathSeparator)) {
			t.Fatalf("trashed_to = %s, want under %s", result.TrashedTo, trashRoot)
		}
		// <root>/.qas-trash/<unix-ts>/<relative path>
		relative := strings.TrimPrefix(result.TrashedTo, trashRoot+string(os.PathSeparator))
		parts := strings.Split(relative, string(os.PathSeparator))
		if len(parts) < 2 {
			t.Fatalf("trashed_to = %s, want <ts>/<relative>", result.TrashedTo)
		}
		if _, err := strconv.ParseInt(parts[0], 10, 64); err != nil {
			t.Fatalf("trash stamp %q is not a unix timestamp", parts[0])
		}
		if strings.Join(parts[1:], "/") != filepath.ToSlash(want.suffix) {
			t.Fatalf("trashed relative path = %v, want %s", parts[1:], want.suffix)
		}
		mustContent(t, result.TrashedTo, want.content)
		mustNotExist(t, want.source)
	}
}

func TestLocalBatchDeleteHardRemovesImmediately(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	file := filepath.Join(root, "a.txt")
	writeLocalFile(t, file, "alpha")

	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":      "delete",
		"confirm": true,
		"hard":    true,
		"items":   []map[string]any{{"path": file}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("hard delete = %d: %s", response.StatusCode, body)
	}
	if !payload.Data.Hard || payload.Data.Succeeded != 1 {
		t.Fatalf("summary = %+v", payload.Data)
	}
	if payload.Data.Results[0].TrashedTo != "" {
		t.Fatalf("a hard delete must not report trashed_to: %+v", payload.Data.Results[0])
	}
	mustNotExist(t, file)
	mustNotExist(t, filepath.Join(root, localBatchTrashDir))
}

func TestLocalBatchDeleteRequiresConfirm(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	file := filepath.Join(root, "a.txt")
	writeLocalFile(t, file, "alpha")

	response, body := postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{
		"op":    "delete",
		"items": []map[string]any{{"path": file}},
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete without confirm = %d: %s", response.StatusCode, body)
	}
	mustContent(t, file, "alpha")
}

func TestLocalBatchRejectsPathsOutsideRoots(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	outsideRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideRoot, "evil.txt")
	writeLocalFile(t, outsideFile, "keep me")
	if err := os.Symlink(outsideRoot, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "keep.txt")
	writeLocalFile(t, inside, "keep")

	items := []map[string]any{
		{"path": "relative/keep.txt"},
		{"path": filepath.Join(root, "..", filepath.Base(outsideRoot), "evil.txt")},
		{"path": filepath.Join(root, "escape", "evil.txt")},
		{"path": root},
		{"path": "/"},
		{"path": filepath.Join(root, "missing.txt")},
	}
	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   items,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d: %s", response.StatusCode, body)
	}
	if payload.Data.Succeeded != 0 || payload.Data.Failed != len(items) {
		t.Fatalf("summary = %+v", payload.Data)
	}
	wantMessages := []string{"绝对路径", "不在允许的本地目录内", "不在允许的本地目录内", "不能对整个本地目录根操作", "不能操作根目录", "路径不存在"}
	for index, want := range wantMessages {
		message := payload.Data.Results[index].Error
		if payload.Data.Results[index].OK || !strings.Contains(message, want) {
			t.Fatalf("result %d = %+v, want error containing %q", index, payload.Data.Results[index], want)
		}
	}
	// Nothing on disk may have moved.
	mustContent(t, outsideFile, "keep me")
	mustContent(t, inside, "keep")
	mustNotExist(t, filepath.Join(root, localBatchTrashDir))
}

func TestLocalBatchRenameValidatesNames(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	first := filepath.Join(root, "x.txt")
	second := filepath.Join(root, "y.txt")
	writeLocalFile(t, first, "x")
	writeLocalFile(t, second, "y")

	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op": "rename",
		"items": []map[string]any{
			{"path": first, "name": "new.txt"},
			{"path": second, "name": "a/b.txt"},
			{"path": second, "name": ".."},
			{"path": second, "name": ""},
			{"path": second, "name": strings.Repeat("字", 100)},
			{"path": second, "name": "new.txt"},
			{"path": second, "name": localBatchTrashDir},
		},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d: %s", response.StatusCode, body)
	}
	if payload.Data.Succeeded != 1 || payload.Data.Failed != 6 {
		t.Fatalf("summary = %+v", payload.Data)
	}
	if !payload.Data.Results[0].OK || payload.Data.Results[0].Name != "new.txt" {
		t.Fatalf("first result = %+v", payload.Data.Results[0])
	}
	for index, want := range []string{"路径分隔符", "新名称无效", "不能为空", "名称过长", "目标已存在", "回收目录"} {
		message := payload.Data.Results[index+1].Error
		if !strings.Contains(message, want) {
			t.Fatalf("result %d = %+v, want %q", index+1, payload.Data.Results[index+1], want)
		}
	}
	mustContent(t, filepath.Join(root, "new.txt"), "x")
	mustNotExist(t, first)
	mustContent(t, second, "y")
}

func TestLocalBatchMoveAndCopyWithinRoots(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	source := filepath.Join(root, "a.txt")
	writeLocalFile(t, source, "alpha")
	sub := filepath.Join(root, "sub")

	// move into a subdirectory
	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":         "move",
		"target_dir": sub,
		"items":      []map[string]any{{"path": source}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("move = %d: %s", response.StatusCode, body)
	}
	if !payload.Data.Results[0].OK || payload.Data.Results[0].Destination != filepath.Join(sub, "a.txt") {
		t.Fatalf("move result = %+v", payload.Data.Results[0])
	}
	mustNotExist(t, source)
	mustContent(t, filepath.Join(sub, "a.txt"), "alpha")

	// copy back to the root itself (allowed as a destination, not as a source)
	response, payload, body = postLocalBatch(t, client, ts.URL, map[string]any{
		"op":         "copy",
		"target_dir": root,
		"items":      []map[string]any{{"path": filepath.Join(sub, "a.txt")}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("copy = %d: %s", response.StatusCode, body)
	}
	if !payload.Data.Results[0].OK || payload.Data.Results[0].Destination != source {
		t.Fatalf("copy result = %+v", payload.Data.Results[0])
	}
	mustContent(t, source, "alpha")
	mustContent(t, filepath.Join(sub, "a.txt"), "alpha")

	// copying a directory keeps the tree
	tree := filepath.Join(root, "src")
	writeLocalFile(t, filepath.Join(tree, "child.txt"), "child")
	response, payload, body = postLocalBatch(t, client, ts.URL, map[string]any{
		"op":         "copy",
		"target_dir": sub,
		"items":      []map[string]any{{"path": tree}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("copy tree = %d: %s", response.StatusCode, body)
	}
	if !payload.Data.Results[0].OK {
		t.Fatalf("copy tree result = %+v", payload.Data.Results[0])
	}
	mustContent(t, filepath.Join(sub, "src", "child.txt"), "child")

	// a directory cannot be copied into itself, and the same path is not a move
	response, payload, body = postLocalBatch(t, client, ts.URL, map[string]any{
		"op":         "copy",
		"target_dir": tree,
		"items":      []map[string]any{{"path": tree}, {"path": source}, {"path": source}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("self copy = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(payload.Data.Results[0].Error, "自己的内部") {
		t.Fatalf("self copy result = %+v", payload.Data.Results[0])
	}
	if payload.Data.Succeeded != 1 || payload.Data.Failed != 2 {
		t.Fatalf("summary = %+v", payload.Data)
	}
}

func TestLocalBatchTargetOutsideRootsIsRejected(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	source := filepath.Join(root, "a.txt")
	writeLocalFile(t, source, "alpha")
	outsideRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	response, body := postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{
		"op":         "move",
		"target_dir": outsideRoot,
		"items":      []map[string]any{{"path": source}},
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("outside target = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "目标目录无效") {
		t.Fatalf("message = %s", body)
	}
	mustContent(t, source, "alpha")
}

func TestLocalBatchCopyStreamsAndKeepsMtime(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	source := filepath.Join(root, "big.bin")
	content := strings.Repeat("0123456789abcdef", 64*1024) // 1 MiB
	writeLocalFile(t, source, content)
	stamp := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(source, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":         "copy",
		"target_dir": filepath.Join(root, "sub"),
		"items":      []map[string]any{{"path": source}},
	})
	if response.StatusCode != http.StatusOK || !payload.Data.Results[0].OK {
		t.Fatalf("copy = %d: %s", response.StatusCode, body)
	}
	destination := filepath.Join(root, "sub", "big.bin")
	mustContent(t, destination, content)
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(stamp) {
		t.Fatalf("mtime = %s, want %s", info.ModTime(), stamp)
	}
}

func TestLocalBatchCopyRejectsSymlink(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	target := filepath.Join(root, "a.txt")
	writeLocalFile(t, target, "alpha")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":         "copy",
		"target_dir": filepath.Join(root, "sub"),
		"items":      []map[string]any{{"path": link}},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("copy link = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(payload.Data.Results[0].Error, "软链") {
		t.Fatalf("result = %+v", payload.Data.Results[0])
	}
	// The link is still a link: nothing was copied through it.
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link was replaced: %v %v", info, err)
	}
}

func TestLocalBatchPartialFailureKeepsGoing(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	first := filepath.Join(root, "a.txt")
	third := filepath.Join(root, "c.txt")
	writeLocalFile(t, first, "a")
	writeLocalFile(t, third, "c")

	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":      "delete",
		"confirm": true,
		"items": []map[string]any{
			{"path": first},
			{"path": filepath.Join(root, "missing.txt")},
			{"path": third},
		},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("partial delete = %d: %s", response.StatusCode, body)
	}
	if payload.Data.Succeeded != 2 || payload.Data.Failed != 1 {
		t.Fatalf("summary = %+v", payload.Data)
	}
	if !payload.Data.Results[0].OK || !payload.Data.Results[2].OK {
		t.Fatalf("working items should still run: %+v", payload.Data.Results)
	}
	mustNotExist(t, first)
	mustNotExist(t, third)
}

func TestLocalBatchBlockedWhileRunning(t *testing.T) {
	instance, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)
	file := filepath.Join(root, "a.txt")
	writeLocalFile(t, file, "alpha")

	started := make(chan struct{})
	release := make(chan struct{})
	run, err := instance.runs.Start("占位", true, func(*Run) error {
		close(started)
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	response, body := postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   []map[string]any{{"path": file}},
	})
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("batch while running = %d: %s", response.StatusCode, body)
	}
	close(release)
	waitRun(t, instance, run.ID)
	mustContent(t, file, "alpha")
}

func TestLocalBatchRejectsBadRequests(t *testing.T) {
	_, ts, root := newLocalBatchServer(t)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{"op": "chmod", "items": []map[string]any{{"path": filepath.Join(root, "a.txt")}}})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown op = %d: %s", response.StatusCode, body)
	}
	response, body = postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{"op": "delete", "confirm": true, "items": []any{}})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty items = %d: %s", response.StatusCode, body)
	}
	response, body = postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{"op": "move", "items": []map[string]any{{"path": filepath.Join(root, "a.txt")}}})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("move without target = %d: %s", response.StatusCode, body)
	}

	tooMany := make([]map[string]any, 0, maxBatchItems+1)
	for index := 0; index <= maxBatchItems; index++ {
		tooMany = append(tooMany, map[string]any{"path": filepath.Join(root, fmt.Sprintf("f%d.txt", index))})
	}
	response, body = postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{"op": "delete", "confirm": true, "items": tooMany})
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "最多") {
		t.Fatalf("too many items = %d: %s", response.StatusCode, body)
	}
}

func TestLocalBatchWithoutConfiguredRoot(t *testing.T) {
	config := `{
  "cookie": ["__pus=only"],
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": []
}`
	_, ts := newTestServerWithConfig(t, config)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/local/batch", map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   []map[string]any{{"path": "/tmp/a.txt"}},
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("no configured root = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "未配置本地下载目录") {
		t.Fatalf("message = %s", body)
	}
}

func TestLocalBatchUsesTaskDirectoryAsRoot(t *testing.T) {
	taskRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{
  "cookie": ["__pus=only"],
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [
    {"taskname": "本地根", "shareurl": "https://pan.quark.cn/s/abc", "savepath": "/tv/x",
     "local_download": {"enable": true, "dir": %s}}
  ]
}`, jsonString(taskRoot))
	original := localRootValidator
	localRootValidator = func(string) string { return "" }
	t.Cleanup(func() { localRootValidator = original })

	_, ts := newTestServerWithConfig(t, config)
	client := loginClient(t, ts.URL)
	file := filepath.Join(taskRoot, "task.txt")
	writeLocalFile(t, file, "task")

	response, payload, body := postLocalBatch(t, client, ts.URL, map[string]any{
		"op":      "delete",
		"confirm": true,
		"items":   []map[string]any{{"path": file}},
	})
	if response.StatusCode != http.StatusOK || !payload.Data.Results[0].OK {
		t.Fatalf("task root delete = %d: %s", response.StatusCode, body)
	}
	mustNotExist(t, file)
}
