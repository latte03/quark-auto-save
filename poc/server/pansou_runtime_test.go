package server

// P3-M2/M3 的接线单测：配置默认值与老配置兼容、Init 失败降级、embedded/remote
// 两路搜索结果同形、verify 过滤的三条分支（夸克 GetStoken / 非夸克 Check /
// 网络失败退化）、/api/links/check 的上限与 503、/api/pansou/health 两模式。
//
// 这里**不**初始化真的 pansou：pansoubridge.Init 是进程级单例，测试进程里既不能
// 真建缓存目录、也不能重复初始化。所有调用面都通过 pansouHooks 换成假实现。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"qas-poc/pansoubridge"
	"qas-poc/quark"
	"qas-poc/source"
)

// ---------- 假 bridge ----------

type fakePansou struct {
	mu sync.Mutex

	initErr    error
	initCalls  int
	initOpts   []pansoubridge.Options
	initAppata []string

	results      pansoubridge.Results
	searchFn     func(context.Context, string, pansoubridge.Query) (pansoubridge.Results, error)
	searchCalls  int
	keywords     []string
	queries      []pansoubridge.Query
	checkResults []pansoubridge.CheckResult
	checkFn      func(context.Context, []pansoubridge.CheckItem) ([]pansoubridge.CheckResult, error)
	checkCalls   int
	checkItems   []pansoubridge.CheckItem
	healthInfo   pansoubridge.HealthInfo
}

// installFakePansou replaces the bridge call surface for one test and restores it
// afterwards. Tests in this package do not call t.Parallel, so a package-level
// swap is safe and keeps the production call path untouched.
func installFakePansou(t *testing.T, fake *fakePansou) *fakePansou {
	t.Helper()
	original := pansouHooks
	t.Cleanup(func() { pansouHooks = original })
	pansouHooks = pansouBridgeHooks{
		init: func(appdata string, options pansoubridge.Options) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			fake.initCalls++
			fake.initOpts = append(fake.initOpts, options)
			fake.initAppata = append(fake.initAppata, appdata)
			return fake.initErr
		},
		search: func(ctx context.Context, keyword string, query pansoubridge.Query) (pansoubridge.Results, error) {
			fake.mu.Lock()
			fake.searchCalls++
			fake.keywords = append(fake.keywords, keyword)
			fake.queries = append(fake.queries, query)
			fn := fake.searchFn
			results := fake.results
			fake.mu.Unlock()
			if fn != nil {
				return fn(ctx, keyword, query)
			}
			return results, nil
		},
		check: func(ctx context.Context, items []pansoubridge.CheckItem) ([]pansoubridge.CheckResult, error) {
			fake.mu.Lock()
			fake.checkCalls++
			fake.checkItems = append(fake.checkItems, items...)
			fn := fake.checkFn
			results := fake.checkResults
			fake.mu.Unlock()
			if fn != nil {
				return fn(ctx, items)
			}
			return results, nil
		},
		health: func() pansoubridge.HealthInfo {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			return fake.healthInfo
		},
	}
	return fake
}

func (f *fakePansou) snapshot() (int, int, []pansoubridge.Query, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initCalls, f.searchCalls, append([]pansoubridge.Query(nil), f.queries...), append([]string(nil), f.keywords...)
}

func (f *fakePansou) options() []pansoubridge.Options {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pansoubridge.Options(nil), f.initOpts...)
}

func (f *fakePansou) checkedItems() []pansoubridge.CheckItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pansoubridge.CheckItem(nil), f.checkItems...)
}

// ---------- 配置与请求辅助 ----------

const cloudSaverDisabled = `{"enable": false, "server": "", "username": "", "password": "", "token": ""}`

// pansouRuntimeConfig 组装一份只带 PanSou 搜索源的配置。pansou 的 JSON 由调用方给，
// 这样每个用例都能精确表达 mode/embedded/server 的组合。
func pansouRuntimeConfig(pansou string) string {
	return `{
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "source": {
    "cloudsaver": ` + cloudSaverDisabled + `,
    "pansou": ` + pansou + `
  }
}`
}

func readJSONBody(t *testing.T, response *http.Response) map[string]any {
	t.Helper()
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode response (%d): %v: %s", response.StatusCode, err, raw)
	}
	return payload
}

func getAPI(t *testing.T, client *http.Client, base string, query url.Values, path string) (int, map[string]any) {
	t.Helper()
	target := base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	response, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, readJSONBody(t, response)
}

func postAPI(t *testing.T, client *http.Client, base, path string, body any) (int, map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Post(base+path, "application/json", bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, readJSONBody(t, response)
}

// dataOf 取 {success, data:{...}} 信封里的 data。
func dataOf(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	data, ok := payload["data"].(map[string]any)
	if !ok {
		t.Fatalf("payload has no data object: %v", payload)
	}
	return data
}

func resultList(t *testing.T, data map[string]any) []map[string]any {
	t.Helper()
	raw, ok := data["results"].([]any)
	if !ok {
		t.Fatalf("data.results missing: %v", data)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("result is not an object: %v", item)
		}
		out = append(out, entry)
	}
	return out
}

// ---------- 配置 ----------

