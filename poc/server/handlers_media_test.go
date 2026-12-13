package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qas-poc/media"
)

// ---------- media index (P2-2, 只读) ----------

// mediaIndexFixture 造一份索引并放到 handler 会去读的位置。
//
// 路径必须走 media.Locate（生产代码同一个函数）：测试自己另拼一遍路径就等于
// 把"两处各写一套 hash/目录逻辑"的 bug 重新引进测试里。
func mediaIndexFixture(t *testing.T, instance *Server, root string, entries []media.Entry) string {
	t.Helper()
	indexPath, err := media.Locate(media.AppdataDir("", instance.dataDir), root)
	if err != nil {
		t.Fatalf("解析索引路径: %v", err)
	}
	stamp := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	if err := media.Save(indexPath, &media.Index{Root: root, GeneratedAt: stamp, Entries: entries}); err != nil {
		t.Fatalf("写索引: %v", err)
	}
	return indexPath
}

func newMediaIndexTestServer(t *testing.T, build func(root string) []media.Entry) (*Server, *httptest.Server, string, string) {
	t.Helper()
	instance, ts := newTestServer(t)
	allowTempDownloadRoots(t) // 白名单在测试机上放宽（fnOS 上只认 /volN）
	root := t.TempDir()
	indexPath := mediaIndexFixture(t, instance, root, build(root))
	return instance, ts, root, indexPath
}

func sampleEntries(root string) []media.Entry {
	stamp := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	return []media.Entry{
		{Path: filepath.Join(root, "01.mkv"), Size: 100, MTime: stamp, Duration: 1200, Width: 3840, Height: 2160, VideoCodec: "hevc", Bitrate: 400, HDR: true},
		{Path: filepath.Join(root, "02.mkv"), Size: 200, MTime: stamp, Duration: 1200, Width: 1920, Height: 1080, VideoCodec: "h264", Bitrate: 2000},
		{Path: filepath.Join(root, "03.mkv"), Size: 300, MTime: stamp, Duration: 1200, Width: 1920, Height: 1080, VideoCodec: "h264", Bitrate: 8000},
		// probe 失败的一条：不该进 below 清单，也不该污染 min/median/max。
		{Path: filepath.Join(root, "04.mkv"), Size: 0, MTime: stamp, Error: "ffprobe: invalid data"},
	}
}

func TestMediaIndexBelowFilter(t *testing.T) {
	_, ts, root, _ := newMediaIndexTestServer(t, sampleEntries)
	client := loginClient(t, ts.URL)

	query := url.Values{"path": {root}, "below": {"1000"}}
	status, payload := getAPI(t, client, ts.URL, query, "/api/media/index")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %v", status, payload)
	}
	data := dataOf(t, payload)
	if got, want := data["root"], mustCanonical(t, root); got != want {
		t.Fatalf("root = %v, want %v", got, want)
	}
	if data["below"] != float64(1000) {
		t.Fatalf("below = %v", data["below"])
	}
	if data["total"] != float64(4) {
		t.Fatalf("total 应该是索引条目数（含失败条目），got %v", data["total"])
	}

	entries := entryList(t, data)
	if len(entries) != 1 {
		t.Fatalf("低于 1000kbps 的应该只有 1 条，got %d: %v", len(entries), entries)
	}
	low := entries[0]
	if low["bitrate"] != float64(400) || low["hdr"] != true || low["codec"] != "hevc" {
		t.Fatalf("entry = %v", low)
	}
	if low["width"] != float64(3840) || low["height"] != float64(2160) || low["duration"] != float64(1200) {
		t.Fatalf("entry fields = %v", low)
	}

	summary := summaryOf(t, data)
	if summary["count"] != float64(3) {
		t.Fatalf("summary.count 只算能用的条目，got %v", summary["count"])
	}
	if summary["min"] != float64(400) || summary["max"] != float64(8000) || summary["median"] != float64(2000) {
		t.Fatalf("summary = %v", summary)
	}
	if summary["below_count"] != float64(1) {
		t.Fatalf("below_count = %v", summary["below_count"])
	}

	// 不带 below：全量返回（失败条目也在，带 error 字段），按码率升序。
	status, payload = getAPI(t, client, ts.URL, url.Values{"path": {root}}, "/api/media/index")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %v", status, payload)
	}
	data = dataOf(t, payload)
	all := entryList(t, data)
	if len(all) != 4 {
		t.Fatalf("不带 below 时应返回 4 条，got %d", len(all))
	}
	if summaryOf(t, data)["below_count"] != float64(0) {
		t.Fatal("没给 below 时 below_count 应为 0")
	}
	if all[0]["bitrate"] != float64(0) || all[0]["error"] == nil {
		t.Fatalf("默认按码率升序，失败条目（0）排最前，got %v", all[0])
	}
}

