// Package source ports the CloudSaver and PanSou share search clients.
//
// Since P2-3 every backend is a Provider; Search/SearchContext keep the old
// signature so existing call sites do not change behaviour. Retry, single-flight
// caching and multi-instance fallback live in this package and stay dependency
// free (no singleflight/cache module).
package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Result struct {
	ShareURL string   `json:"shareurl"`
	TaskName string   `json:"taskname"`
	Content  string   `json:"content"`
	Datetime string   `json:"datetime"`
	Channel  string   `json:"channel"`
	Source   string   `json:"source"`
	Tags     []string `json:"tags,omitempty"`
	// DiskType 是网盘类型（pansou 的 quark/uc/aliyun/…）。老调用方可以忽略它；
	// 内置 pansou 路径与远程合并路径都会填，/api/links/check 与 verify 过滤靠它
	// 决定"哪条链接能被谁校验"。
	DiskType string `json:"disk_type,omitempty"`
	// Password 是链接自带的分享密码（pansou 的 merged_by_type 里有就带上）。
	Password string `json:"password,omitempty"`
	// ResultID 是下歌吧等“先搜索、后取链”来源的候选标识。搜索阶段
	// ShareURL 为空；ResolveRequired 为 true 时必须由 /api/search/resolve
	// 换取真实链接，不能靠拼接或猜测。
	ResultID        string `json:"result_id,omitempty"`
	ResolveRequired bool   `json:"resolve_required,omitempty"`
	// State 是来源自身已经完成的轻量校验结果（ok/bad/uncertain）。
	State string `json:"state,omitempty"`
}

type CloudSaverConfig struct {
	Enable bool   `json:"enable"`
	Server string `json:"server"`
	// Servers 是多个 CloudSaver 实例，按顺序尝试；server 视为 servers[0]。
	Servers  []string `json:"servers,omitempty"`
	Username string   `json:"username"`
	Password string   `json:"password"`
	Token    string   `json:"token"`
}

type PanSouConfig struct {
	Enable bool   `json:"enable"`
	Server string `json:"server"`
	// Servers 是多个 PanSou 实例，按顺序尝试；server 视为 servers[0]。
	Servers []string `json:"servers,omitempty"`
	// Mode 选择用哪种 pansou：auto（默认）/ embedded（进程内 bridge）/
	// remote（HTTP 适配器，即 server/servers）。空值与未知值都按 auto 处理，
	// 所以老配置（没有这个键）照旧工作。
	Mode string `json:"mode,omitempty"`
	// Embedded 是内置 pansou 的参数；remote 模式忽略它。
	Embedded PanSouEmbeddedConfig `json:"embedded,omitempty"`
}

// XiagebaConfig configures the optional low-frequency Xiageba search source.
// It is intentionally independent from PanSou: Xiageba returns internal result
// ids which must be resolved separately before they become share links.
type XiagebaConfig struct {
	Enable bool   `json:"enable"`
	Server string `json:"server"`
}

// pansou 的三种运行模式。auto 的判定见 server 侧的 wantsEmbedded：
// 显式配了远程实例就走远程（旧行为不变），否则内置可用就用内置。
const (
	PanSouModeAuto     = "auto"
	PanSouModeEmbedded = "embedded"
	PanSouModeRemote   = "remote"
)

// PanSouEmbeddedConfig 是内置 pansou 的档位。零值字段一律落到内置默认档
// （64MB / 出口 8 / 后台 8+32 / 批任务 20s / 单插件 10s / 异步窗口 8s），
// 不会回落到 pansou 独立部署的默认值。
type PanSouEmbeddedConfig struct {
	// Plugins 是插件白名单；空表示用 bridge 的内置白名单（73 个插件，
	// 上游 main.go 全量减去 diduan / gying；见 poc/pansoubridge/plugins.go）。
	Plugins []string `json:"plugins,omitempty"`
	// Channels 是要搜索的 TG 频道；内置模式默认空（只用插件，不打 t.me）。
	Channels []string `json:"channels,omitempty"`
	// ProxyURL 是内置 pansou 的出口代理；空 = 直连且不继承环境变量。
	ProxyURL                    string `json:"proxy_url,omitempty"`
	CacheMaxSizeMB              int    `json:"cache_max_size_mb,omitempty"`
	OutboundConcurrency         int    `json:"outbound_concurrency,omitempty"`
	BackgroundWorkers           int    `json:"background_workers,omitempty"`
	BackgroundTasks             int    `json:"background_tasks,omitempty"`
	BatchTimeoutSeconds         int    `json:"batch_timeout_seconds,omitempty"`
	PluginTimeoutSeconds        int    `json:"plugin_timeout_seconds,omitempty"`
	AsyncResponseTimeoutSeconds int    `json:"async_response_timeout_seconds,omitempty"`
}

