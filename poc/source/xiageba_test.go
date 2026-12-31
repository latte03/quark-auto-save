package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resetXiagebaTestState() {
	defaultXiagebaCooldowns = newXiagebaCooldownTable()
	defaultXiagebaResolves = newXiagebaResolveStore(xiagebaResolveTTL)
	defaultXiagebaDiscovery = newXiagebaDiscoveryStore(xiagebaDiscoveryTTL)
	defaultSearchCache = newSearchCache(cacheTTL)
}

func TestXiagebaProviderSearchesAndChecksWithoutResolving(t *testing.T) {
	resetXiagebaTestState()
	var getURLCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/source/search":
			if r.Method != http.MethodGet || r.URL.Query().Get("q") != "新聊斋" ||
				r.URL.Query().Get("pan") != "quark" || r.URL.Query().Get("page") != "1" ||
				r.URL.Query().Get("pageSize") != "10" || r.URL.Query().Get("sort") != "newest" {
				t.Errorf("unexpected search request: %s?%s", r.Method, r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"data":[
				{"id":"id-valid","title":"新聊斋 (2026)","menu":"├─ S01E01.mp4","createdAt":"2026-12-29T11:13:45.000Z","type":"quark"},
				{"id":"id-bad","title":"旧版本","menu":"├─ old.mp4","createdAt":"2025-01-01T00:00:00Z","type":"quark"}
			]}`))
		case "/api/source/check":
			if r.Method != http.MethodPost {
				t.Errorf("check method = %s", r.Method)
			}
			var body struct {
				IDs []string `json:"ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode check: %v", err)
			}
			if len(body.IDs) != 2 {
				t.Errorf("check ids = %v", body.IDs)
			}
			_, _ = w.Write([]byte(`{"success":true,"statuses":{"id-valid":"valid","id-bad":"invalid"}}`))
		case "/api/source/geturl":
			getURLCalls.Add(1)
			http.Error(w, "must not be called during search", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	provider := NewXiagebaProvider(XiagebaConfig{Enable: true, Server: server.URL}, nil)
	results, notes, err := provider.Search(context.Background(), "新聊斋", QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v", results)
	}
	first := results[0]
	if first.ResultID != "id-valid" || first.TaskName != "新聊斋 (2026)" ||
		first.Content != "├─ S01E01.mp4" || first.DiskType != "quark" ||
		first.Source != xiagebaSourceName || first.ShareURL != "" ||
		!first.ResolveRequired || first.State != "ok" {
		t.Fatalf("first result = %+v", first)
	}
	if first.Datetime != "2026-12-29 19:13:45" {
		t.Fatalf("datetime = %q", first.Datetime)
	}
	if results[1].State != "bad" {
		t.Fatalf("second state = %q", results[1].State)
	}
	if getURLCalls.Load() != 0 {
		t.Fatalf("geturl called %d times during search", getURLCalls.Load())
	}
}

