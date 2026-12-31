package source

import (
	"context"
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

const panSouPayload = `{"code":0,"data":{"merged_by_type":{"quark":[
  {"url":"https://pan.quark.cn/s/p1","note":"黑镜 1080P","datetime":"2026-10-26T10:00:00Z","source":"hunhepan"}
]}}}`

// resetSearchCache drops every cached answer so each test starts cold; the cache
// key also carries the endpoint list, so distinct httptest servers never collide.
func resetSearchCache() {
	defaultSearchCache = newSearchCache(cacheTTL)
}

// expireCacheEntries backdates every cached entry so the next call re-queries.
func expireCacheEntries() {
	defaultSearchCache.mu.Lock()
	defer defaultSearchCache.mu.Unlock()
	for _, entry := range defaultSearchCache.entries {
		entry.expires = time.Now().Add(-time.Second)
	}
}

func panSouOptions(server string) Options {
	return Options{
		PanSou: PanSouConfig{Enable: true, Server: server},
		HTTP:   http.DefaultClient,
	}
}

// hostFailTransport fails every request aimed at failHost with a connection
// error and delegates everything else to inner. It replaces the old
// "open an httptest server then Close it" trick, which was flaky: the freed port
// can be reused by another test in the same package, turning "connection refused"
// into a real HTTP response.
type hostFailTransport struct {
	failHost string
	inner    http.RoundTripper
	fails    atomic.Int32
	others   atomic.Int32
}

func (t *hostFailTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host == t.failHost {
		t.fails.Add(1)
		return nil, &url.Error{
			Op:  request.Method,
			URL: request.URL.String(),
			Err: errors.New("dial tcp: connect: connection refused"),
		}
	}
	t.others.Add(1)
	return t.inner.RoundTrip(request)
}

// clientFailingHost returns a client that never reaches failHost but works
// normally against every other host.
func clientFailingHost(failHost string) (*http.Client, *hostFailTransport) {
	transport := &hostFailTransport{failHost: failHost, inner: http.DefaultTransport}
	return &http.Client{Transport: transport}, transport
}

func TestNetworkErrorDoesNotExposeRequestURLSecrets(t *testing.T) {
	cause := &url.Error{
		Op: "Get", URL: "https://provider.example/api/search?token=QUERY_SECRET_VALUE",
		Err: errors.New("dial tcp: connection refused"),
	}
	err := &NetworkError{Path: "/api/search", Err: sanitizeNetworkCause(cause)}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("transport cause was lost: %v", err)
	}
	if strings.Contains(err.Error(), "QUERY_SECRET_VALUE") || strings.Contains(err.Error(), "provider.example") {
		t.Fatalf("network error leaked endpoint URL: %v", err)
	}
}

func TestProvidersImplementInterface(t *testing.T) {
	var _ Provider = NewCloudSaverProvider(CloudSaverConfig{}, nil)
	var _ Provider = NewPanSouProvider(PanSouConfig{}, nil)
	if name := NewCloudSaverProvider(CloudSaverConfig{}, nil).Name(); name != "CloudSaver" {
		t.Fatalf("CloudSaver name = %q", name)
	}
	if name := NewPanSouProvider(PanSouConfig{}, nil).Name(); name != "PanSou" {
		t.Fatalf("PanSou name = %q", name)
	}
}

func TestPanSouRetries5xxThenSucceeds(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) <= 2 {
			http.Error(w, "boom", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(panSouPayload))
	}))
	defer server.Close()

	results, messages, err := NewPanSouProvider(PanSouConfig{Enable: true, Server: server.URL}, nil).
		Search(context.Background(), "黑镜", QueryOptions{})
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("messages = %v", messages)
	}
	if len(results) != 1 || results[0].ShareURL != "https://pan.quark.cn/s/p1" {
		t.Fatalf("results = %+v", results)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("upstream attempts = %d, want 3 (两次 502 后第三次成功)", got)
	}
}