// ModeOrDefault normalises the configured mode. Unknown values fall back to auto
// so a typo (or an old config without the key) never disables search.
func (p PanSouConfig) ModeOrDefault() string {
	switch strings.ToLower(strings.TrimSpace(p.Mode)) {
	case PanSouModeEmbedded:
		return PanSouModeEmbedded
	case PanSouModeRemote:
		return PanSouModeRemote
	default:
		return PanSouModeAuto
	}
}

type Options struct {
	CloudSaver CloudSaverConfig
	PanSou     PanSouConfig
	Xiageba    XiagebaConfig
	HTTP       *http.Client
}

// httpClient keeps the historical default (20s) when the caller passes nil.
func httpClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// Endpoints returns the ordered upstream list. The legacy server field counts as
// servers[0], then every entry of servers keeps its position; blanks, duplicates
// and a missing scheme are normalised away.
func (c CloudSaverConfig) Endpoints() []string {
	return normalizeEndpoints(append([]string{c.Server}, c.Servers...))
}

// Endpoints returns the ordered upstream list; see CloudSaverConfig.Endpoints.
func (p PanSouConfig) Endpoints() []string {
	return normalizeEndpoints(append([]string{p.Server}, p.Servers...))
}

func normalizeEndpoints(endpoints []string) []string {
	seen := make(map[string]bool, len(endpoints))
	out := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" {
			continue
		}
		if !strings.Contains(endpoint, "://") {
			endpoint = "http://" + endpoint
		}
		endpoint = strings.TrimRight(endpoint, "/")
		if endpoint == "" || endpoint == "http:" || endpoint == "https:" || seen[endpoint] {
			continue
		}
		seen[endpoint] = true
		out = append(out, endpoint)
	}
	return out
}

const (
	// maxRetries is how many times one endpoint is retried: the first call plus
	// these retries (P2-3 要求「重试 3 次」).
	maxRetries  = 3
	maxAttempts = 1 + maxRetries
	// retryBaseDelay/retryMaxDelay shape the exponential backoff.
	retryBaseDelay = 100 * time.Millisecond
	retryMaxDelay  = time.Second
	// retryBudget caps the wall-clock time one endpoint may spend retrying, so a
	// single /api/search never hangs for minutes on a flapping upstream.
	retryBudget = 6 * time.Second
	// cacheTTL keeps a successful (source, keyword, deep) answer warm.
	cacheTTL = 5 * time.Minute
)

// QueryOptions carries the optional /api/search parameters. Every field is
// optional and empty values reproduce the pre-P2-3 behaviour.
type QueryOptions struct {
	// Deep is the legacy deep flag. PanSou maps deep=1 onto refresh=true.
	Deep bool
	// Refresh forces the upstream to bypass its own cache.
	Refresh bool
	// Channels limits the upstream to TG channel sources.
	Channels []string
	// Plugins limits the upstream to the named plugins.
	Plugins []string
	// CloudTypes limits the upstream to these netdisk types; empty means quark,
	// which is what the pre-P2-3 client always sent.
	CloudTypes []string
	// SourceType 对应 pansou 的 src（"plugin" | "tg" | "all"）；空表示沿用后端默认。
	SourceType string
	// Concurrency 对应 pansou 的 conc（插件并发上限）；0 表示后端默认。
	Concurrency int
	// Verify 表示调用方要求过滤失效链接。**它不参与本包的结果缓存**：
	// 过滤发生在 server 侧、缓存层之后（见 server/handlers_search.go 的
	// filterVerifiedResults）。这样打开/关闭 verify 都不会互相吃到对方的缓存，
	// 也不需要把 verify 塞进 providerCacheKey——pansou 自己的两级缓存同样在
	// 校验之前，所以连 pansou 的缓存键也不需要它（修正 docs/qas-next.md 0.3 的待办）。
	Verify bool
}