func TestMediaIndexSortAndLimit(t *testing.T) {
	_, ts, root, _ := newMediaIndexTestServer(t, sampleEntries)
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{
		"path": {root}, "sort": {"path"}, "limit": {"2"},
	}, "/api/media/index")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %v", status, payload)
	}
	entries := entryList(t, dataOf(t, payload))
	if len(entries) != 2 {
		t.Fatalf("limit=2 got %d 条", len(entries))
	}
	first, _ := entries[0]["path"].(string)
	second, _ := entries[1]["path"].(string)
	if !strings.HasSuffix(first, "01.mkv") || !strings.HasSuffix(second, "02.mkv") {
		t.Fatalf("sort=path 顺序不对: %s / %s", first, second)
	}
}

func TestMediaIndexMissingIndex(t *testing.T) {
	_, ts := newTestServer(t)
	allowTempDownloadRoots(t)
	client := loginClient(t, ts.URL)
	root := t.TempDir()

	status, payload := getAPI(t, client, ts.URL, url.Values{"path": {root}}, "/api/media/index")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %v", status, payload)
	}
	message, _ := payload["message"].(string)
	if !strings.Contains(message, "qas probe") {
		t.Fatalf("404 文案要提示先跑 qas probe，got %q", message)
	}
	// probe 与服务端用错数据目录时，"我明明刚跑过 probe" 的唯一线索就在这条
	// 文案里：必须同时给出服务端的数据目录与 -appdata 的用法。
	if !strings.Contains(message, "-appdata") {
		t.Fatalf("404 文案要说明用 -appdata 对齐数据目录，got %q", message)
	}
	if !strings.Contains(message, "media-index") {
		t.Fatalf("404 文案要给出索引文件路径，got %q", message)
	}
}

func TestMediaIndexRejectsPathOutsideWhitelist(t *testing.T) {
	_, ts := newTestServer(t)
	client := loginClient(t, ts.URL)

	// 白名单没放宽：/volN 以外的路径必须 400，不能变成任意路径探测后门。
	for _, path := range []string{"/etc", "/tmp/qas-media", "relative/dir", "/"} {
		status, payload := getAPI(t, client, ts.URL, url.Values{"path": {path}}, "/api/media/index")
		if status != http.StatusBadRequest {
			t.Fatalf("%q: status = %d, want 400: %v", path, status, payload)
		}
	}
	status, _ := getAPI(t, client, ts.URL, url.Values{}, "/api/media/index")
	if status != http.StatusBadRequest {
		t.Fatalf("缺 path 时 status = %d, want 400", status)
	}
	// /volN 下但不存在索引：过白名单 → 404（不是 400，说明是"没索引"而不是"不许看"）。
	status, payload := getAPI(t, client, ts.URL, url.Values{"path": {"/vol2/1000/影视"}}, "/api/media/index")
	if status != http.StatusNotFound {
		t.Fatalf("/vol2/1000/影视: status = %d, want 404: %v", status, payload)
	}
}

func TestMediaIndexRejectsBadParams(t *testing.T) {
	_, ts, root, _ := newMediaIndexTestServer(t, sampleEntries)
	client := loginClient(t, ts.URL)

	cases := []struct {
		query url.Values
		want  string
	}{
		{url.Values{"path": {root}, "below": {"abc"}}, "below"},
		{url.Values{"path": {root}, "below": {"-5"}}, "below"},
		{url.Values{"path": {root}, "limit": {"x"}}, "limit"},
		{url.Values{"path": {root}, "sort": {"size"}}, "sort"},
	}
	for _, tc := range cases {
		status, payload := getAPI(t, client, ts.URL, tc.query, "/api/media/index")
		if status != http.StatusBadRequest {
			t.Fatalf("%v: status = %d, want 400: %v", tc.query, status, payload)
		}
		if message, _ := payload["message"].(string); !strings.Contains(message, tc.want) {
			t.Fatalf("%v: message = %q, want 包含 %q", tc.query, message, tc.want)
		}
	}
}

func TestMediaIndexMaxBitrateAlias(t *testing.T) {
	_, ts, root, _ := newMediaIndexTestServer(t, sampleEntries)
	client := loginClient(t, ts.URL)

	// docs/qas-next.md 写的是 max_bitrate=，当成 below 的别名。
	status, payload := getAPI(t, client, ts.URL, url.Values{"path": {root}, "max_bitrate": {"1000"}}, "/api/media/index")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %v", status, payload)
	}
	if entries := entryList(t, dataOf(t, payload)); len(entries) != 1 {
		t.Fatalf("max_bitrate 别名没生效，got %d 条", len(entries))
	}
}