// 老配置（只有 enable/server，没有 mode/embedded）必须照旧工作，并且 ConfigView
// 要把内置默认档渲染出来（UI 的「设置 → 搜索源」靠它画控件）。
func TestPansouConfigDefaultsMergeIntoLegacyConfig(t *testing.T) {
	// 老配置缺 mode ⇒ auto ⇒ 内置优先，启动时就会 Init；用假 bridge 保持用例不
	// 依赖进程级单例。
	installFakePansou(t, &fakePansou{})
	legacy := pansouRuntimeConfig(`{"enable": true, "server": "http://127.0.0.1:50080"}`)
	_, ts := newTestServerWithConfig(t, legacy)
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, nil, "/api/config")
	if status != http.StatusOK {
		t.Fatalf("GET /api/config = %d", status)
	}
	view := dataOf(t, payload)
	sources, ok := view["source"].(map[string]any)
	if !ok {
		t.Fatalf("source missing: %v", view)
	}
	pansou, ok := sources["pansou"].(map[string]any)
	if !ok {
		t.Fatalf("source.pansou missing: %v", sources)
	}
	if got := pansou["mode"]; got != source.PanSouModeAuto {
		t.Fatalf("source.pansou.mode = %v, want %q", got, source.PanSouModeAuto)
	}
	if got := pansou["server"]; got != "http://127.0.0.1:50080" {
		t.Fatalf("老的 server 字段被改动了: %v", got)
	}
	embedded, ok := pansou["embedded"].(map[string]any)
	if !ok {
		t.Fatalf("source.pansou.embedded missing: %v", pansou)
	}
	want := map[string]float64{
		"cache_max_size_mb":              64,
		"outbound_concurrency":           8,
		"background_workers":             8,
		"background_tasks":               32,
		"batch_timeout_seconds":          20,
		"plugin_timeout_seconds":         10,
		"async_response_timeout_seconds": 8,
	}
	for key, value := range want {
		if got := embedded[key]; got != value {
			t.Fatalf("embedded.%s = %v, want %v (embedded=%v)", key, got, value, embedded)
		}
	}
	// plugins 默认空数组 = 全部可启用（内置 21 个）：不许替用户预勾一堆名字，
	// 否则以后加插件时老配置会被"冻"在旧名单上。
	if plugins, ok := embedded["plugins"].([]any); !ok || len(plugins) != 0 {
		t.Fatalf("embedded.plugins = %v, want []", embedded["plugins"])
	}
	if channels, ok := embedded["channels"].([]any); !ok || len(channels) != 0 {
		t.Fatalf("embedded.channels = %v, want []", embedded["channels"])
	}
}

// defaultSources() 的 embedded 默认档：plugins 空数组（= 全部可启用）与 8 秒异步窗口。
// 这两个值同时被 buildPansouOptions 兜底、被 pansoubridge 内置默认兜底，三处必须一致。
func TestDefaultPanSouEmbeddedDefaults(t *testing.T) {
	pansou, ok := defaultSources()["pansou"].(map[string]any)
	if !ok {
		t.Fatal("defaultSources() 缺少 source.pansou")
	}
	embedded, ok := pansou["embedded"].(map[string]any)
	if !ok {
		t.Fatal("defaultSources() 缺少 source.pansou.embedded")
	}
	if plugins, ok := embedded["plugins"].([]any); !ok || len(plugins) != 0 {
		t.Fatalf("embedded.plugins = %v, want []（空 = 全部可启用）", embedded["plugins"])
	}
	if got := embedded["async_response_timeout_seconds"]; got != 8 {
		t.Fatalf("embedded.async_response_timeout_seconds = %v, want 8", got)
	}
}

// 老配置缺 embedded 段时，运行时（buildPansouOptions）必须兜同样的默认值。
func TestPansouEmbeddedDefaultsWhenConfigOmitsThem(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{})
	newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))

	opts := fake.options()
	if len(opts) != 1 {
		t.Fatalf("Init calls = %d, want 1", len(opts))
	}
	got := opts[0]
	if got.CacheMaxSizeMB != 64 || got.OutboundMaxConcurrency != 8 {
		t.Fatalf("options = %+v", got)
	}
	if got.AsyncMaxBackgroundWorkers != 8 || got.AsyncMaxBackgroundTasks != 32 {
		t.Fatalf("background pool = %d/%d", got.AsyncMaxBackgroundWorkers, got.AsyncMaxBackgroundTasks)
	}
	if got.AsyncResponseTimeout != 8*time.Second || got.PluginBatchTimeout != 20*time.Second || got.PluginTimeout != 10*time.Second {
		t.Fatalf("timeouts = %v/%v/%v", got.AsyncResponseTimeout, got.PluginBatchTimeout, got.PluginTimeout)
	}
	if len(got.Channels) != 0 || got.ProxyURL != "" {
		t.Fatalf("channels/proxy = %v/%q", got.Channels, got.ProxyURL)
	}
}

// embedded.proxy_url 与并发/缓存上限必须真的传进 Init，而不是只存在配置里。
func TestPansouEmbeddedConfigReachesBridgeOptions(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{})
	newTestServerWithConfig(t, pansouRuntimeConfig(`{
	  "enable": true,
	  "mode": "embedded",
	  "embedded": {"cache_max_size_mb": 32, "outbound_concurrency": 2, "channels": ["ch1"], "proxy_url": "http://127.0.0.1:7890"}
	}`))

	opts := fake.options()
	if len(opts) != 1 {
		t.Fatalf("Init calls = %d, want 1", len(opts))
	}
	got := opts[0]
	if got.CacheMaxSizeMB != 32 || got.OutboundMaxConcurrency != 2 {
		t.Fatalf("options = %+v", got)
	}
	if len(got.Channels) != 1 || got.Channels[0] != "ch1" {
		t.Fatalf("channels = %v", got.Channels)
	}
	if got.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("proxy = %q", got.ProxyURL)
	}
}

// ---------- 启动降级 ----------