// QueryFromValues parses GET /api/search query parameters. All parameters are
// optional; missing values keep today's behaviour (cloud_types defaults to quark
// inside the PanSou provider).
func QueryFromValues(values url.Values) QueryOptions {
	return QueryOptions{
		Deep:        boolValue(values.Get("deep")),
		Refresh:     boolValue(values.Get("refresh")),
		Verify:      boolValue(values.Get("verify")),
		Channels:    listValue(values.Get("channels")),
		Plugins:     listValue(values.Get("plugins")),
		CloudTypes:  listValue(values.Get("cloud_types")),
		SourceType:  strings.TrimSpace(values.Get("src")),
		Concurrency: intValue(values.Get("conc")),
	}
}

func boolValue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func listValue(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// intValue parses a non-negative integer query parameter; anything else is "unset".
func intValue(raw string) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

// Provider is one share-search backend. Implementations must be safe for
// concurrent use: /api/search may call the same provider from several requests.
type Provider interface {
	// Name identifies the provider in partial-failure messages and UI badges.
	Name() string
	// Search queries one keyword. The returned messages are non-fatal notes the
	// UI can show; a non-nil error means this provider produced nothing usable.
	Search(ctx context.Context, keyword string, query QueryOptions) ([]Result, []string, error)
}

// TokenReporter is implemented by providers that can refresh credentials while
// searching (CloudSaver login). Search surfaces that token so the caller can
// persist it.
type TokenReporter interface {
	Token() string
}

// endpointLister lets the cache key include the upstream list, so editing the
// settings never serves answers fetched from the previous instance.
type endpointLister interface {
	Endpoints() []string
}

// providerOrder fixes the merge order: duplicate links always resolve to the
// same source regardless of goroutine timing.
var providerOrder = []string{"CloudSaver", "PanSou", "下歌吧"}

// Search queries every enabled source in parallel and merges the results.
// It also returns partial-failure messages and a refreshed CloudSaver token.
func Search(keyword string, deep bool, opts Options) ([]Result, []string, string) {
	return SearchContext(context.Background(), keyword, QueryOptions{Deep: deep}, opts)
}

// SearchContext is Search with the caller's context and the extended per-request
// options. Providers are queried in parallel; results merge in providerOrder.
func SearchContext(ctx context.Context, keyword string, query QueryOptions, opts Options) ([]Result, []string, string) {
	type outcome struct {
		name    string
		results []Result
		notes   []string
		message string
		token   string
	}
	providers := providersFor(opts)
	if len(providers) == 0 {
		return nil, nil, ""
	}
	collected := make(chan outcome, len(providers))
	for _, provider := range providers {
		go func(provider Provider) {
			value, err := cachedSearch(ctx, provider, keyword, query)
			item := outcome{name: provider.Name(), results: value.results, notes: value.messages, token: value.token}
			if err != nil {
				item.message = provider.Name() + ": " + err.Error()
			}
			collected <- item
		}(provider)
	}
	// Collect first, then merge in a fixed source order.
	byName := make(map[string]outcome, len(providers))
	for i := 0; i < len(providers); i++ {
		item := <-collected
		byName[item.name] = item
	}
	var messages []string
	newToken := ""
	groups := make([][]Result, 0, len(providers))
	for _, name := range providerOrder {
		item, ok := byName[name]
		if !ok {
			continue
		}
		if item.message != "" {
			messages = append(messages, item.message)
		}
		messages = append(messages, item.notes...)
		if item.token != "" {
			newToken = item.token
		}
		groups = append(groups, item.results)
	}
	merged := MergeResults(groups)
	return merged, messages, newToken
}

// MergeResults folds per-provider result sets into the single list /api/search
// returns. groups must be in providerOrder: a repeated ShareURL keeps its first
// occurrence (so a link found by two sources always reports the same source
// regardless of goroutine timing) and the merged list sorts by Datetime
// descending. SearchContext and the embedded-pansou path in the server share it
// so both routes hand the UI the same order and shape.
func MergeResults(groups [][]Result) []Result {
	var merged []Result
	seen := map[string]bool{}
	for _, group := range groups {
		for _, result := range group {
			key := result.ShareURL
			if key == "" && result.ResultID != "" {
				key = strings.Join([]string{"result", strings.ToLower(result.Source), result.ResultID}, cacheKeySeparator)
			}
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, result)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].Datetime > merged[j].Datetime
	})
	return merged
}