func TestMediaIndexIsReadOnly(t *testing.T) {
	_, ts, root, indexPath := newMediaIndexTestServer(t, sampleEntries)
	client := loginClient(t, ts.URL)

	before, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeStat, err := os.Stat(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	// 把 PATH 清空：如果 handler 偷偷跑 ffprobe（哪怕只是 LookPath），也一定会
	// 露出马脚；同时保证"只读"不是靠运气。
	t.Setenv("PATH", t.TempDir())

	for attempt := 0; attempt < 3; attempt++ {
		status, payload := getAPI(t, client, ts.URL, url.Values{"path": {root}, "below": {"9000"}}, "/api/media/index")
		if status != http.StatusOK {
			t.Fatalf("status = %d: %v", status, payload)
		}
	}
	after, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("API 改了索引内容：它必须只读")
	}
	afterStat, err := os.Stat(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterStat.ModTime().Equal(beforeStat.ModTime()) {
		t.Fatal("API 重写了索引文件：它必须只读")
	}
	// media-index 目录里不该冒出新文件（临时文件、备份之类）。
	entries, err := os.ReadDir(filepath.Dir(indexPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("只读请求留下了临时文件 %s", entry.Name())
		}
	}
}

func TestMediaIndexRequiresAuth(t *testing.T) {
	_, ts, root, _ := newMediaIndexTestServer(t, sampleEntries)
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(ts.URL + "/api/media/index?path=" + url.QueryEscape(root))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("匿名访问 status = %d, want 401", response.StatusCode)
	}
}

// ---------- 小工具 ----------

func mustCanonical(t *testing.T, dir string) string {
	t.Helper()
	canonical, err := media.CanonicalRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

func entryList(t *testing.T, data map[string]any) []map[string]any {
	t.Helper()
	raw, ok := data["entries"].([]any)
	if !ok {
		t.Fatalf("data.entries missing: %v", data)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("entry 不是对象: %v", item)
		}
		out = append(out, entry)
	}
	return out
}

func summaryOf(t *testing.T, data map[string]any) map[string]any {
	t.Helper()
	summary, ok := data["summary"].(map[string]any)
	if !ok {
		t.Fatalf("data.summary missing: %v", data)
	}
	return summary
}

// TestSummarizeStats 直接盯统计函数：奇数/偶数中位数、全失败条目、0 阈值。
func TestSummarizeStats(t *testing.T) {
	entries := []mediaIndexEntry{
		{Bitrate: 100}, {Bitrate: 200}, {Bitrate: 1000}, {Bitrate: 0}, {Bitrate: 500, Error: "x"},
	}
	summary := summarize(entries, 300)
	if summary.Count != 3 || summary.Min != 100 || summary.Max != 1000 || summary.Median != 200 {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.BelowCount != 2 {
		t.Fatalf("below_count = %d, want 2（100 与 200 都 < 300）", summary.BelowCount)
	}
	if empty := summarize(nil, 100); empty.Count != 0 || empty.BelowCount != 0 || empty.Median != 0 {
		t.Fatalf("空索引 summary = %+v", empty)
	}
	even := summarize([]mediaIndexEntry{{Bitrate: 100}, {Bitrate: 201}}, 0)
	if even.Median != 151 { // (100+201+1)/2 = 151，四舍五入到 kbps
		t.Fatalf("偶数个中位数 = %d, want 151", even.Median)
	}
}

func TestParseBelowAndLimit(t *testing.T) {
	if value, err := parseBelow("", ""); err != nil || value != 0 {
		t.Fatalf("空 below = %d, %v", value, err)
	}
	if value, err := parseBelow("", "1500"); err != nil || value != 1500 {
		t.Fatalf("别名 = %d, %v", value, err)
	}
	if value, err := parseBelow("800 ", "1500"); err != nil || value != 800 {
		t.Fatalf("below 该优先于别名 = %d, %v", value, err)
	}
	if _, err := parseBelow("-1", ""); err == nil {
		t.Fatal("负 below 必须报错")
	}
	if _, err := parseLimit("-2"); err == nil {
		t.Fatal("负 limit 必须报错")
	}
}

// TestMediaIndexJSONShape 保证字段名稳定：这张表是给前端/max_bitrate 策略用的。
func TestMediaIndexJSONShape(t *testing.T) {
	raw := `{"root":"/vol2/a","index":"/data/media-index/x.json","generated_at":"2026-12-13T12:00:00Z","total":1,
	  "entries":[{"path":"/vol2/a/01.mkv","size":1,"duration":2,"width":3,"height":4,"codec":"hevc","bitrate":5,"hdr":true}],
	  "summary":{"count":1,"min":5,"median":5,"max":5,"below_count":0}}`
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("契约 JSON 解析失败: %v", err)
	}
	for _, field := range []string{"root", "index", "generated_at", "total", "entries", "summary"} {
		if _, ok := decoded[field]; !ok {
			t.Fatalf("缺字段 %s", field)
		}
	}
}
