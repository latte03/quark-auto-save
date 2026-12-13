package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"qas-poc/quark"
)

// Share-internal fids are 32 characters in a real #/list/share link, and the
// link parser only recognises that shape, so the fixtures use it too.
const (
	shareFIDDrama = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shareFIDExtra = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	shareFIDOST   = "cccccccccccccccccccccccccccccccc"
)

func shareFileEntry(fid, name string, size int64) map[string]any {
	return map[string]any{"fid": fid, "file_name": name, "size": size}
}

func shareDirEntry(fid, name string) map[string]any {
	return map[string]any{"fid": fid, "file_name": name, "dir": true}
}

// newShareTestServer stubs the share endpoints with a fid-keyed tree and keeps
// the detail pagination the client expects (_page/_size + metadata._total).
func newShareTestServer(t *testing.T, tree map[string][]map[string]any) (*Server, *httptest.Server) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/share/sharepage/token"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "code": 0,
				"data": map[string]any{"stoken": "st-1", "title": "分享标题"},
			})
		case strings.HasSuffix(r.URL.Path, "/share/sharepage/detail"):
			entries := tree[r.URL.Query().Get("pdir_fid")]
			page, _ := strconv.Atoi(r.URL.Query().Get("_page"))
			if page < 1 {
				page = 1
			}
			start := (page - 1) * 50
			if start > len(entries) {
				start = len(entries)
			}
			end := start + 50
			if end > len(entries) {
				end = len(entries)
			}
			pageEntries := entries[start:end]
			if pageEntries == nil {
				pageEntries = []map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   200,
				"code":     0,
				"metadata": map[string]any{"_total": len(entries)},
				"data":     map[string]any{"title": "分享标题", "list": pageEntries},
			})
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "code": 1, "message": "unexpected"})
		}
	}))
	t.Cleanup(upstream.Close)

	instance, ts := newTestServer(t)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(upstream.URL, upstream.URL)
		return client
	}
	return instance, ts
}

type testShareNode struct {
	Name      string          `json:"name"`
	FID       string          `json:"fid"`
	IsDir     bool            `json:"is_dir"`
	Size      int64           `json:"size"`
	Truncated bool            `json:"truncated"`
	Children  []testShareNode `json:"children"`
}

type shareTreePayload struct {
	Success bool `json:"success"`
	Data    struct {
		Title     string        `json:"title"`
		FID       string        `json:"fid"`
		Depth     int           `json:"depth"`
		Nodes     int           `json:"nodes"`
		Truncated bool          `json:"truncated"`
		Tree      testShareNode `json:"tree"`
	} `json:"data"`
}

func nestedShareTree() map[string][]map[string]any {
	return map[string][]map[string]any{
		"0": {
			shareDirEntry(shareFIDDrama, "剧集"),
			shareDirEntry(shareFIDExtra, "花絮"),
			shareFileEntry("root-readme", "readme.txt", 10),
		},
		shareFIDDrama: {
			shareFileEntry("e1", "S01E01.mkv", 100),
			shareDirEntry(shareFIDOST, "OST"),
			shareFileEntry("e2", "S01E02.mkv", 200),
		},
		shareFIDOST: {shareFileEntry("o1", "track.flac", 50)},
	}
}

func findChild(node testShareNode, name string) (testShareNode, bool) {
	for _, child := range node.Children {
		if child.Name == name {
			return child, true
		}
	}
	return testShareNode{}, false
}