func providersFor(opts Options) []Provider {
	var providers []Provider
	if opts.CloudSaver.Enable && len(opts.CloudSaver.Endpoints()) > 0 {
		providers = append(providers, NewCloudSaverProvider(opts.CloudSaver, opts.HTTP))
	}
	if opts.PanSou.Enable && len(opts.PanSou.Endpoints()) > 0 {
		providers = append(providers, NewPanSouProvider(opts.PanSou, opts.HTTP))
	}
	if opts.Xiageba.Enable {
		providers = append(providers, NewXiagebaProvider(opts.Xiageba, opts.HTTP))
	}
	return providers
}

// ---------- single-flight cache ----------

// cacheValue is what one successful search is remembered as.
type cacheValue struct {
	results  []Result
	messages []string
	token    string
}

func (v cacheValue) clone() cacheValue {
	return cacheValue{
		results:  cloneResults(v.results),
		messages: append([]string(nil), v.messages...),
		token:    v.token,
	}
}

func cloneResults(in []Result) []Result {
	if in == nil {
		return nil
	}
	out := make([]Result, len(in))
	for i, item := range in {
		out[i] = item
		out[i].Tags = append([]string(nil), item.Tags...)
	}
	return out
}

type cacheEntry struct {
	ready   chan struct{}
	value   cacheValue
	err     error
	done    bool
	expires time.Time
}

// searchCache is a hand-written single-flight cache: concurrent requests for the
// same key share one upstream call, and a successful answer stays warm for ttl.
// Failed loads are not cached, so the next request retries the upstream.
type searchCache struct {
	mu      sync.Mutex
	entries map[string]*cacheEntry
	ttl     time.Duration
	now     func() time.Time
}

const (
	cachePruneThreshold = 128
	// cacheKeySeparator cannot appear in a keyword, endpoint or parameter.
	cacheKeySeparator = "\x1f"
)

func newSearchCache(ttl time.Duration) *searchCache {
	return &searchCache{entries: make(map[string]*cacheEntry), ttl: ttl, now: time.Now}
}

var defaultSearchCache = newSearchCache(cacheTTL)

func cachedSearch(ctx context.Context, provider Provider, keyword string, query QueryOptions) (cacheValue, error) {
	return defaultSearchCache.do(ctx, providerCacheKey(provider, keyword, query), func(ctx context.Context) (cacheValue, error) {
		results, notes, err := provider.Search(ctx, keyword, query)
		if err != nil {
			return cacheValue{}, err
		}
		value := cacheValue{results: results, messages: notes}
		if reporter, ok := provider.(TokenReporter); ok {
			value.token = reporter.Token()
		}
		return value, nil
	})
}

// providerCacheKey is (source, keyword, deep) plus the endpoint list and the
// parameters that actually change the upstream answer.
// verify 故意不进 key：过滤发生在缓存之后的 server 侧（见 QueryOptions.Verify），
// 缓存里存的永远是未过滤的原始结果，所以开/关 verify 都不会吃错缓存。
func providerCacheKey(provider Provider, keyword string, query QueryOptions) string {
	endpoints := []string(nil)
	if lister, ok := provider.(endpointLister); ok {
		endpoints = lister.Endpoints()
	}
	parts := []string{
		provider.Name(),
		keyword,
		fmt.Sprintf("deep=%t", query.Deep),
		fmt.Sprintf("refresh=%t", query.Refresh),
		"channels=" + strings.Join(query.Channels, ","),
		"plugins=" + strings.Join(query.Plugins, ","),
		"cloud_types=" + strings.Join(query.CloudTypes, ","),
		"src=" + query.SourceType,
		fmt.Sprintf("conc=%d", query.Concurrency),
		"endpoints=" + strings.Join(endpoints, ","),
	}
	return strings.Join(parts, cacheKeySeparator)
}