func TestXiagebaProviderMapsMultipleDisksAndSkipsUnsupported(t *testing.T) {
	resetXiagebaTestState()
	var pans []string
	var mutex sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/source/search":
			pan := r.URL.Query().Get("pan")
			mutex.Lock()
			pans = append(pans, pan)
			mutex.Unlock()
			upstreamType, title := "ali", "阿里资源"
			if pan == "139" {
				upstreamType, title = "139", "移动资源"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{
					"id": "id-" + pan, "title": title, "menu": "目录",
					"createdAt": "2026-12-30T00:00:00Z", "type": upstreamType,
				}},
			})
		case "/api/source/check":
			_, _ = w.Write([]byte(`{"success":true,"statuses":{"id-ali":"valid","id-139":"valid"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	results, notes, err := NewXiagebaProvider(XiagebaConfig{Enable: true, Server: server.URL}, nil).
		Search(context.Background(), "资源", QueryOptions{CloudTypes: []string{"aliyun", "mobile", "123"}})
	if err != nil {
		t.Fatal(err)
	}
	mutex.Lock()
	gotPans := append([]string(nil), pans...)
	mutex.Unlock()
	if strings.Join(gotPans, ",") != "ali,139" {
		t.Fatalf("pans = %v", gotPans)
	}
	if len(results) != 2 || results[0].DiskType != "aliyun" || results[1].DiskType != "mobile" {
		t.Fatalf("results = %+v", results)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "123") {
		t.Fatalf("notes = %v", notes)
	}
}

func TestXiagebaProviderHonors429CooldownWithoutSleeping(t *testing.T) {
	resetXiagebaTestState()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"请求过于频繁","retryAfter":2}`))
	}))
	defer server.Close()

	provider := NewXiagebaProvider(XiagebaConfig{Enable: true, Server: server.URL}, nil)
	started := time.Now()
	_, _, err := provider.Search(context.Background(), "测试", QueryOptions{})
	if err == nil {
		t.Fatal("expected 429 error")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("429 should not sleep in request; elapsed=%s", elapsed)
	}
	var typed *XiagebaError
	if !errors.As(err, &typed) || typed.Status != http.StatusTooManyRequests || typed.RetryAfter != 2 {
		t.Fatalf("error = %#v", err)
	}
	_, _, secondErr := provider.Search(context.Background(), "测试", QueryOptions{})
	if secondErr == nil {
		t.Fatal("expected cooldown error")
	}
	var cooldown *XiagebaError
	if !errors.As(secondErr, &cooldown) || cooldown.Status != http.StatusTooManyRequests || cooldown.RetryAfter < 1 {
		t.Fatalf("cooldown error = %#v", secondErr)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1 during cooldown", calls.Load())
	}
}