// Init 失败不能阻止控制台启动：New 成功、健康检查 200 + reachable=false +
// effective_mode=failed、搜索给出可执行错误（不是 500）。
func TestPansouInitFailureDegradesWithoutBlockingConsole(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{initErr: errors.New("插件白名单与二进制没有交集")})
	instance, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	client := loginClient(t, ts.URL)

	if ready, err := instance.pansouStatus(); ready || err == nil {
		t.Fatalf("pansouStatus = %v/%v, want not ready + error", ready, err)
	}
	if calls, _, _, _ := fake.snapshot(); calls != 1 {
		t.Fatalf("Init calls = %d, want 1（失败也不重试）", calls)
	}

	status, payload := getAPI(t, client, ts.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("health = %d, want 200（降级不是 5xx）", status)
	}
	health := dataOf(t, payload)
	if health["reachable"] != false {
		t.Fatalf("reachable = %v, want false", health["reachable"])
	}
	if effective, _ := health["effective_mode"].(string); effective != "failed" {
		t.Fatalf("effective_mode = %q, want failed（mode=embedded 失败，不偷偷换源）", effective)
	}
	errorText, _ := health["embedded_error"].(string)
	if !strings.Contains(errorText, "插件白名单") {
		t.Fatalf("embedded_error = %q", errorText)
	}

	searchStatus, searchPayload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜"}}, "/api/search")
	if searchStatus != http.StatusBadRequest {
		t.Fatalf("search = %d, want 400（清晰错误，不是 500）", searchStatus)
	}
	message, _ := searchPayload["message"].(string)
	if !strings.Contains(message, "内置 PanSou 不可用") || !strings.Contains(message, "mode=embedded") {
		t.Fatalf("message = %q", message)
	}
}

// 同一进程里已有 bridge（ErrAlreadyInitialized）时沿用它，而不是把搜索降级。
func TestPansouAlreadyInitializedIsTreatedAsReady(t *testing.T) {
	installFakePansou(t, &fakePansou{initErr: pansoubridge.ErrAlreadyInitialized})
	instance, _ := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	if ready, err := instance.pansouStatus(); !ready || err != nil {
		t.Fatalf("pansouStatus = %v/%v, want ready", ready, err)
	}
}

// ---------- auto 语义：内置优先 ----------

// auto（缺键/未知）是**内置优先**：即使还留着远程 server，也要先 Init 内置并走
// bridge；远程实例只有在内置 Init 失败时才被用到。这一版的目标是去掉外部容器，
// 所以不能让"老配置里 server 还指向容器"的现场升级后依旧打远程。
func TestAutoPrefersEmbeddedOverConfiguredRemote(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{results: bridgeFixture()})
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "server": "`+panSou.URL+`"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-auto-embedded"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d: %v", status, payload)
	}
	data := dataOf(t, payload)
	if data["mode"] != source.PanSouModeEmbedded {
		t.Fatalf("mode = %v, want embedded（auto 必须内置优先）", data["mode"])
	}
	results := resultList(t, data)
	if len(results) != 1 || results[0]["shareurl"] != "https://pan.quark.cn/s/aaa" {
		t.Fatalf("results = %v, want 来自内置 bridge 的那条", results)
	}
	if _, calls := probe.snapshot(t); calls != 0 {
		t.Fatalf("auto 内置可用时不该打远程实例，实际 %d 次", calls)
	}
	if _, searchCalls, _, _ := fake.snapshot(); searchCalls != 1 {
		t.Fatalf("bridge search calls = %d, want 1", searchCalls)
	}

	status, payload = getAPI(t, client, ts.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
	health := dataOf(t, payload)
	if health["effective_mode"] != "embedded" || health["reachable"] != true {
		t.Fatalf("health = %v", health)
	}
	if _, probed := health["remote"]; probed {
		t.Fatalf("auto 走内置时不该探测远程实例：%v", health)
	}
}

// auto 下 Init 失败才降级：搜索/health 都要明确指向远程实例，并带上内置失败原因。
func TestAutoFallsBackToRemoteWhenInitFails(t *testing.T) {
	installFakePansou(t, &fakePansou{initErr: errors.New("boom")})
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "server": "`+panSou.URL+`"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-auto-fallback"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d: %v", status, payload)
	}
	data := dataOf(t, payload)
	if data["mode"] != source.PanSouModeRemote {
		t.Fatalf("mode = %v, want remote（内置失败后 auto 降级）", data["mode"])
	}
	if len(resultList(t, data)) != 1 {
		t.Fatalf("results = %v, want 远程实例的 1 条", data["results"])
	}
	if _, calls := probe.snapshot(t); calls != 1 {
		t.Fatalf("remote calls = %d, want 1", calls)
	}

	status, payload = getAPI(t, client, ts.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
	health := dataOf(t, payload)
	if health["effective_mode"] != "remote" {
		t.Fatalf("effective_mode = %v, want remote", health["effective_mode"])
	}
	if errorText, _ := health["embedded_error"].(string); !strings.Contains(errorText, "boom") {
		t.Fatalf("embedded_error = %q（要能看出内置为什么起不来）", errorText)
	}
}

// mode=embedded 下 Init 失败只报错：不偷偷换远程实例，health 明确报 failed。
func TestEmbeddedModeNeverFallsBackToRemote(t *testing.T) {
	installFakePansou(t, &fakePansou{initErr: errors.New("boom")})
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded", "server": "`+panSou.URL+`"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-embedded-nofallback"}}, "/api/search")
	if status != http.StatusBadRequest {
		t.Fatalf("search = %d, want 400: %v", status, payload)
	}
	message, _ := payload["message"].(string)
	if !strings.Contains(message, "mode=embedded") {
		t.Fatalf("message = %q", message)
	}
	if _, calls := probe.snapshot(t); calls != 0 {
		t.Fatalf("mode=embedded 失败时偷用了远程实例 %d 次", calls)
	}

	status, payload = getAPI(t, client, ts.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
	health := dataOf(t, payload)
	if health["effective_mode"] != "failed" || health["reachable"] != false {
		t.Fatalf("health = %v, want effective_mode=failed + reachable=false", health)
	}
}