// do runs load once per key. Waiting callers block on the same entry, so a burst
// of identical searches costs exactly one upstream call.
func (c *searchCache) do(ctx context.Context, key string, load func(context.Context) (cacheValue, error)) (cacheValue, error) {
	c.mu.Lock()
	now := c.now()
	if entry, ok := c.entries[key]; ok && (!entry.done || entry.expires.After(now)) {
		c.mu.Unlock()
		select {
		case <-entry.ready:
			return entry.value.clone(), entry.err
		case <-ctx.Done():
			return cacheValue{}, ctx.Err()
		}
	}
	c.pruneLocked(now)
	entry := &cacheEntry{ready: make(chan struct{})}
	c.entries[key] = entry
	c.mu.Unlock()

	value, err := load(ctx)

	c.mu.Lock()
	entry.value, entry.err, entry.done = value, err, true
	if err != nil {
		delete(c.entries, key)
	} else {
		entry.expires = c.now().Add(c.ttl)
	}
	c.mu.Unlock()
	close(entry.ready)
	return value.clone(), err
}

// pruneLocked drops expired entries once the map grows past the threshold, then
// enforces a hard cap on finished entries so a chatty keyword never leaks memory.
func (c *searchCache) pruneLocked(now time.Time) {
	if len(c.entries) < cachePruneThreshold {
		return
	}
	for key, entry := range c.entries {
		if entry.done && !entry.expires.After(now) {
			delete(c.entries, key)
		}
	}
	for key, entry := range c.entries {
		if len(c.entries) < cachePruneThreshold {
			return
		}
		if entry.done {
			delete(c.entries, key)
		}
	}
}

// ---------- retry & fallback ----------

// HTTPError reports a non-2xx upstream response and keeps the raw status code so
// logs can tell 4xx (never retried) from 5xx (retried).
type HTTPError struct {
	StatusCode int
	Path       string
}

func (e *HTTPError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("上游返回状态码 %d", e.StatusCode)
	}
	return fmt.Sprintf("上游返回状态码 %d（%s）", e.StatusCode, e.Path)
}

// Retryable reports whether the status code suggests a transient failure.
func (e *HTTPError) Retryable() bool { return e.StatusCode >= 500 }

// NetworkError wraps transport-level failures: dial, TLS, timeout, truncated body.
type NetworkError struct {
	Path string
	Err  error
}

// net/http includes the complete request URL in url.Error. Provider endpoint
// URLs may carry query credentials, so retain only the transport cause.
func sanitizeNetworkCause(err error) error {
	var requestError *url.Error
	for errors.As(err, &requestError) {
		err = requestError.Err
	}
	return err
}

func (e *NetworkError) Error() string {
	if e.Path == "" {
		return "网络错误：" + e.Err.Error()
	}
	return "网络错误（" + e.Path + "）：" + e.Err.Error()
}

func (e *NetworkError) Unwrap() error { return e.Err }

func retryable(err error) bool {
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Retryable()
	}
	var netErr *NetworkError
	return errors.As(err, &netErr)
}

// retryDelay is the exponential backoff before attempt+1.
func retryDelay(attempt int) time.Duration {
	delay := retryBaseDelay << (attempt - 1)
	if delay > retryMaxDelay {
		return retryMaxDelay
	}
	return delay
}

// fetchFunc performs one upstream request against one endpoint.
type fetchFunc func(ctx context.Context, endpoint string) ([]Result, error)