func TestXiagebaProviderRetries5xxThenSucceeds(t *testing.T) {
	resetXiagebaTestState()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			http.Error(w, "temporary upstream failure", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer server.Close()

	results, _, err := NewXiagebaProvider(XiagebaConfig{Enable: true, Server: server.URL}, nil).
		Search(context.Background(), "重试", QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Fatalf("results = %+v", results)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestResolveXiagebaSingleFlightCachesAndValidatesURL(t *testing.T) {
	resetXiagebaTestState()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/source/geturl" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		_, _ = w.Write([]byte(`{"url":"https://pan.xunlei.com/s/abc?pwd=x7k2"}`))
	}))
	defer server.Close()

	cfg := XiagebaConfig{Enable: true, Server: server.URL}
	const goroutines = 8
	var wait sync.WaitGroup
	values := make([]XiagebaResolved, goroutines)
	errs := make([]error, goroutines)
	wait.Add(goroutines)
	for index := 0; index < goroutines; index++ {
		go func(index int) {
			defer wait.Done()
			values[index], errs[index] = ResolveXiageba(context.Background(), cfg, "same-id", "xunlei", nil)
		}(index)
	}
	wait.Wait()
	for index := range values {
		if errs[index] != nil {
			t.Fatalf("resolve %d: %v", index, errs[index])
		}
		if values[index].ShareURL != "https://pan.xunlei.com/s/abc?pwd=x7k2" ||
			values[index].DiskType != "xunlei" || values[index].Password != "x7k2" {
			t.Fatalf("resolved %d = %+v", index, values[index])
		}
		if values[index].PasswordFromPayload {
			t.Fatalf("URL fallback password was marked as payload password: %+v", values[index])
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("geturl calls = %d, want 1 via single-flight/cache", calls.Load())
	}
	if _, err := ResolveXiageba(context.Background(), cfg, "same-id", "quark", nil); err == nil {
		t.Fatal("expected disk type mismatch error for cached link")
	}

	unsafe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"url":"https://evil.example/s/abc"}`))
	}))
	defer unsafe.Close()
	_, err := ResolveXiageba(context.Background(), XiagebaConfig{Enable: true, Server: unsafe.URL}, "evil-id", "", nil)
	var typed *XiagebaError
	if !errors.As(err, &typed) || typed.Status != http.StatusBadGateway {
		t.Fatalf("unsafe URL error = %#v", err)
	}
}

func TestResolveXiageba404IsNotRetried(t *testing.T) {
	resetXiagebaTestState()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"文件不存在或已被删除"}`))
	}))
	defer server.Close()

	_, err := ResolveXiageba(context.Background(), XiagebaConfig{Enable: true, Server: server.URL}, "gone-id", "quark", nil)
	var typed *XiagebaError
	if !errors.As(err, &typed) || typed.Status != http.StatusNotFound {
		t.Fatalf("404 error = %#v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestMergeResultsKeepsUnresolvedXiagebaBySourceAndID(t *testing.T) {
	groups := [][]Result{
		{{
			TaskName: "旧结果", ResultID: "same-id", Source: xiagebaSourceName,
			Datetime: "2026-01-01 00:00:00", ResolveRequired: true,
		}},
		{{
			TaskName: "重复候选", ResultID: "same-id", Source: xiagebaSourceName,
			Datetime: "2026-02-01 00:00:00", ResolveRequired: true,
		}},
		{{
			TaskName: "另一来源同 ID", ResultID: "same-id", Source: "Other",
			Datetime: "2026-03-01 00:00:00", ResolveRequired: true,
		}},
		{{
			TaskName: "普通链接", ShareURL: "https://pan.quark.cn/s/a",
			Datetime: "2026-04-01 00:00:00",
		}},
		{{
			TaskName: "重复链接", ShareURL: "https://pan.quark.cn/s/a",
			Datetime: "2026-05-01 00:00:00",
		}},
	}
	merged := MergeResults(groups)
	if len(merged) != 3 {
		t.Fatalf("merged = %+v", merged)
	}
	if merged[0].TaskName != "普通链接" ||
		merged[1].TaskName != "另一来源同 ID" ||
		merged[2].TaskName != "旧结果" {
		t.Fatalf("order/dedup = %+v", merged)
	}
}

func TestXiagebaProviderCacheKeyAndOrder(t *testing.T) {
	first := NewXiagebaProvider(XiagebaConfig{Enable: true, Server: "https://a.example"}, nil)
	second := NewXiagebaProvider(XiagebaConfig{Enable: true, Server: "https://b.example"}, nil)
	if first.Name() != xiagebaSourceName {
		t.Fatalf("name = %q", first.Name())
	}
	if providerCacheKey(first, "测试", QueryOptions{}) == providerCacheKey(second, "测试", QueryOptions{}) {
		t.Fatal("cache key must include configured endpoint")
	}
	found := false
	for _, name := range providerOrder {
		if name == xiagebaSourceName {
			found = true
		}
	}
	if !found {
		t.Fatalf("providerOrder = %v", providerOrder)
	}
}

func TestFetchXiagebaDiscoveryJSONCachesAndRestrictsEndpoints(t *testing.T) {
	resetXiagebaTestState()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/home/douban" || r.URL.Query().Get("categoryId") != "tv" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		_, _ = w.Write([]byte(`{"list":[{"vod_id":"1","vod_name":"剧集"}]}`))
	}))
	defer server.Close()

	cfg := XiagebaConfig{Enable: true, Server: server.URL}
	query := url.Values{"categoryId": {"tv"}}
	first, err := FetchXiagebaDiscoveryJSON(context.Background(), cfg, "/api/home/douban", query, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := FetchXiagebaDiscoveryJSON(context.Background(), cfg, "/api/home/douban", query, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) || !strings.Contains(string(second), "剧集") {
		t.Fatalf("first=%s second=%s", first, second)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want cached", calls.Load())
	}
	_, err = FetchXiagebaDiscoveryJSON(context.Background(), cfg, "/api/admin/config", nil, nil)
	var typed *XiagebaError
	if !errors.As(err, &typed) || typed.Status != http.StatusBadRequest {
		t.Fatalf("allowlist error = %#v", err)
	}
}