// ---------- 搜索 ----------

func bridgeFixture() pansoubridge.Results {
	return pansoubridge.Results{
		Keyword: "黑镜",
		Total:   1,
		Results: []pansoubridge.Result{{
			UniqueID: "plugin-a-1",
			Source:   "plugin:a",
			Title:    "黑镜 第七季",
			Content:  "1080P 更新中",
			Datetime: time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC),
			Tags:     []string{"1080P", "更新中"},
			Links: []pansoubridge.Link{{
				Type:     "quark",
				URL:      "https://pan.quark.cn/s/aaa",
				Password: "1234",
			}},
		}},
	}
}

// 内置模式：/api/search 直接打 bridge（不打远程实例），并认 kw/src/conc/refresh。
func TestEmbeddedSearchUsesBridgeAndForwardsParams(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{results: bridgeFixture()})
	// 配一个远程实例，用来证明 embedded 模式不会碰它。
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{
	  "enable": true,
	  "mode": "embedded",
	  "server": "`+panSou.URL+`"
	}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{
		"kw":          {"黑镜"},
		"cloud_types": {"quark"},
		"refresh":     {"1"},
		"src":         {"all"},
		"conc":        {"6"},
	}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d, want 200: %v", status, payload)
	}
	data := dataOf(t, payload)
	if data["keyword"] != "黑镜" {
		t.Fatalf("keyword = %v（kw 别名没生效）", data["keyword"])
	}
	if data["mode"] != source.PanSouModeEmbedded {
		t.Fatalf("mode = %v, want embedded", data["mode"])
	}
	if data["verify"] != false {
		t.Fatalf("verify = %v, want false（没传 verify=1）", data["verify"])
	}
	if data["filtered"] != float64(0) {
		t.Fatalf("filtered = %v", data["filtered"])
	}
	results := resultList(t, data)
	if len(results) != 1 {
		t.Fatalf("results = %v", results)
	}
	result := results[0]
	for key, want := range map[string]any{
		"shareurl":  "https://pan.quark.cn/s/aaa",
		"taskname":  "黑镜 第七季",
		"content":   "1080P 更新中",
		"datetime":  "2026-10-26 18:00:00",
		"channel":   "plugin:a",
		"source":    "PanSou",
		"disk_type": "quark",
		"password":  "1234",
	} {
		if result[key] != want {
			t.Fatalf("result.%s = %v, want %v (result=%v)", key, result[key], want, result)
		}
	}

	_, searchCalls, queries, keywords := fake.snapshot()
	if searchCalls != 1 || len(keywords) != 1 || keywords[0] != "黑镜" {
		t.Fatalf("bridge search calls = %d, keywords = %v", searchCalls, keywords)
	}
	query := queries[0]
	if len(query.CloudTypes) != 1 || query.CloudTypes[0] != "quark" {
		t.Fatalf("query.CloudTypes = %v", query.CloudTypes)
	}
	if !query.ForceRefresh || query.SourceType != "all" || query.Concurrency != 6 {
		t.Fatalf("query = %+v", query)
	}
	if _, calls := probe.snapshot(t); calls != 0 {
		t.Fatalf("embedded 模式打了远程实例 %d 次", calls)
	}

	// 内置模式不再套 QAS 的单飞缓存：同一关键词第二次仍然打 bridge（pansou 自己
	// 的两级缓存才是这一层的缓存），而且不带 refresh=1 时 ForceRefresh 必须是 false。
	status, _ = getAPI(t, client, ts.URL, url.Values{"kw": {"黑镜"}, "cloud_types": {"quark"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("second search = %d", status)
	}
	_, searchCalls, queries, _ = fake.snapshot()
	if searchCalls != 2 {
		t.Fatalf("bridge search calls = %d, want 2（内置模式不许再套 QAS 单飞缓存）", searchCalls)
	}
	if queries[1].ForceRefresh {
		t.Fatalf("第二次没有 refresh=1，ForceRefresh 必须是 false：%+v", queries[1])
	}
}

// 内置（bridge）与远程（HTTP 适配器）两条路径必须给前端同一个结果形状：
// 远程有的字段内置也必须有（字段只增不改）。
func TestEmbeddedAndRemoteSearchShareResultShape(t *testing.T) {
	installFakePansou(t, &fakePansou{results: bridgeFixture()})

	probe, panSou := newPanSouProbe(t)
	// 远程路径必须显式 mode=remote：auto 现在是"内置优先"，会走 bridge 而不碰实例。
	_, remoteServer := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "remote", "server": "`+panSou.URL+`"}`))
	remoteClient := loginClient(t, remoteServer.URL)
	remoteStatus, remotePayload := getAPI(t, remoteClient, remoteServer.URL, url.Values{"keyword": {"黑镜-shape-remote"}}, "/api/search")
	if remoteStatus != http.StatusOK {
		t.Fatalf("remote search = %d", remoteStatus)
	}
	remoteResults := resultList(t, dataOf(t, remotePayload))
	if len(remoteResults) != 1 {
		t.Fatalf("remote results = %v", remoteResults)
	}
	if _, calls := probe.snapshot(t); calls != 1 {
		t.Fatalf("remote upstream calls = %d, want 1", calls)
	}

	_, embeddedServer := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	embeddedClient := loginClient(t, embeddedServer.URL)
	embeddedStatus, embeddedPayload := getAPI(t, embeddedClient, embeddedServer.URL, url.Values{"keyword": {"黑镜-shape-embedded"}}, "/api/search")
	if embeddedStatus != http.StatusOK {
		t.Fatalf("embedded search = %d", embeddedStatus)
	}
	embeddedResults := resultList(t, dataOf(t, embeddedPayload))
	if len(embeddedResults) != 1 {
		t.Fatalf("embedded results = %v", embeddedResults)
	}

	for key := range remoteResults[0] {
		if _, ok := embeddedResults[0][key]; !ok {
			t.Fatalf("embedded 结果缺字段 %q：remote=%v embedded=%v", key, remoteResults[0], embeddedResults[0])
		}
	}
	for _, key := range []string{"shareurl", "taskname", "content", "datetime", "channel", "source", "disk_type"} {
		if _, ok := remoteResults[0][key]; !ok {
			t.Fatalf("remote 结果缺字段 %q：%v", key, remoteResults[0])
		}
	}
}

// remote 模式：src/conc 只在调用方显式给了才透传给上游；kw 与 keyword 同时给时
// keyword 胜出；不传新参数时上游查询串保持 P2-3 之前的样子。
func TestRemoteSearchForwardsSrcConcAndKwAlias(t *testing.T) {
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "remote", "server": "`+panSou.URL+`"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{
		"keyword": {"黑镜-remote-src"},
		"kw":      {"会被忽略"},
		"src":     {"tg"},
		"conc":    {"4"},
	}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d: %v", status, payload)
	}
	if got := dataOf(t, payload)["keyword"]; got != "黑镜-remote-src" {
		t.Fatalf("keyword = %v, want keyword 优先于 kw", got)
	}
	upstream, _ := probe.snapshot(t)
	if got := upstream.Get("kw"); got != "黑镜-remote-src" {
		t.Fatalf("upstream kw = %q, want keyword 的值", got)
	}
	if got := upstream.Get("src"); got != "tg" {
		t.Fatalf("upstream src = %q, want tg", got)
	}
	if got := upstream.Get("conc"); got != "4" {
		t.Fatalf("upstream conc = %q, want 4", got)
	}

	// 不传新参数：上游查询串里不该冒出 src/conc。
	legacyProbe, legacyPanSou := newPanSouProbe(t)
	_, legacyServer := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "remote", "server": "`+legacyPanSou.URL+`"}`))
	legacyClient := loginClient(t, legacyServer.URL)
	status, _ = getAPI(t, legacyClient, legacyServer.URL, url.Values{"keyword": {"黑镜-remote-legacy"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("legacy search = %d", status)
	}
	upstream, _ = legacyProbe.snapshot(t)
	if upstream.Has("src") || upstream.Has("conc") {
		t.Fatalf("legacy query leaks src/conc: %v", upstream)
	}
}

// 启动日志必须一行说清内置 pansou 的状态（安装完第一眼就能判断）。
func TestStartPansouLogsReadinessOrDegradation(t *testing.T) {
	installFakePansou(t, &fakePansou{healthInfo: pansoubridge.HealthInfo{
		Initialized:            true,
		Plugins:                []string{"a", "b"},
		CacheMaxSizeMB:         64,
		OutboundMaxConcurrency: 8,
	}})
	var ready bytes.Buffer
	readyServer := &Server{logger: log.New(&ready, "", 0), dataDir: t.TempDir()}
	readyServer.startPansou(source.PanSouConfig{Enable: true, Mode: source.PanSouModeEmbedded})
	if text := ready.String(); !strings.Contains(text, "已就绪（插件 2，缓存 64 MB，出口 8）") {
		t.Fatalf("ready log = %q", text)
	}

	// embedded 失败：不许偷偷换源，日志必须说清。
	installFakePansou(t, &fakePansou{initErr: errors.New("boom")})
	var embeddedFailed bytes.Buffer
	embeddedServer := &Server{logger: log.New(&embeddedFailed, "", 0), dataDir: t.TempDir()}
	embeddedServer.startPansou(source.PanSouConfig{Enable: true, Mode: source.PanSouModeEmbedded})
	if text := embeddedFailed.String(); !strings.Contains(text, "不可用（boom），mode=embedded 不降级到远程") {
		t.Fatalf("embedded failure log = %q", text)
	}

	// auto 失败 + 配了远程实例：明确写降级去向。
	installFakePansou(t, &fakePansou{initErr: errors.New("boom")})
	var autoDegraded bytes.Buffer
	autoServer := &Server{logger: log.New(&autoDegraded, "", 0), dataDir: t.TempDir()}
	autoServer.startPansou(source.PanSouConfig{Enable: true, Mode: source.PanSouModeAuto, Server: "http://127.0.0.1:50080"})
	if text := autoDegraded.String(); !strings.Contains(text, "不可用（boom），auto 已降级到远程") {
		t.Fatalf("auto degradation log = %q", text)
	}

	// mode=remote 与 enable=false 都不该 Init。
	installFakePansou(t, &fakePansou{})
	var remoteSkipped bytes.Buffer
	remoteServer := &Server{logger: log.New(&remoteSkipped, "", 0), dataDir: t.TempDir()}
	remoteServer.startPansou(source.PanSouConfig{Enable: true, Mode: source.PanSouModeRemote})
	if text := remoteSkipped.String(); !strings.Contains(text, "未启用（mode=remote）") {
		t.Fatalf("remote log = %q", text)
	}
	var disabledSkipped bytes.Buffer
	disabledServer := &Server{logger: log.New(&disabledSkipped, "", 0), dataDir: t.TempDir()}
	disabledServer.startPansou(source.PanSouConfig{Enable: false})
	if text := disabledSkipped.String(); !strings.Contains(text, "未启用（搜索源未启用") {
		t.Fatalf("disabled log = %q", text)
	}
}

// ---------- verify 过滤 ----------

// quarkTokenStub 模拟夸克 share/token：只有 pwd_id=goodshare 能拿到 stoken。
func quarkTokenStub(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/1/clouddrive/share/sharepage/token" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			PwdID string `json:"pwd_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if request.PwdID == "goodshare" {
			_, _ = w.Write([]byte(`{"status":200,"code":0,"message":"","data":{"stoken":"st","title":"黑镜 第七季"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":200,"code":41001,"message":"分享不存在","data":null}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// twoQuarkLinks 是远程 PanSou 的两条夸克链接（一好一坏）。
func twoQuarkLinks(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"merged_by_type":{"quark":[
		  {"url":"https://pan.quark.cn/s/goodshare","note":"好链接","datetime":"2026-10-26T10:00:00Z","source":"tg"},
		  {"url":"https://pan.quark.cn/s/badshare","note":"坏链接","datetime":"2026-10-26T09:00:00Z","source":"tg"}
		]}}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// verify=1：夸克链接优先走 QAS 自己的 GetStoken，失效的丢弃、其余保留。
func TestVerifyDropsBadQuarkLinksViaGetStoken(t *testing.T) {
	tokens := quarkTokenStub(t)
	panSou := twoQuarkLinks(t)
	config := `{
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "cookie": ["__pus=test-cookie"],
  "source": {"cloudsaver": ` + cloudSaverDisabled + `, "pansou": {"enable": true, "mode": "remote", "server": "` + panSou.URL + `"}}
}`
	instance, ts := newTestServerWithConfig(t, config)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(tokens.URL, tokens.URL)
		return client
	}
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-verify-quark"}, "verify": {"1"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d: %v", status, payload)
	}
	data := dataOf(t, payload)
	results := resultList(t, data)
	if len(results) != 1 || results[0]["shareurl"] != "https://pan.quark.cn/s/goodshare" {
		t.Fatalf("results = %v, want 只剩 goodshare", results)
	}
	if data["filtered"] != float64(1) {
		t.Fatalf("filtered = %v, want 1", data["filtered"])
	}
	if data["verify_available"] != true {
		t.Fatalf("verify_available = %v, want true", data["verify_available"])
	}
	if data["verify"] != true {
		t.Fatalf("verify = %v, want true（服务端确实执行了校验）", data["verify"])
	}
	if messages, _ := data["messages"].([]any); len(messages) != 0 {
		t.Fatalf("messages = %v（校验信息不该写进 messages）", messages)
	}
}

// verify=1 且没配 Cookie：非夸克链接走内置 pansou 的 Check，state=bad 丢弃。
func TestVerifyUsesBridgeCheckForNonQuarkLinks(t *testing.T) {
	const xunleiURL = "https://pan.xunlei.com/s/VNabc123"
	const ucURL = "https://drive.uc.cn/s/ucgood"
	fake := installFakePansou(t, &fakePansou{
		results: pansoubridge.Results{
			Results: []pansoubridge.Result{{
				UniqueID: "plugin-a-2",
				Source:   "plugin:a",
				Title:    "黑镜 第七季",
				Datetime: time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC),
				Links: []pansoubridge.Link{
					{Type: "xunlei", URL: xunleiURL, Password: "8888"},
					{Type: "uc", URL: ucURL},
				},
			}},
		},
		checkResults: []pansoubridge.CheckResult{
			{DiskType: "xunlei", URL: xunleiURL, State: "bad", Summary: "分享已失效"},
			{DiskType: "uc", URL: ucURL, State: "ok"},
		},
	})
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-verify-bridge"}, "verify": {"1"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d: %v", status, payload)
	}
	data := dataOf(t, payload)
	results := resultList(t, data)
	if len(results) != 1 || results[0]["shareurl"] != ucURL {
		t.Fatalf("results = %v, want 只剩 uc", results)
	}
	if data["filtered"] != float64(1) || data["verify_available"] != true {
		t.Fatalf("filtered/available = %v/%v", data["filtered"], data["verify_available"])
	}
	items := fake.checkedItems()
	if len(items) != 2 || items[0].DiskType != "xunlei" || items[1].DiskType != "uc" {
		t.Fatalf("bridge check items = %+v", items)
	}
	if items[0].Password != "8888" {
		t.Fatalf("bridge check 丢了分享密码：%+v", items[0])
	}
}

// 校验本身失败（网络）必须退化成"未过滤 + 提示"，不能 500、也不能把结果清空。
func TestVerifyNetworkFailureFallsBackToUnfiltered(t *testing.T) {
	panSou := twoQuarkLinks(t)
	config := `{
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "cookie": ["__pus=test-cookie"],
  "source": {"cloudsaver": ` + cloudSaverDisabled + `, "pansou": {"enable": true, "mode": "remote", "server": "` + panSou.URL + `"}}
}`
	instance, ts := newTestServerWithConfig(t, config)
	// 端口 1 上不会有监听：确定性制造拨号失败（不是 APIError）。
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL("http://127.0.0.1:1", "http://127.0.0.1:1")
		return client
	}
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-verify-network"}, "verify": {"1"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d, want 200（校验失败不许让搜索报错）: %v", status, payload)
	}
	data := dataOf(t, payload)
	results := resultList(t, data)
	if len(results) != 2 {
		t.Fatalf("results = %v, want 未过滤的 2 条", results)
	}
	if data["filtered"] != float64(0) {
		t.Fatalf("filtered = %v, want 0", data["filtered"])
	}
	if data["verify_available"] != false {
		t.Fatalf("verify_available = %v, want false", data["verify_available"])
	}
	note, _ := data["verify_note"].(string)
	if !strings.Contains(note, "网络异常") {
		t.Fatalf("verify_note = %q", note)
	}
	if messages, _ := data["messages"].([]any); len(messages) != 0 {
		t.Fatalf("messages = %v（退化提示只走 verify_note）", messages)
	}
}

// Cookie 失效（31001 登录失效）不能被当成"每条链接都坏了"：否则一次 verify
// 就会把搜索结果全清空。这里必须退化成未过滤 + 提示。
func TestVerifyExpiredCookieFallsBackToUnfiltered(t *testing.T) {
	expired := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":200,"code":31001,"message":"登录失效","data":null}`))
	}))
	defer expired.Close()

	panSou := twoQuarkLinks(t)
	config := `{
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "cookie": ["__pus=expired-cookie"],
  "source": {"cloudsaver": ` + cloudSaverDisabled + `, "pansou": {"enable": true, "mode": "remote", "server": "` + panSou.URL + `"}}
}`
	instance, ts := newTestServerWithConfig(t, config)
	instance.newClient = func(cookie string) *quark.Client {
		client := quark.New(cookie)
		client.SetBaseURL(expired.URL, expired.URL)
		return client
	}
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-verify-expired"}, "verify": {"1"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d, want 200", status)
	}
	data := dataOf(t, payload)
	if len(resultList(t, data)) != 2 || data["filtered"] != float64(0) {
		t.Fatalf("data = %v, want 未过滤的 2 条", data)
	}
	note, _ := data["verify_note"].(string)
	if !strings.Contains(note, "Cookie") {
		t.Fatalf("verify_note = %q", note)
	}
}