// searchEndpoints tries every configured endpoint in order; each endpoint gets its
// own retry budget and the first success wins. Errors keep the endpoint (minus any
// credentials) and the original status code.
func searchEndpoints(ctx context.Context, endpoints []string, fetch fetchFunc) ([]Result, error) {
	endpoints = normalizeEndpoints(endpoints)
	if len(endpoints) == 0 {
		return nil, errors.New("没有可用的搜索实例，请到「设置 → 搜索源」填写 server 或 servers")
	}
	failures := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		results, err := retryEndpoint(ctx, endpoint, fetch)
		if err == nil {
			return results, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		failures = append(failures, safeEndpoint(endpoint)+"："+err.Error())
	}
	if len(failures) == 1 {
		return nil, errors.New(failures[0])
	}
	return nil, fmt.Errorf("全部 %d 个实例均失败：%s", len(failures), strings.Join(failures, "；"))
}

// retryEndpoint retries 5xx and network errors up to maxAttempts, with exponential
// backoff and a total-time cap. 4xx and parse errors fail immediately.
func retryEndpoint(ctx context.Context, endpoint string, fetch fetchFunc) ([]Result, error) {
	var lastErr error
	start := time.Now()
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		results, err := fetch(ctx, endpoint)
		if err == nil {
			return results, nil
		}
		lastErr = err
		if !retryable(err) || attempt == maxAttempts || ctx.Err() != nil {
			break
		}
		delay := retryDelay(attempt)
		if time.Since(start)+delay > retryBudget {
			break
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}

// safeEndpoint renders an endpoint for logs and errors without credentials.
func safeEndpoint(endpoint string) string {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// ---------- CloudSaver provider ----------

type cloudSaverProvider struct {
	cfg CloudSaverConfig
	// http is the caller-supplied client; nil means the 20s default.
	http *http.Client
	mu   sync.Mutex
	// token holds a credential refreshed by login during this Search.
	token string
}

// NewCloudSaverProvider returns the CloudSaver implementation of Provider.
func NewCloudSaverProvider(cfg CloudSaverConfig, client *http.Client) Provider {
	return &cloudSaverProvider{cfg: cfg, http: client}
}

func (p *cloudSaverProvider) Name() string { return "CloudSaver" }

func (p *cloudSaverProvider) Endpoints() []string { return p.cfg.Endpoints() }

// Token returns the token refreshed during the last Search, if any.
func (p *cloudSaverProvider) Token() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.token
}

func (p *cloudSaverProvider) setToken(token string) {
	p.mu.Lock()
	p.token = token
	p.mu.Unlock()
}

// Search ignores channels/plugins/cloud_types/refresh: CloudSaver's API has no
// equivalent parameters, so forwarding them would be a lie.
func (p *cloudSaverProvider) Search(ctx context.Context, keyword string, _ QueryOptions) ([]Result, []string, error) {
	results, err := searchEndpoints(ctx, p.cfg.Endpoints(), func(ctx context.Context, endpoint string) ([]Result, error) {
		client := &cloudSaverClient{cfg: p.cfg, http: p.client()}
		client.cfg.Server = endpoint
		items, token, err := client.searchOrLogin(ctx, keyword)
		if err != nil {
			return nil, err
		}
		if token != "" {
			p.setToken(token)
		}
		return items, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return results, nil, nil
}

func (p *cloudSaverProvider) client() *http.Client { return httpClient(p.http) }

type cloudSaverClient struct {
	cfg  CloudSaverConfig
	http *http.Client
}

func (c *cloudSaverClient) request(ctx context.Context, method, endpoint string, query url.Values, body any, token string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = strings.NewReader(string(encoded))
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.cfg.Server, "/")+endpoint, reader)
	if err != nil {
		return nil, err
	}
	request.URL.RawQuery = query.Encode()
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, &NetworkError{Path: endpoint, Err: sanitizeNetworkCause(err)}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, &NetworkError{Path: endpoint, Err: sanitizeNetworkCause(err)}
	}
	if response.StatusCode >= 400 {
		return nil, &HTTPError{StatusCode: response.StatusCode, Path: endpoint}
	}
	return raw, nil
}

func (c *cloudSaverClient) search(ctx context.Context, keyword, token string) ([]byte, error) {
	return c.request(ctx, http.MethodGet, "/api/search", url.Values{
		"keyword":       {keyword},
		"lastMessageId": {""},
	}, nil, token)
}