func TestShareTreeBuildsNestedNodes(t *testing.T) {
	_, ts := newShareTestServer(t, nestedShareTree())
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"depth":    2,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("tree = %d: %s", response.StatusCode, body)
	}
	var payload shareTreePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Success || payload.Data.Title != "分享标题" {
		t.Fatalf("payload = %+v", payload.Data)
	}
	if payload.Data.Depth != 2 || payload.Data.Nodes != 7 || payload.Data.Truncated {
		t.Fatalf("depth/nodes/truncated = %d/%d/%v", payload.Data.Depth, payload.Data.Nodes, payload.Data.Truncated)
	}
	if len(payload.Data.Tree.Children) != 3 {
		t.Fatalf("root children = %+v", payload.Data.Tree.Children)
	}
	drama, ok := findChild(payload.Data.Tree, "剧集")
	if !ok || len(drama.Children) != 3 {
		t.Fatalf("剧集 children = %+v", drama.Children)
	}
	// depth=2 lists the grandchildren of the root but does not open them.
	ost, ok := findChild(drama, "OST")
	if !ok || !ost.IsDir || len(ost.Children) != 0 {
		t.Fatalf("OST at depth 2 = %+v", ost)
	}
	readme, ok := findChild(payload.Data.Tree, "readme.txt")
	if !ok || readme.IsDir || readme.Size != 10 {
		t.Fatalf("readme = %+v", readme)
	}

	response, body = postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"depth":    3,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("tree depth 3 = %d: %s", response.StatusCode, body)
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.Nodes != 8 {
		t.Fatalf("nodes at depth 3 = %d, want 8", payload.Data.Nodes)
	}
	drama, _ = findChild(payload.Data.Tree, "剧集")
	ost, _ = findChild(drama, "OST")
	if len(ost.Children) != 1 || ost.Children[0].Name != "track.flac" {
		t.Fatalf("OST children at depth 3 = %+v", ost.Children)
	}
}

func TestShareTreeRejectsOutOfRangeDepth(t *testing.T) {
	_, ts := newShareTestServer(t, nestedShareTree())
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"depth":    4,
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("depth 4 = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "depth") {
		t.Fatalf("message = %s", body)
	}
}

func TestShareTreeMarksTruncatedAtNodeBudget(t *testing.T) {
	tree := map[string][]map[string]any{}
	rootEntries := make([]map[string]any, 0, 3)
	for dir := 0; dir < 3; dir++ {
		fid := fmt.Sprintf("%032d", dir+1)
		rootEntries = append(rootEntries, shareDirEntry(fid, fmt.Sprintf("目录%d", dir)))
		list := make([]map[string]any, 0, 700)
		for index := 0; index < 700; index++ {
			list = append(list, shareFileEntry(fmt.Sprintf("%s-%03d", fid, index), fmt.Sprintf("E%03d.mkv", index+1), int64(index+1)))
		}
		tree[fid] = list
	}
	tree["0"] = rootEntries

	_, ts := newShareTestServer(t, tree)
	client := loginClient(t, ts.URL)
	response, body := postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"depth":    2,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("tree = %d: %s", response.StatusCode, body)
	}
	var payload shareTreePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Data.Truncated {
		t.Fatal("2100 entries should be reported as truncated")
	}
	if payload.Data.Nodes != maxShareWalkNodes {
		t.Fatalf("nodes = %d, want the %d budget", payload.Data.Nodes, maxShareWalkNodes)
	}
	last, ok := findChild(payload.Data.Tree, "目录2")
	if !ok || !last.Truncated {
		t.Fatalf("the cut directory should be marked truncated: %+v", last)
	}
}

func TestShareTreeResolvesSubpathName(t *testing.T) {
	_, ts := newShareTestServer(t, nestedShareTree())
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"subpath":  "/剧集",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("subpath tree = %d: %s", response.StatusCode, body)
	}
	var payload shareTreePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.FID != shareFIDDrama {
		t.Fatalf("fid = %s, want %s", payload.Data.FID, shareFIDDrama)
	}

	// A #/list/share/<fid>-<name> subpath carries the fid itself.
	response, body = postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"subpath":  "#/list/share/" + shareFIDOST + "-OST",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("fragment tree = %d: %s", response.StatusCode, body)
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.FID != shareFIDOST {
		t.Fatalf("fragment fid = %s, want %s", payload.Data.FID, shareFIDOST)
	}
}