func TestProviderDoesNotRetry4xx(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer server.Close()

	_, _, err := NewPanSouProvider(PanSouConfig{Enable: true, Server: server.URL}, nil).
		Search(context.Background(), "黑镜", QueryOptions{})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("error must keep the status code, got %q", err.Error())
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("upstream attempts = %d, want 1 (4xx 不重试)", got)
	}
}

func TestProviderRetryGivesUpAfterMaxAttempts(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()

	_, messages, err := NewPanSouProvider(PanSouConfig{Enable: true, Server: server.URL}, nil).
		Search(context.Background(), "黑镜", QueryOptions{})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatalf("error must keep the status code, got %q", err.Error())
	}
	if got := attempts.Load(); got != maxAttempts {
		t.Fatalf("upstream attempts = %d, want %d", got, maxAttempts)
	}
	if len(messages) != 0 {
		t.Fatalf("provider must report no notes, got %v", messages)
	}
}

func TestProviderNetworkErrorRetried(t *testing.T) {
	// 确定性注入：RoundTripper 直接返回拨号失败，不依赖端口是否还在监听。
	const deafHost = "qas-deaf.invalid:50080"
	client, transport := clientFailingHost(deafHost)

	start := time.Now()
	_, _, err := NewCloudSaverProvider(
		CloudSaverConfig{Enable: true, Server: "http://" + deafHost, Token: "t"}, client,
	).Search(context.Background(), "黑镜", QueryOptions{})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "网络错误") {
		t.Fatalf("error = %q", err.Error())
	}
	if got := transport.fails.Load(); got != maxAttempts {
		t.Fatalf("network attempts = %d, want %d", got, maxAttempts)
	}
	// 3 retries with exponential backoff must have been spent before giving up.
	if want := retryDelay(1) + retryDelay(2) + retryDelay(3); time.Since(start) < want {
		t.Fatalf("elapsed = %v, want at least %v", time.Since(start), want)
	}
}

func TestSearchCacheCoalescesConcurrentRequests(t *testing.T) {
	resetSearchCache()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		_, _ = w.Write([]byte(panSouPayload))
	}))
	defer server.Close()

	opts := panSouOptions(server.URL)
	var wg sync.WaitGroup
	resultsByGoroutine := make([][]Result, 16)
	start := make(chan struct{})
	for i := 0; i < len(resultsByGoroutine); i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results, messages, _ := Search("single-flight", false, opts)
			if len(messages) != 0 {
				t.Errorf("messages = %v", messages)
			}
			resultsByGoroutine[index] = results
		}(i)
	}
	close(start)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (同 keyword 并发只打一次上游)", got)
	}
	for index, results := range resultsByGoroutine {
		if len(results) != 1 || results[0].ShareURL != "https://pan.quark.cn/s/p1" {
			t.Fatalf("goroutine %d results = %+v", index, results)
		}
	}
}

func TestSearchCacheServesWarmResultsAndExpires(t *testing.T) {
	resetSearchCache()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(panSouPayload))
	}))
	defer server.Close()

	opts := panSouOptions(server.URL)
	if results, _, _ := Search("cached", false, opts); len(results) != 1 {
		t.Fatalf("first results = %+v", results)
	}
	if results, _, _ := Search("cached", false, opts); len(results) != 1 {
		t.Fatalf("second results = %+v", results)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 while the entry is warm", got)
	}

	expireCacheEntries()
	if results, _, _ := Search("cached", false, opts); len(results) != 1 {
		t.Fatalf("third results = %+v", results)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2 after the TTL expired", got)
	}

	// deep is part of the cache key, so it must not reuse the shallow entry.
	_, _, _ = Search("cached", true, opts)
	if got := calls.Load(); got != 3 {
		t.Fatalf("upstream calls = %d, want 3 when deep changes", got)
	}
	// Different keywords never share an entry.
	_, _, _ = Search("cached-other", false, opts)
	if got := calls.Load(); got != 4 {
		t.Fatalf("upstream calls = %d, want 4 for a new keyword", got)
	}
}