func (c *cloudSaverClient) login(ctx context.Context) (string, error) {
	raw, err := c.request(ctx, http.MethodPost, "/api/user/login", nil, map[string]string{
		"username": c.cfg.Username,
		"password": c.cfg.Password,
	}, "")
	if err != nil {
		return "", err
	}
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", err
	}
	if !response.Success || response.Data.Token == "" {
		return "", fmt.Errorf("登录失败: %s", response.Message)
	}
	return response.Data.Token, nil
}

func (c *cloudSaverClient) searchOrLogin(ctx context.Context, keyword string) ([]Result, string, error) {
	token := c.cfg.Token
	raw, err := c.search(ctx, keyword, token)
	if err != nil {
		return nil, "", err
	}
	results, message, ok := parseCloudSaver(raw)
	if ok {
		return results, "", nil
	}
	if message != "无效的 token" && message != "未提供 token" {
		return nil, "", fmt.Errorf("%s", message)
	}
	token, err = c.login(ctx)
	if err != nil {
		return nil, "", err
	}
	raw, err = c.search(ctx, keyword, token)
	if err != nil {
		return nil, "", err
	}
	results, message, ok = parseCloudSaver(raw)
	if !ok {
		return nil, "", fmt.Errorf("%s", message)
	}
	return results, token, nil
}