// 没有任何校验器时 verify 只是"什么都不做 + verify_available=false"，不报错、不多打上游。
func TestVerifyWithoutAnyVerifierLeavesResultsAlone(t *testing.T) {
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "remote", "server": "`+panSou.URL+`"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, url.Values{"keyword": {"黑镜-verify-none"}, "verify": {"1"}}, "/api/search")
	if status != http.StatusOK {
		t.Fatalf("search = %d", status)
	}
	data := dataOf(t, payload)
	if len(resultList(t, data)) != 1 || data["filtered"] != float64(0) || data["verify_available"] != false {
		t.Fatalf("data = %v", data)
	}
	if _, calls := probe.snapshot(t); calls != 1 {
		t.Fatalf("upstream calls = %d, want 1（没有校验器就不该再打上游）", calls)
	}
}

// ---------- POST /api/links/check ----------

func TestLinksCheckRejectsOversizedBatchAndEmptyItems(t *testing.T) {
	installFakePansou(t, &fakePansou{})
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	client := loginClient(t, ts.URL)

	items := make([]map[string]any, maxLinkCheckItems+1)
	for i := range items {
		items[i] = map[string]any{"disk_type": "quark", "url": "https://pan.quark.cn/s/abc"}
	}
	status, payload := postAPI(t, client, ts.URL, "/api/links/check", map[string]any{"items": items})
	if status != http.StatusBadRequest {
		t.Fatalf("oversized batch = %d, want 400: %v", status, payload)
	}

	status, payload = postAPI(t, client, ts.URL, "/api/links/check", map[string]any{"items": []any{}})
	if status != http.StatusBadRequest {
		t.Fatalf("empty items = %d, want 400: %v", status, payload)
	}
}

