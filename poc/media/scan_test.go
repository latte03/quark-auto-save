package media

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// writeTree 造一棵媒体目录树：键是相对路径，值是内容。
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// stubProbe 把 ffprobe 换成进程内闭包，restore 由 t.Cleanup 负责。
func stubProbe(t *testing.T, fn func(ctx context.Context, name string, args ...string) ([]byte, error)) {
	t.Helper()
	previousLook, previousRun := lookFFprobe, runFFprobe
	lookFFprobe = func(string) (string, error) { return "ffprobe", nil }
	runFFprobe = fn
	t.Cleanup(func() { lookFFprobe, runFFprobe = previousLook, previousRun })
}

func TestCanonicalRootAndIndexPath(t *testing.T) {
	root := writeTree(t, map[string]string{"a.mkv": "x", "sub/b.mp4": "y"})

	first, err := CanonicalRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	// 同一目录的几种写法必须落到同一个索引文件：CLI 与 API 各写一遍路径解析
	// 是这类功能最典型的 bug。
	for _, variant := range []string{root, root + string(os.PathSeparator), root + string(os.PathSeparator) + ".", filepath.Join(root, "sub", "..")} {
		got, err := CanonicalRoot(variant)
		if err != nil {
			t.Fatalf("%q: %v", variant, err)
		}
		if got != first {
			t.Fatalf("CanonicalRoot(%q) = %q, want %q", variant, got, first)
		}
		if IndexPath("/data", got) != IndexPath("/data", first) {
			t.Fatalf("索引路径不一致: %q", variant)
		}
	}

	other, err := CanonicalRoot(filepath.Join(root, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	if IndexPath("/data", other) == IndexPath("/data", first) {
		t.Fatal("不同根目录不能共用同一个索引文件")
	}
	if filepath.Dir(IndexPath("/data", first)) != filepath.Join("/data", "media-index") {
		t.Fatalf("索引目录 = %q", filepath.Dir(IndexPath("/data", first)))
	}
	if _, err := CanonicalRoot("   "); err == nil {
		t.Fatal("空目录必须报错")
	}
	if _, err := Locate("/data", ""); err == nil {
		t.Fatal("Locate 空目录必须报错")
	}
}

func TestAppdataDirPrecedence(t *testing.T) {
	t.Setenv("QAS_APPDATA", "")
	t.Setenv("TRIM_PKGVAR", "")
	if got := AppdataDir("/explicit", "/fallback"); got != "/explicit" {
		t.Fatalf("显式值应该最优先，got %q", got)
	}
	if got := AppdataDir("", "/fallback"); got != "/fallback" {
		t.Fatalf("显式值为空要用 fallback，got %q", got)
	}
	t.Setenv("TRIM_PKGVAR", "/pkgar")
	if got := AppdataDir("", "/fallback"); got != "/pkgar" {
		t.Fatalf("TRIM_PKGVAR 应优先于 fallback，got %q", got)
	}
	t.Setenv("QAS_APPDATA", "/appdata")
	if got := AppdataDir(""); got != "/appdata" {
		t.Fatalf("QAS_APPDATA 应优先于 TRIM_PKGVAR，got %q", got)
	}
	t.Setenv("QAS_APPDATA", "")
	t.Setenv("TRIM_PKGVAR", "")
	if got := AppdataDir(""); got == "" {
		t.Fatal("最后要退到用户缓存目录/临时目录，不能是空串")
	}
}

func TestIsMediaFileAndExtensions(t *testing.T) {
	exts := DefaultExtensions()
	media := []string{"a.mkv", "a.MP4", "show.ts", "x.m4v", "y.mov", "z.avi", "w.webm", "f.flv"}
	for _, name := range media {
		if !IsMediaFile(name, exts) {
			t.Fatalf("%s 应该算媒体", name)
		}
	}
	notMedia := []string{"a.mkv.part", "b.nfo", ".hidden.mkv", "c.srt", "", "d.mkv.tmp"}
	for _, name := range notMedia {
		if IsMediaFile(name, exts) {
			t.Fatalf("%s 不该算媒体", name)
		}
	}
	got := NormalizeExtensions([]string{"MKV, .mp4", "ts", "mkv", " "})
	want := []string{".mkv", ".mp4", ".ts"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("NormalizeExtensions = %v, want %v", got, want)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "media-index", "x.json")
	stamp := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	index := &Index{
		Root:        "/vol2/1000/影视",
		GeneratedAt: stamp,
		Entries: []Entry{
			{Path: "/vol2/1000/影视/b.mkv", Size: 10, MTime: stamp, Bitrate: 400, Duration: 12.5, VideoCodec: "hevc", HDR: true},
			{Path: "/vol2/1000/影视/a.mkv", Size: 20, MTime: stamp, Bitrate: 8000},
		},
	}
	if err := Save(path, index); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// 写临时再 rename：目录里不该留 .tmp。
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("留下了临时文件 %s", entry.Name())
		}
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Schema != SchemaVersion || loaded.Root != index.Root || !loaded.GeneratedAt.Equal(stamp) {
		t.Fatalf("header = %+v", loaded)
	}
	if len(loaded.Entries) != 2 || loaded.Entries[0].Path != "/vol2/1000/影视/a.mkv" {
		t.Fatalf("条目应按 path 排序，got %+v", loaded.Entries)
	}
	if !loaded.Entries[1].HDR || loaded.Entries[1].VideoCodec != "hevc" {
		t.Fatalf("字段没落盘: %+v", loaded.Entries[1])
	}
	if entry, ok := loaded.Find("/vol2/1000/影视/a.mkv"); !ok || entry.Size != 20 {
		t.Fatalf("Find = %+v, %v", entry, ok)
	}
	if _, ok := loaded.Find("/nope.mkv"); ok {
		t.Fatal("找不到的路径不该返回 ok")
	}

	// 空条目的索引也要能落盘（空目录扫描的结果）。
	empty := &Index{Root: "/vol2/1000/empty", GeneratedAt: stamp}
	if err := Save(filepath.Join(dir, "empty.json"), empty); err != nil {
		t.Fatalf("Save empty: %v", err)
	}
	reloaded, err := Load(filepath.Join(dir, "empty.json"))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Entries == nil || len(reloaded.Entries) != 0 {
		t.Fatalf("空索引 = %+v", reloaded.Entries)
	}

	if _, err := Load(filepath.Join(dir, "missing.json")); !os.IsNotExist(err) {
		t.Fatalf("不存在时错误要满足 os.IsNotExist，got %v", err)
	}

	// schema 不认识：当成过期索引（调用方提示重跑 probe），不是解析错误。
	broken := filepath.Join(dir, "old.json")
	if err := os.WriteFile(broken, []byte(`{"schema":0,"root":"/x","entries":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(broken); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("schema=0 时应返回 ErrUnsupportedSchema，got %v", err)
	}
	if err := os.WriteFile(broken, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(broken); err == nil || errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("坏 JSON 应是解析错误，got %v", err)
	}
}

func TestScanEmptyDir(t *testing.T) {
	installFakeFFprobeOnPath(t)
	root := t.TempDir()
	result, err := Scan(context.Background(), ScanOptions{Dir: root})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if result.Scanned != 0 || result.Probed != 0 || result.Skipped != 0 {
		t.Fatalf("空目录统计 = %+v", result)
	}
	if result.Index.Root == "" || len(result.Index.Entries) != 0 || result.Index.Schema != SchemaVersion {
		t.Fatalf("空索引 = %+v", result.Index)
	}
}

func TestScanWithFakeFFprobeOnPath(t *testing.T) {
	installFakeFFprobeOnPath(t)
	root := writeTree(t, map[string]string{
		"剧集/01-low.mkv":     "a",
		"剧集/02-4k-hdr.mp4":  "b",
		"剧集/03.mkv.part":    "c", // 下载中的半成品
		"剧集/04.nfo":         "d", // 非媒体
		".hidden/05.mkv":    "e", // 隐藏目录
		"剧集/.06.mkv":        "f", // 隐藏文件
		"剧集/07-broken.mkv":  "g", // ffprobe 失败
		"剧集/08-garbage.mkv": "h", // 输出不是 JSON
		"剧集/子目录/09.mkv":     "i",
	})
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(root, "剧集", "01-low.mkv"), old, old); err != nil {
		t.Fatal(err)
	}

	result, err := Scan(context.Background(), ScanOptions{Dir: root, Jobs: 3})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	// 走到的文件：01/02/03/04/07/08/09 = 7 个（隐藏的 05/06 在遍历时就被丢掉）。
	if result.Scanned != 7 {
		t.Fatalf("Scanned = %d, want 7", result.Scanned)
	}
	if result.Probed != 5 {
		t.Fatalf("Probed = %d, want 5（01/02/07/08/09）", result.Probed)
	}
	if result.Skipped != 2 {
		t.Fatalf("Skipped = %d, want 2（03.part 与 04.nfo）", result.Skipped)
	}
	if result.Failed != 2 {
		t.Fatalf("Failed = %d, want 2（broken/garbage）", result.Failed)
	}
	if len(result.Index.Entries) != 5 {
		t.Fatalf("Entries = %d, want 5", len(result.Index.Entries))
	}

	byName := map[string]Entry{}
	for _, entry := range result.Index.Entries {
		byName[filepath.Base(entry.Path)] = entry
	}
	low := byName["01-low.mkv"]
	if low.Bitrate != 400 || low.HDR || low.Width != 3840 || low.VideoCodec != "hevc" {
		t.Fatalf("01-low = %+v", low)
	}
	if !low.MTime.Equal(old) {
		t.Fatalf("mtime 应来自文件系统，got %v want %v", low.MTime, old)
	}
	if low.Size != 1 {
		t.Fatalf("size = %d", low.Size)
	}
	high := byName["02-4k-hdr.mp4"]
	if high.Bitrate != 8000 || !high.HDR {
		t.Fatalf("02-4k-hdr = %+v", high)
	}
	if byName["07-broken.mkv"].Error == "" || byName["08-garbage.mkv"].Error == "" {
		t.Fatalf("失败的文件要留 error: %+v", byName)
	}
	if byName["07-broken.mkv"].Bitrate != 0 {
		t.Fatalf("失败的文件不该有码率: %+v", byName["07-broken.mkv"])
	}
	if _, ok := byName["03.mkv.part"]; ok {
		t.Fatal(".part 不该进索引")
	}
}

func TestScanMissingFFprobeWritesNothing(t *testing.T) {
	withoutFFprobe(t)
	root := writeTree(t, map[string]string{"a.mkv": "x"})
	result, err := Scan(context.Background(), ScanOptions{Dir: root})
	if !errors.Is(err, ErrFFprobeMissing) {
		t.Fatalf("err = %v, want ErrFFprobeMissing", err)
	}
	if result != nil {
		t.Fatalf("失败时不该有半成品结果: %+v", result)
	}
}

func TestScanRejectsNonDirectory(t *testing.T) {
	installFakeFFprobeOnPath(t)
	file := filepath.Join(t.TempDir(), "a.mkv")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(context.Background(), ScanOptions{Dir: file}); err == nil ||
		!strings.Contains(err.Error(), "不是目录") {
		t.Fatalf("err = %v", err)
	}
	if _, err := Scan(context.Background(), ScanOptions{Dir: filepath.Join(t.TempDir(), "nope")}); err == nil {
		t.Fatal("不存在的目录必须报错")
	}
}

func TestScanNewerSkipsUnchanged(t *testing.T) {
	installFakeFFprobeOnPath(t)
	logPath := filepath.Join(t.TempDir(), "probe.log")
	t.Setenv(fakeFFprobeLogEnv, logPath)
	root := writeTree(t, map[string]string{
		"01.mkv": "a",
		"02.mkv": "b",
		"03.mkv": "c",
	})

	first, err := Scan(context.Background(), ScanOptions{Dir: root})
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if first.Probed != 3 {
		t.Fatalf("首次应该 probe 3 个，got %d", first.Probed)
	}

	// 全量重跑：3 个都要重探。
	if _, err := Scan(context.Background(), ScanOptions{Dir: root}); err != nil {
		t.Fatal(err)
	}
	// --newer：只有 mtime 变化的那个要重探。
	touched := time.Now().Add(30 * time.Minute)
	if err := os.Chtimes(filepath.Join(root, "02.mkv"), touched, touched); err != nil {
		t.Fatal(err)
	}
	second, err := Scan(context.Background(), ScanOptions{Dir: root, OnlyNewer: true, Previous: first.Index})
	if err != nil {
		t.Fatalf("newer scan: %v", err)
	}
	if second.Probed != 1 {
		t.Fatalf("--newer 只该重探 1 个，got %d", second.Probed)
	}
	if second.Skipped != 2 {
		t.Fatalf("--newer 应把 2 个未变化的算跳过，got %d", second.Skipped)
	}
	if len(second.Index.Entries) != 3 {
		t.Fatalf("--newer 的索引仍要有 3 条，got %d", len(second.Index.Entries))
	}
	// 复用的条目要保留原来的记录（mtime 没变的那两个）。
	for _, entry := range second.Index.Entries {
		if filepath.Base(entry.Path) == "02.mkv" && !entry.MTime.Equal(touched) {
			t.Fatalf("变化的文件应该更新 mtime: %+v", entry)
		}
		if filepath.Base(entry.Path) != "02.mkv" && entry.Error != "" {
			t.Fatalf("复用条目不该带 error: %+v", entry)
		}
	}

	// 没变的文件删掉后，--newer 的索引里也不该再留着它。
	if err := os.Remove(filepath.Join(root, "03.mkv")); err != nil {
		t.Fatal(err)
	}
	third, err := Scan(context.Background(), ScanOptions{Dir: root, OnlyNewer: true, Previous: second.Index})
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Index.Entries) != 2 {
		t.Fatalf("删掉的文件要从索引里消失，got %d 条", len(third.Index.Entries))
	}

	// 假 ffprobe 的调用记录：第一次 3 次 + 第二次 3 次 + --newer 1 次 + 最后一次 0 次。
	content, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(content), "\n"); got != 7 {
		t.Fatalf("ffprobe 调用次数 = %d, want 7\n%s", got, content)
	}
}

func TestScanNewerWithPreviousErrorReprobes(t *testing.T) {
	calls := 0
	stubProbe(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		return []byte(`{"streams":[{"codec_type":"video","width":1920,"height":1080,"bit_rate":"3000000"}],"format":{"duration":"60"}}`), nil
	})
	root := writeTree(t, map[string]string{"a.mkv": "x"})
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	previous := &Index{Root: root, GeneratedAt: stamp, Entries: []Entry{{
		Path: filepath.Join(root, "a.mkv"), MTime: stamp, Error: "上次探失败了",
	}}}
	if err := os.Chtimes(filepath.Join(root, "a.mkv"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	result, err := Scan(context.Background(), ScanOptions{Dir: root, OnlyNewer: true, Previous: previous})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || result.Probed != 1 {
		t.Fatalf("上次失败的文件必须重探：calls=%d probed=%d", calls, result.Probed)
	}
	if result.Index.Entries[0].Error != "" || result.Index.Entries[0].Bitrate != 3000 {
		t.Fatalf("重探后应拿到干净记录: %+v", result.Index.Entries[0])
	}
}

func TestScanConcurrencyCap(t *testing.T) {
	var running int32
	var peak int32
	var started int32
	stubProbe(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		current := atomic.AddInt32(&running, 1)
		for {
			seen := atomic.LoadInt32(&peak)
			if current <= seen || atomic.CompareAndSwapInt32(&peak, seen, current) {
				break
			}
		}
		atomic.AddInt32(&started, 1)
		// 让几个 worker 真的重叠上：睡一小会儿再交结果。
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
		}
		atomic.AddInt32(&running, -1)
		return []byte(`{"streams":[{"codec_type":"video","width":1920,"height":1080,"bit_rate":"1000000"}],"format":{"duration":"60"}}`), nil
	})
	files := map[string]string{}
	for _, name := range []string{"01", "02", "03", "04", "05", "06", "07", "08"} {
		files[name+".mkv"] = "x"
	}
	root := writeTree(t, files)

	result, err := Scan(context.Background(), ScanOptions{Dir: root, Jobs: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Probed != 8 {
		t.Fatalf("Probed = %d", result.Probed)
	}
	if peak > 2 {
		t.Fatalf("并发峰值 %d 超过 -jobs 2：NAS 上会把 I/O 打满", peak)
	}
	if atomic.LoadInt32(&started) != 8 {
		t.Fatalf("started = %d", started)
	}
	if jobsOf(0) != DefaultJobs || jobsOf(-3) != DefaultJobs || jobsOf(4) != 4 || jobsOf(999) != maxJobs {
		t.Fatalf("jobsOf 归一化不对: %d %d %d %d", jobsOf(0), jobsOf(-3), jobsOf(4), jobsOf(999))
	}
}

func TestScanJobsLimitSequentialWhenOne(t *testing.T) {
	var running int32
	var peak int32
	stubProbe(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		current := atomic.AddInt32(&running, 1)
		if current > atomic.LoadInt32(&peak) {
			atomic.StoreInt32(&peak, current)
		}
		time.Sleep(5 * time.Millisecond)
		atomic.AddInt32(&running, -1)
		return []byte(`{"format":{"duration":"10","bit_rate":"900000"}}`), nil
	})
	root := writeTree(t, map[string]string{"a.mkv": "x", "b.mkv": "y", "c.mkv": "z"})
	if _, err := Scan(context.Background(), ScanOptions{Dir: root, Jobs: 1}); err != nil {
		t.Fatal(err)
	}
	if peak != 1 {
		t.Fatalf("-jobs 1 必须串行，峰值 %d", peak)
	}
}

func TestScanProgressCallbackSerialised(t *testing.T) {
	stubProbe(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte(`{"format":{"duration":"10","bit_rate":"900000"}}`), nil
	})
	root := writeTree(t, map[string]string{"a.mkv": "x", "b.mkv": "y", "c.mkv": "z"})
	var seen []int
	var mu sync.Mutex
	var inFlight int32
	_, err := Scan(context.Background(), ScanOptions{
		Dir:  root,
		Jobs: 3,
		OnProbe: func(done, total int) {
			if atomic.AddInt32(&inFlight, 1) > 1 {
				t.Error("OnProbe 被并发调用了：CLI 会打出交错的行")
			}
			mu.Lock()
			seen = append(seen, done)
			mu.Unlock()
			atomic.AddInt32(&inFlight, -1)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Ints(seen)
	if len(seen) != 3 || seen[0] != 1 || seen[2] != 3 {
		t.Fatalf("进度回调 = %v", seen)
	}
}

func TestScanEstimatesBitrateWhenFFprobeOmitsIt(t *testing.T) {
	stubProbe(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		// .ts 常见：视频流与容器都没写码率。
		return []byte(`{"streams":[{"codec_type":"video","width":1920,"height":1080}],"format":{"duration":"8"}}`), nil
	})
	root := t.TempDir()
	target := filepath.Join(root, "a.ts")
	if err := os.WriteFile(target, make([]byte, 2_000_000), 0o644); err != nil { // 2 MB / 8s = 2000 kbps
		t.Fatal(err)
	}
	result, err := Scan(context.Background(), ScanOptions{Dir: root})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Index.Entries[0].Bitrate; got != 2000 {
		t.Fatalf("估算码率 = %d, want 2000 kbps", got)
	}
}

func TestScanCancelledContext(t *testing.T) {
	stubProbe(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte(`{"format":{"duration":"10","bit_rate":"900000"}}`), nil
	})
	root := writeTree(t, map[string]string{"a.mkv": "x"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Scan(ctx, ScanOptions{Dir: root}); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消的 ctx 应返回 context.Canceled，got %v", err)
	}
}

func TestScanResultJSONShape(t *testing.T) {
	stubProbe(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte(`{"streams":[{"codec_type":"video","width":1280,"height":720,"bit_rate":"2500000"}],"format":{"duration":"30"}}`), nil
	})
	root := writeTree(t, map[string]string{"a.mkv": "x"})
	result, err := Scan(context.Background(), ScanOptions{Dir: root})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result.Index)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"schema":1`, `"root":`, `"generated_at":`, `"entries":`, `"path":`, `"size":`, `"mtime":`, `"duration":`, `"width":`, `"height":`, `"video_codec":`, `"bitrate":`, `"hdr":`} {
		if !strings.Contains(string(encoded), field) {
			t.Fatalf("索引 JSON 缺字段 %s: %s", field, encoded)
		}
	}
}