func TestSearchCacheDoesNotCacheFailures(t *testing.T) {
	resetSearchCache()
	var broken atomic.Bool
	broken.Store(true)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if broken.Load() {
			http.Error(w, "boom", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(panSouPayload))
	}))
	defer server.Close()

	opts := panSouOptions(server.URL)
	results, messages, _ := Search("flaky", false, opts)
	if len(results) != 0 || len(messages) != 1 || !strings.Contains(messages[0], "503") {
		t.Fatalf("first search results=%+v messages=%v", results, messages)
	}

	broken.Store(false)
	results, messages, _ = Search("flaky", false, opts)
	if len(results) != 1 || len(messages) != 0 {
		t.Fatalf("second search results=%+v messages=%v", results, messages)
	}
	if got := calls.Load(); got != maxAttempts+1 {
		t.Fatalf("upstream calls = %d, want %d (3 failed attempts + 1 success)", got, maxAttempts+1)
	}
}

func TestServersFallbackToSecondInstance(t *testing.T) {
	resetSearchCache()
	var firstCalls atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstCalls.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer first.Close()
	var secondCalls atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondCalls.Add(1)
		_, _ = w.Write([]byte(panSouPayload))
	}))
	defer second.Close()

	opts := Options{
		PanSou: PanSouConfig{Enable: true, Servers: []string{first.URL, second.URL}},
		HTTP:   http.DefaultClient,
	}
	results, messages, _ := Search("fallback", false, opts)
	if len(messages) != 0 {
		t.Fatalf("messages = %v", messages)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v", results)
	}
	if got := firstCalls.Load(); got != maxAttempts {
		t.Fatalf("first instance attempts = %d, want %d", got, maxAttempts)
	}
	if got := secondCalls.Load(); got != 1 {
		t.Fatalf("second instance attempts = %d, want 1", got)
	}
}

func TestServersFallbackReportsEveryFailure(t *testing.T) {
	// 第一个实例：拨号失败（确定性注入，不用"先开再 Close"的端口）；
	// 第二个实例：真实 httptest 返回 403。
	const deafHost = "qas-deaf.invalid:50080"
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusForbidden)
	}))
	defer second.Close()
	client, transport := clientFailingHost(deafHost)

	_, _, err := NewPanSouProvider(
		PanSouConfig{Enable: true, Servers: []string{"http://" + deafHost, second.URL}}, client,
	).Search(context.Background(), "黑镜", QueryOptions{})
	if err == nil {
		t.Fatal("expected an error")
	}
	text := err.Error()
	if !strings.Contains(text, "全部 2 个实例均失败") || !strings.Contains(text, "403") || !strings.Contains(text, "网络错误") {
		t.Fatalf("error = %q", text)
	}
	if got := transport.fails.Load(); got != maxAttempts {
		t.Fatalf("deaf instance attempts = %d, want %d", got, maxAttempts)
	}
	if got := transport.others.Load(); got != 1 {
		t.Fatalf("real instance attempts = %d, want 1", got)
	}
}

func TestEndpointsKeepsLegacyServerAsFirst(t *testing.T) {
	config := CloudSaverConfig{
		Server:  "https://legacy.example",
		Servers: []string{"https://legacy.example/", " backup.example ", "", "https://third.example"},
	}
	got := config.Endpoints()
	want := []string{"https://legacy.example", "http://backup.example", "https://third.example"}
	if len(got) != len(want) {
		t.Fatalf("endpoints = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("endpoints = %v, want %v", got, want)
		}
	}

	legacyOnly := PanSouConfig{Server: "http://127.0.0.1:50080/"}
	if got := legacyOnly.Endpoints(); len(got) != 1 || got[0] != "http://127.0.0.1:50080" {
		t.Fatalf("legacy endpoints = %v", got)
	}
	if got := (PanSouConfig{}).Endpoints(); len(got) != 0 {
		t.Fatalf("empty endpoints = %v", got)
	}
}