func TestShareTreeReportsMissingSubdir(t *testing.T) {
	_, ts := newShareTestServer(t, nestedShareTree())
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"subpath":  "/不存在的目录",
	})
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("missing subdir = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "子目录不存在") {
		t.Fatalf("message = %s", body)
	}
}

func TestShareTreeRejectsConflictingPositionSources(t *testing.T) {
	_, ts := newShareTestServer(t, nestedShareTree())
	client := loginClient(t, ts.URL)
	link := "https://pan.quark.cn/s/abcdef#/list/share/" + shareFIDDrama + "-剧集"

	for _, payload := range []map[string]any{
		{"shareurl": link, "pdir_fid": shareFIDOST},
		{"shareurl": "https://pan.quark.cn/s/abcdef", "subpath": "#/list/share/" + shareFIDDrama + "-剧集", "startfid": shareFIDOST},
		{"shareurl": link, "subpath": "#/list/share/" + shareFIDOST + "-OST"},
	} {
		response, body := postJSON(t, client, ts.URL+"/api/share/tree", payload)
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("conflict %v = %d: %s", payload, response.StatusCode, body)
		}
		if !strings.Contains(string(body), "冲突") {
			t.Fatalf("message = %s", body)
		}
	}
}

func TestShareTreeAgreesWhenSourcesMatch(t *testing.T) {
	_, ts := newShareTestServer(t, nestedShareTree())
	client := loginClient(t, ts.URL)
	link := "https://pan.quark.cn/s/abcdef#/list/share/" + shareFIDDrama + "-剧集"

	response, body := postJSON(t, client, ts.URL+"/api/share/tree", map[string]any{
		"shareurl": link,
		"pdir_fid": shareFIDDrama,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("agreeing sources = %d: %s", response.StatusCode, body)
	}
}

type shareSummaryPayload struct {
	Success bool `json:"success"`
	Data    struct {
		Title        string `json:"title"`
		FID          string `json:"fid"`
		Path         string `json:"path"`
		FileCount    int    `json:"file_count"`
		EpisodeCount int    `json:"episode_count"`
		Missing      []int  `json:"missing_episodes"`
		Distribution struct {
			Min    int64 `json:"min"`
			Median int64 `json:"median"`
			Max    int64 `json:"max"`
			Total  int64 `json:"total"`
			Count  int   `json:"count"`
		} `json:"size_distribution"`
		SizeBasis  string   `json:"size_basis"`
		HasArchive bool     `json:"has_archive"`
		Archives   []string `json:"archives"`
		JunkFiles  []string `json:"junk_files"`
		Dirs       []string `json:"dirs"`
		Truncated  bool     `json:"truncated"`
		Warnings   []string `json:"warnings"`
	} `json:"data"`
}

func summaryShareTree() map[string][]map[string]any {
	return map[string][]map[string]any{
		"0": {shareDirEntry(shareFIDDrama, "标题剧")},
		shareFIDDrama: {
			shareFileEntry("e1", "S01E01.mkv", 100),
			shareFileEntry("e2", "S01E02.mkv", 200),
			shareFileEntry("e5", "S01E05.mkv", 300),
			shareFileEntry("a1", "S01E06.7z", 400),
			shareFileEntry("j1", "更多资源.url", 5),
			shareDirEntry(shareFIDOST, "OST"),
		},
		shareFIDOST: {shareFileEntry("o1", "track.flac", 50)},
	}
}

func TestShareSummaryCountsEpisodesAndGaps(t *testing.T) {
	_, ts := newShareTestServer(t, summaryShareTree())
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/share/summary", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("summary = %d: %s", response.StatusCode, body)
	}
	var payload shareSummaryPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	data := payload.Data
	if data.FID != shareFIDDrama || data.Path != "/标题剧" {
		t.Fatalf("root = %s path = %s", data.FID, data.Path)
	}
	if data.FileCount != 6 || data.EpisodeCount != 3 {
		t.Fatalf("file_count=%d episode_count=%d", data.FileCount, data.EpisodeCount)
	}
	if len(data.Missing) != 2 || data.Missing[0] != 3 || data.Missing[1] != 4 {
		t.Fatalf("missing_episodes = %v", data.Missing)
	}
	dist := data.Distribution
	if dist.Min != 100 || dist.Median != 200 || dist.Max != 300 || dist.Total != 600 || dist.Count != 3 {
		t.Fatalf("size_distribution = %+v", dist)
	}
	if data.SizeBasis != "episodes" {
		t.Fatalf("size_basis = %s", data.SizeBasis)
	}
	if !data.HasArchive || len(data.Archives) != 1 || data.Archives[0] != "S01E06.7z" {
		t.Fatalf("archives = %v has_archive=%v", data.Archives, data.HasArchive)
	}
	if len(data.JunkFiles) != 1 || data.JunkFiles[0] != "更多资源.url" {
		t.Fatalf("junk_files = %v", data.JunkFiles)
	}
	if len(data.Dirs) != 1 || data.Dirs[0] != "OST" {
		t.Fatalf("dirs = %v", data.Dirs)
	}
	if data.Truncated {
		t.Fatal("small share should not be truncated")
	}
}