func TestLinksCheckReturns503WhenEmbeddedNotConfigured(t *testing.T) {
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "remote", "server": "http://127.0.0.1:50080"}`))
	client := loginClient(t, ts.URL)

	status, payload := postAPI(t, client, ts.URL, "/api/links/check", map[string]any{
		"items": []map[string]any{{"disk_type": "quark", "url": "https://pan.quark.cn/s/abc"}},
	})
	if status != http.StatusServiceUnavailable {
		t.Fatalf("links/check = %d, want 503: %v", status, payload)
	}
	// 文案要"说清楚为什么"：指出当前 mode，并给出替代方案。
	message, _ := payload["message"].(string)
	if !strings.Contains(message, "只在内置模式下可用") || !strings.Contains(message, "mode=remote") {
		t.Fatalf("message = %q", message)
	}
}

func TestLinksCheckUsesBridgeAndInfersDiskType(t *testing.T) {
	fake := installFakePansou(t, &fakePansou{
		checkResults: []pansoubridge.CheckResult{
			{DiskType: "quark", URL: "https://pan.quark.cn/s/abc", State: "ok"},
			{DiskType: "xunlei", URL: "https://pan.xunlei.com/s/VN1", State: "locked"},
		},
	})
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	client := loginClient(t, ts.URL)

	status, payload := postAPI(t, client, ts.URL, "/api/links/check", map[string]any{
		"items": []map[string]any{
			{"disk_type": "quark", "url": "https://pan.quark.cn/s/abc"},
			{"url": "https://pan.xunlei.com/s/VN1", "password": "8888"},
		},
	})
	if status != http.StatusOK {
		t.Fatalf("links/check = %d: %v", status, payload)
	}
	data := dataOf(t, payload)
	if data["mode"] != "embedded" || data["total"] != float64(2) {
		t.Fatalf("data = %v", data)
	}
	results, ok := data["results"].([]any)
	if !ok || len(results) != 2 {
		t.Fatalf("results = %v", data["results"])
	}
	items := fake.checkedItems()
	if len(items) != 2 || items[0].DiskType != "quark" || items[1].DiskType != "xunlei" {
		t.Fatalf("check items = %+v", items)
	}
	if items[1].Password != "8888" {
		t.Fatalf("password = %q", items[1].Password)
	}
}

// ---------- GET /api/pansou/health ----------

func TestHealthEmbeddedReportsBridgeInfoAndWarnsOnEnvProxy(t *testing.T) {
	installFakePansou(t, &fakePansou{healthInfo: pansoubridge.HealthInfo{
		Initialized:            true,
		Plugins:                []string{"a", "b"},
		Whitelist:              []string{"a", "b"},
		ImportedCount:          2,
		CacheMaxSizeMB:         64,
		OutboundMaxConcurrency: 8,
		ProxyURL:               "http://127.0.0.1:7890",
		ProxySource:            pansoubridge.ProxySourceEnv,
		PluginBatchTimeout:     20 * time.Second,
	}})
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
	data := dataOf(t, payload)
	if data["mode"] != "embedded" || data["effective_mode"] != "embedded" || data["reachable"] != true {
		t.Fatalf("data = %v", data)
	}
	embedded, ok := data["embedded"].(map[string]any)
	if !ok {
		t.Fatalf("embedded = %v", data["embedded"])
	}
	if embedded["proxy_source"] != "env" || embedded["cache_max_size_mb"] != float64(64) {
		t.Fatalf("embedded = %v", embedded)
	}
	warnings, ok := data["warnings"].([]any)
	if !ok || len(warnings) == 0 {
		t.Fatalf("warnings = %v（env 代理必须作为告警暴露）", data["warnings"])
	}
	found := false
	for _, warning := range warnings {
		if text, _ := warning.(string); strings.Contains(text, "环境变量") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v, want 环境变量告警", warnings)
	}
}

// 部分白名单：available_plugins 仍是编译全集（21），plugins 是本次生效的交集，
// whitelist 原样回显，missing 列出白名单里没编进二进制的名字。UI 画"能开哪些源"
// 只能读 available_plugins——读 plugins 会把"关掉了"误画成"这台机器没有"。
func TestHealthEmbeddedExposesAvailablePluginsAndWhitelist(t *testing.T) {
	available := append([]string(nil), pansoubridge.DefaultPlugins...)
	installFakePansou(t, &fakePansou{healthInfo: pansoubridge.HealthInfo{
		Initialized:            true,
		AvailablePlugins:       available,
		ImportedCount:          len(available),
		Whitelist:              []string{"quark4k", "weibo", "didiuan"},
		Plugins:                []string{"quark4k", "weibo"},
		Missing:                []string{"didiuan"},
		CacheMaxSizeMB:         64,
		OutboundMaxConcurrency: 8,
	}})
	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "embedded"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
	embedded, ok := dataOf(t, payload)["embedded"].(map[string]any)
	if !ok {
		t.Fatalf("embedded = %v", dataOf(t, payload)["embedded"])
	}
	if got := embedded["available_plugins"]; got == nil {
		t.Fatalf("embedded.available_plugins 缺失: %v", embedded)
	}
	availableJSON, _ := embedded["available_plugins"].([]any)
	if len(availableJSON) != len(pansoubridge.DefaultPlugins) || len(availableJSON) != 21 {
		t.Fatalf("available_plugins = %v（%d 个），want %d 个",
			embedded["available_plugins"], len(availableJSON), len(pansoubridge.DefaultPlugins))
	}
	if got := embedded["imported_count"]; got != float64(len(pansoubridge.DefaultPlugins)) {
		t.Fatalf("imported_count = %v", got)
	}
	if got := embedded["plugins"].([]any); len(got) != 2 || got[0] != "quark4k" || got[1] != "weibo" {
		t.Fatalf("plugins = %v, want 本次生效的交集 [quark4k weibo]", got)
	}
	// whitelist 必须原样回显（含拼错的名字），不排序也不裁剪。
	whitelist, _ := embedded["whitelist"].([]any)
	if len(whitelist) != 3 || whitelist[0] != "quark4k" || whitelist[1] != "weibo" || whitelist[2] != "didiuan" {
		t.Fatalf("whitelist = %v, want [quark4k weibo didiuan]", embedded["whitelist"])
	}
	missing, _ := embedded["missing"].([]any)
	if len(missing) != 1 || missing[0] != "didiuan" {
		t.Fatalf("missing = %v, want [didiuan]", embedded["missing"])
	}
}

func TestHealthRemoteProbesUpstreamAndNeverReturns500(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","plugins_enabled":true}`))
	}))
	defer upstream.Close()

	_, ts := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "remote", "server": "`+upstream.URL+`"}`))
	client := loginClient(t, ts.URL)

	status, payload := getAPI(t, client, ts.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
	data := dataOf(t, payload)
	if data["mode"] != "remote" || data["effective_mode"] != "remote" || data["reachable"] != true {
		t.Fatalf("data = %v", data)
	}
	remote, ok := data["remote"].(map[string]any)
	if !ok || remote["status"] != float64(http.StatusOK) || remote["upstream_status"] != "ok" {
		t.Fatalf("remote = %v", data["remote"])
	}

	// 远程实例不可达：仍然 200，只是 reachable=false。
	_, broken := newTestServerWithConfig(t, pansouRuntimeConfig(`{"enable": true, "mode": "remote", "server": "http://127.0.0.1:1"}`))
	brokenClient := loginClient(t, broken.URL)
	status, payload = getAPI(t, brokenClient, broken.URL, nil, "/api/pansou/health")
	if status != http.StatusOK {
		t.Fatalf("broken health = %d, want 200", status)
	}
	data = dataOf(t, payload)
	if data["reachable"] != false {
		t.Fatalf("reachable = %v, want false", data["reachable"])
	}
	remote, _ = data["remote"].(map[string]any)
	if errorText, _ := remote["error"].(string); errorText == "" {
		t.Fatalf("remote = %v, want error", remote)
	}
}