func parseCloudSaver(raw []byte) ([]Result, string, bool) {
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    []struct {
			List []struct {
				Title     string   `json:"title"`
				Content   string   `json:"content"`
				PubDate   string   `json:"pubDate"`
				ChannelID string   `json:"channelId"`
				Tags      []string `json:"tags"`
				Links     []struct {
					CloudType string `json:"cloudType"`
					Link      string `json:"link"`
				} `json:"cloudLinks"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, "响应解析失败", false
	}
	if !response.Success {
		return nil, response.Message, false
	}
	titleRe := regexp.MustCompile(`(?s)(名称|标题)[：:]?(.*)`)
	contentRe := regexp.MustCompile(`(?s)(描述|简介)[：:]?(.*)(链接|标签)`)
	var results []Result
	seen := map[string]bool{}
	for _, channel := range response.Data {
		for _, item := range channel.List {
			for _, link := range item.Links {
				if link.CloudType != "quark" || link.Link == "" || seen[link.Link] {
					continue
				}
				seen[link.Link] = true
				title := item.Title
				if match := titleRe.FindStringSubmatch(title); match != nil {
					title = match[2]
				}
				title = strings.TrimSpace(strings.ReplaceAll(title, "&amp;", "&"))
				content := item.Content
				if match := contentRe.FindStringSubmatch(content); match != nil {
					content = match[2]
				}
				content = strings.ReplaceAll(content, `<mark class="highlight">`, "")
				content = strings.TrimSpace(strings.ReplaceAll(content, "</mark>", ""))
				results = append(results, Result{
					ShareURL: link.Link,
					TaskName: title,
					Content:  content,
					Datetime: isoToCST(item.PubDate),
					Channel:  item.ChannelID,
					Source:   "CloudSaver",
					Tags:     item.Tags,
					DiskType: link.CloudType,
				})
			}
		}
	}
	return results, "", true
}

// ---------- PanSou provider ----------

type panSouProvider struct {
	cfg  PanSouConfig
	http *http.Client
}

// NewPanSouProvider returns the PanSou implementation of Provider.
func NewPanSouProvider(cfg PanSouConfig, client *http.Client) Provider {
	return &panSouProvider{cfg: cfg, http: client}
}

func (p *panSouProvider) Name() string { return "PanSou" }

func (p *panSouProvider) Endpoints() []string { return p.cfg.Endpoints() }

func (p *panSouProvider) Search(ctx context.Context, keyword string, query QueryOptions) ([]Result, []string, error) {
	// deep=1 used to be sent as refresh=true; keep that equivalence unless the
	// caller asks for refresh explicitly.
	refresh := query.Refresh || query.Deep
	cloudTypes := query.CloudTypes
	if len(cloudTypes) == 0 {
		cloudTypes = []string{"quark"}
	}
	results, err := searchEndpoints(ctx, p.cfg.Endpoints(), func(ctx context.Context, endpoint string) ([]Result, error) {
		client := &panSouClient{server: endpoint, http: httpClient(p.http)}
		return client.search(ctx, keyword, refresh, cloudTypes, query.Channels, query.Plugins, query.SourceType, query.Concurrency)
	})
	if err != nil {
		return nil, nil, err
	}
	return results, nil, nil
}

type panSouClient struct {
	server string
	http   *http.Client
}

func (c *panSouClient) search(ctx context.Context, keyword string, refresh bool, cloudTypes, channels, plugins []string, sourceType string, concurrency int) ([]Result, error) {
	query := url.Values{
		"kw":          {keyword},
		"cloud_types": {strings.Join(cloudTypes, ",")},
		"res":         {"merge"},
		"refresh":     {fmt.Sprint(refresh)},
	}
	if len(channels) > 0 {
		query.Set("channels", strings.Join(channels, ","))
	}
	if len(plugins) > 0 {
		query.Set("plugins", strings.Join(plugins, ","))
	}
	// src/conc 只在调用方显式给了才透传：不传时上游保持它自己的默认，
	// 也就保持 P2-3 之前的查询串不变。
	if sourceType != "" {
		query.Set("src", sourceType)
	}
	if concurrency > 0 {
		query.Set("conc", strconv.Itoa(concurrency))
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.server+"/api/search?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, &NetworkError{Path: "/api/search", Err: sanitizeNetworkCause(err)}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, &NetworkError{Path: "/api/search", Err: sanitizeNetworkCause(err)}
	}
	if response.StatusCode >= 400 {
		return nil, &HTTPError{StatusCode: response.StatusCode, Path: "/api/search"}
	}
	return parsePanSou(raw)
}

func parsePanSou(raw []byte) ([]Result, error) {
	var payload struct {
		Code int `json:"code"`
		Data struct {
			Merged struct {
				Quark []struct {
					URL      string `json:"url"`
					Password string `json:"password"`
					Note     string `json:"note"`
					Datetime string `json:"datetime"`
					Source   string `json:"source"`
				} `json:"quark"`
			} `json:"merged_by_type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	noteRe := regexp.MustCompile(`(?s)^(.*?)(?:[【\[]?(?:简介|介绍|描述)[】\]]?[:：]?)(.*)$`)
	var results []Result
	seen := map[string]bool{}
	for _, item := range payload.Data.Merged.Quark {
		if item.URL == "" || seen[item.URL] {
			continue
		}
		seen[item.URL] = true
		title, content := item.Note, ""
		if match := noteRe.FindStringSubmatch(item.Note); match != nil {
			title, content = match[1], match[2]
		}
		results = append(results, Result{
			ShareURL: item.URL,
			TaskName: strings.TrimSpace(title),
			Content:  strings.TrimSpace(content),
			Datetime: isoToCST(item.Datetime),
			Channel:  item.Source,
			Source:   "PanSou",
			DiskType: "quark",
			Password: strings.TrimSpace(item.Password),
		})
	}
	return results, nil
}

// isoToCST mirrors sdk/common.py: parse ISO timestamps and render China time.
func isoToCST(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		// Naive timestamps come from China-hosted sources; treat them as CST
		// instead of UTC so the rendered time does not shift by 8 hours.
		cst := time.FixedZone("CST", 8*3600)
		if fallback, fallbackErr := time.ParseInLocation("2006-01-02T15:04:05", value, cst); fallbackErr == nil {
			parsed = fallback
		} else {
			return ""
		}
	}
	cst := parsed.In(time.FixedZone("CST", 8*3600))
	if cst.Year() < 1970 {
		return ""
	}
	return cst.Format("2006-01-02 15:04:05")
}

// Compile-time contract: both adapters implement Provider.
var (
	_ Provider       = (*cloudSaverProvider)(nil)
	_ Provider       = (*panSouProvider)(nil)
	_ Provider       = (*xiagebaProvider)(nil)
	_ TokenReporter  = (*cloudSaverProvider)(nil)
	_ endpointLister = (*cloudSaverProvider)(nil)
	_ endpointLister = (*panSouProvider)(nil)
	_ endpointLister = (*xiagebaProvider)(nil)
)