func TestQueryFromValues(t *testing.T) {
	values := url.Values{
		"deep":        {"1"},
		"refresh":     {"true"},
		"verify":      {"yes"},
		"channels":    {"tg, plugin-a , ,plugin-b"},
		"plugins":     {"p1"},
		"cloud_types": {"quark,uc"},
	}
	query := QueryFromValues(values)
	if !query.Deep || !query.Refresh || !query.Verify {
		t.Fatalf("query = %+v", query)
	}
	if len(query.Channels) != 3 || query.Channels[0] != "tg" || query.Channels[1] != "plugin-a" || query.Channels[2] != "plugin-b" {
		t.Fatalf("channels = %v", query.Channels)
	}
	if len(query.Plugins) != 1 || query.Plugins[0] != "p1" {
		t.Fatalf("plugins = %v", query.Plugins)
	}
	if len(query.CloudTypes) != 2 || query.CloudTypes[1] != "uc" {
		t.Fatalf("cloud types = %v", query.CloudTypes)
	}

	empty := QueryFromValues(url.Values{})
	if empty.Deep || empty.Refresh || empty.Verify || empty.Channels != nil || empty.Plugins != nil || empty.CloudTypes != nil {
		t.Fatalf("empty query = %+v", empty)
	}
}

func TestPanSouForwardsQueryParameters(t *testing.T) {
	var captured url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = r.URL.Query()
		_, _ = w.Write([]byte(panSouPayload))
	}))
	defer server.Close()

	provider := NewPanSouProvider(PanSouConfig{Enable: true, Server: server.URL}, nil)
	_, _, err := provider.Search(context.Background(), "黑镜", QueryOptions{
		Deep:       true,
		Channels:   []string{"tg"},
		Plugins:    []string{"p1", "p2"},
		CloudTypes: []string{"quark", "uc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := captured.Get("kw"); got != "黑镜" {
		t.Fatalf("kw = %q", got)
	}
	if got := captured.Get("refresh"); got != "true" {
		t.Fatalf("refresh = %q, want true (deep 的旧语义)", got)
	}
	if got := captured.Get("cloud_types"); got != "quark,uc" {
		t.Fatalf("cloud_types = %q", got)
	}
	if got := captured.Get("channels"); got != "tg" {
		t.Fatalf("channels = %q", got)
	}
	if got := captured.Get("plugins"); got != "p1,p2" {
		t.Fatalf("plugins = %q", got)
	}
	if got := captured.Get("res"); got != "merge" {
		t.Fatalf("res = %q", got)
	}

	// Defaults must match the pre-P2-3 client exactly: quark only, refresh=false.
	captured = nil
	if _, _, err := provider.Search(context.Background(), "黑镜", QueryOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := captured.Get("cloud_types"); got != "quark" {
		t.Fatalf("default cloud_types = %q, want quark", got)
	}
	if got := captured.Get("refresh"); got != "false" {
		t.Fatalf("default refresh = %q, want false", got)
	}
	if captured.Has("channels") || captured.Has("plugins") {
		t.Fatalf("default query leaks optional params: %v", captured)
	}
}

func TestCloudSaverIgnoresUnsupportedQueryParameters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/search" {
			_, _ = w.Write([]byte(cloudSaverResponse))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	results, _, err := NewCloudSaverProvider(CloudSaverConfig{Enable: true, Server: server.URL, Token: "t"}, nil).
		Search(context.Background(), "黑镜", QueryOptions{Deep: true, Refresh: true, Verify: true, CloudTypes: []string{"uc"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v", results)
	}
}

func TestRetryDelayBacksOffExponentially(t *testing.T) {
	first, second := retryDelay(1), retryDelay(2)
	if first != retryBaseDelay || second != 2*retryBaseDelay {
		t.Fatalf("delays = %v, %v", first, second)
	}
	if capped := retryDelay(10); capped != retryMaxDelay {
		t.Fatalf("capped delay = %v", capped)
	}
}