func TestShareSummaryUsesFilesWhenNoEpisodes(t *testing.T) {
	tree := map[string][]map[string]any{
		"0": {
			shareFileEntry("f1", "a.mkv", 100),
			shareFileEntry("f2", "b.mkv", 200),
		},
	}
	_, ts := newShareTestServer(t, tree)
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/share/summary", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("summary = %d: %s", response.StatusCode, body)
	}
	var payload shareSummaryPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.EpisodeCount != 0 || len(payload.Data.Missing) != 0 {
		t.Fatalf("episodes = %d missing = %v", payload.Data.EpisodeCount, payload.Data.Missing)
	}
	if payload.Data.SizeBasis != "files" || payload.Data.Distribution.Median != 150 {
		t.Fatalf("size fallback = %s %+v", payload.Data.SizeBasis, payload.Data.Distribution)
	}
}

func TestShareSummarySubpathChangesRoot(t *testing.T) {
	_, ts := newShareTestServer(t, nestedShareTree())
	client := loginClient(t, ts.URL)

	response, body := postJSON(t, client, ts.URL+"/api/share/summary", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"subpath":  "OST",
	})
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("OST only exists under 剧集, subpath from the root should 404: %d: %s", response.StatusCode, body)
	}
	response, body = postJSON(t, client, ts.URL+"/api/share/summary", map[string]any{
		"shareurl": "https://pan.quark.cn/s/abcdef",
		"subpath":  "剧集",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("summary subpath = %d: %s", response.StatusCode, body)
	}
	var payload shareSummaryPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.FID != shareFIDDrama || payload.Data.Path != "/剧集" {
		t.Fatalf("root = %s path = %s", payload.Data.FID, payload.Data.Path)
	}
	if len(payload.Data.Dirs) != 1 || payload.Data.Dirs[0] != "OST" {
		t.Fatalf("dirs = %v", payload.Data.Dirs)
	}
}

func TestParseEpisodeShapes(t *testing.T) {
	cases := []struct {
		name    string
		episode int
		ok      bool
	}{
		{"剧名.S01E05.mkv", 5, true},
		{"剧名 第3集.mp4", 3, true},
		{"Show.EP07.mkv", 7, true},
		{"Show.12.mkv", 12, true},
		{"Show.S01.1080p.WEB-DL.mkv", 0, false},
		{"Show.2023.mkv", 0, false},
		{"readme.txt", 0, false},
		{"x264测试.mkv", 0, false},
	}
	for _, testCase := range cases {
		episode, ok := parseEpisode(testCase.name)
		if ok != testCase.ok || (ok && episode != testCase.episode) {
			t.Fatalf("%s => %d,%v want %d,%v", testCase.name, episode, ok, testCase.episode, testCase.ok)
		}
	}
}
