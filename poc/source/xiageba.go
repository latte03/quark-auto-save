package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultXiagebaServer = "https://so.liumingye.cn"
	xiagebaSourceName    = "下歌吧"
	xiagebaUserAgent     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
	// The upstream documents 30 searches/min and 15 geturl requests/min. One
	// minute is the conservative fallback only when a 429 omits retry metadata.
	xiagebaDefaultCooldown = time.Minute
	xiagebaResolveTTL      = 5 * time.Minute
	xiagebaDiscoveryTTL    = 5 * time.Minute
	xiagebaMaxBodyBytes    = 8 << 20
)

// XiagebaError keeps enough upstream detail for the HTTP layer to map 404 and
// 429 responses without parsing localized error strings a second time.
type XiagebaError struct {
	Status     int
	Path       string
	Message    string
	RetryAfter int
}

func (e *XiagebaError) Error() string {
	message := strings.TrimSpace(e.Message)
	if message == "" {
		switch e.Status {
		case http.StatusNotFound:
			message = "条目不存在或已被删除"
		case http.StatusTooManyRequests:
			if e.RetryAfter > 0 {
				message = fmt.Sprintf("请求过于频繁，请 %d 秒后重试", e.RetryAfter)
			} else {
				message = "请求过于频繁，请稍后重试"
			}
		case 0:
			message = "下歌吧请求失败"
		default:
			message = fmt.Sprintf("下歌吧返回状态码 %d", e.Status)
		}
	}
	if e.Path == "" {
		return message
	}
	return fmt.Sprintf("%s（%s）", message, e.Path)
}

// ServerOrDefault normalises the optional configured endpoint. A custom server
// remains useful when the public domain changes or a private mirror is used.
func (c XiagebaConfig) ServerOrDefault() string {
	raw := strings.TrimSpace(c.Server)
	if raw == "" {
		return DefaultXiagebaServer
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	return strings.TrimRight(raw, "/")
}

func xiagebaBaseURL(cfg XiagebaConfig) (string, error) {
	raw := cfg.ServerOrDefault()
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("下歌吧服务器地址无效")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("下歌吧服务器仅支持 http 或 https")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("下歌吧服务器地址不能包含账号信息")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("下歌吧服务器地址不能包含查询参数或片段")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String(), nil
}

type xiagebaCooldownTable struct {
	mu    sync.Mutex
	until map[string]time.Time
	now   func() time.Time
}

func newXiagebaCooldownTable() *xiagebaCooldownTable {
	return &xiagebaCooldownTable{until: make(map[string]time.Time), now: time.Now}
}

var defaultXiagebaCooldowns = newXiagebaCooldownTable()

// 上游文档的压测表明一台客户端打满任一配额后 search/check/geturl 会一起
// 429，因此 cooldown 按站点共享，避免换一个路径继续撞限流。
func xiagebaCooldownKey(base, _ string) string {
	return strings.TrimRight(base, "/")
}

func (t *xiagebaCooldownTable) remaining(key string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	until := t.until[key]
	if until.IsZero() {
		return 0
	}
	remaining := until.Sub(t.now())
	if remaining <= 0 {
		delete(t.until, key)
		return 0
	}
	return remaining
}

func (t *xiagebaCooldownTable) set(key string, delay time.Duration) {
	if delay <= 0 {
		delay = xiagebaDefaultCooldown
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	until := t.now().Add(delay)
	if until.After(t.until[key]) {
		t.until[key] = until
	}
}

func (t *xiagebaCooldownTable) clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.until = make(map[string]time.Time)
}

func xiagebaExplicitRetryAfter(headers http.Header, body []byte, now time.Time) (time.Duration, bool) {
	var longest time.Duration
	consider := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 {
			delay := time.Duration(seconds) * time.Second
			if delay > longest {
				longest = delay
			}
		}
	}
	consider(headers.Get("Retry-After"))
	if reset := strings.TrimSpace(headers.Get("x-ratelimit-reset")); reset != "" {
		if unix, err := strconv.ParseInt(reset, 10, 64); err == nil {
			if delay := time.Unix(unix, 0).Sub(now); delay > longest {
				longest = delay
			}
		}
	}
	var payload struct {
		RetryAfter json.Number `json:"retryAfter"`
	}
	if json.Unmarshal(body, &payload) == nil {
		if seconds, err := strconv.ParseFloat(string(payload.RetryAfter), 64); err == nil && seconds > 0 {
			delay := time.Duration(math.Ceil(seconds)) * time.Second
			if delay > longest {
				longest = delay
			}
		}
	}
	return longest, longest > 0
}

func xiagebaRetryAfter(headers http.Header, body []byte, now time.Time) time.Duration {
	if delay, ok := xiagebaExplicitRetryAfter(headers, body, now); ok {
		return delay
	}
	return xiagebaDefaultCooldown
}

func xiagebaMaybeSetCooldown(base, path string, headers http.Header) {
	if strings.TrimSpace(headers.Get("x-ratelimit-remaining")) != "0" {
		return
	}
	delay, ok := xiagebaExplicitRetryAfter(headers, nil, time.Now())
	if !ok {
		return
	}
	defaultXiagebaCooldowns.set(xiagebaCooldownKey(base, path), delay)
}

func xiagebaDoJSON(
	ctx context.Context,
	base, method, path string,
	query url.Values,
	body any,
	client *http.Client,
) (json.RawMessage, error) {
	client = httpClient(client)
	cooldownKey := xiagebaCooldownKey(base, path)
	var lastErr error
	start := time.Now()
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if remaining := defaultXiagebaCooldowns.remaining(cooldownKey); remaining > 0 {
			seconds := int(math.Ceil(remaining.Seconds()))
			return nil, &XiagebaError{
				Status:     http.StatusTooManyRequests,
				Path:       path,
				Message:    fmt.Sprintf("请求过于频繁，请 %d 秒后重试", seconds),
				RetryAfter: seconds,
			}
		}
		raw, err := xiagebaDoJSONOnce(ctx, client, base, method, path, query, body)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		var typed *XiagebaError
		retryable := errors.As(err, &typed) && typed.Status >= 500
		var netErr *NetworkError
		if errors.As(err, &netErr) {
			retryable = true
		}
		if !retryable || attempt == maxAttempts || ctx.Err() != nil {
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

func xiagebaDoJSONOnce(
	ctx context.Context,
	client *http.Client,
	base, method, path string,
	query url.Values,
	body any,
) (json.RawMessage, error) {
	target := base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", xiagebaUserAgent)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, &NetworkError{Path: path, Err: sanitizeNetworkCause(err)}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, xiagebaMaxBodyBytes+1))
	if err != nil {
		return nil, &NetworkError{Path: path, Err: sanitizeNetworkCause(err)}
	}
	if len(raw) > xiagebaMaxBodyBytes {
		return nil, &XiagebaError{Status: http.StatusBadGateway, Path: path, Message: "下歌吧响应体积过大"}
	}
	now := time.Now()
	if response.StatusCode >= 400 {
		var errorPayload struct {
			Message    string          `json:"message"`
			Error      json.RawMessage `json:"error"`
			RetryAfter json.Number     `json:"retryAfter"`
		}
		_ = json.Unmarshal(raw, &errorPayload)
		message := strings.TrimSpace(errorPayload.Message)
		if message == "" {
			var text string
			if json.Unmarshal(errorPayload.Error, &text) == nil {
				message = strings.TrimSpace(text)
			}
		}
		typed := &XiagebaError{
			Status:  response.StatusCode,
			Path:    path,
			Message: message,
		}
		if response.StatusCode == http.StatusTooManyRequests {
			delay := xiagebaRetryAfter(response.Header, raw, now)
			seconds := int(math.Ceil(delay.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			typed.RetryAfter = seconds
			typed.Message = fmt.Sprintf("请求过于频繁，请 %d 秒后重试", seconds)
			defaultXiagebaCooldowns.set(xiagebaCooldownKey(base, path), delay)
		}
		return nil, typed
	}
	xiagebaMaybeSetCooldown(base, path, response.Header)
	if !json.Valid(raw) {
		return nil, &XiagebaError{Status: http.StatusBadGateway, Path: path, Message: "下歌吧返回了无效的 JSON"}
	}
	return json.RawMessage(append([]byte(nil), raw...)), nil
}

var (
	xiagebaDiskToUpstream = map[string]string{
		"quark":   "quark",
		"baidu":   "baidu",
		"xunlei":  "xunlei",
		"guangya": "guangya",
		"mobile":  "139",
		"uc":      "uc",
		"aliyun":  "ali",
	}
	xiagebaDiskOrder = []string{"quark", "baidu", "xunlei", "guangya", "mobile", "uc", "aliyun"}
)

func canonicalXiagebaDiskType(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "139":
		return "mobile"
	case "ali":
		return "aliyun"
	default:
		if _, ok := xiagebaDiskToUpstream[value]; ok {
			return value
		}
		return ""
	}
}

type xiagebaProvider struct {
	cfg  XiagebaConfig
	http *http.Client
}

// NewXiagebaProvider returns the Xiageba implementation of Provider.
func NewXiagebaProvider(cfg XiagebaConfig, client *http.Client) Provider {
	return &xiagebaProvider{cfg: cfg, http: client}
}

func (p *xiagebaProvider) Name() string { return xiagebaSourceName }

func (p *xiagebaProvider) Endpoints() []string {
	return []string{p.cfg.ServerOrDefault()}
}

type xiagebaSearchItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Menu      string `json:"menu"`
	CreatedAt string `json:"createdAt"`
	Type      string `json:"type"`
}

type xiagebaSearchResponse struct {
	Data []xiagebaSearchItem `json:"data"`
}

func (p *xiagebaProvider) Search(ctx context.Context, keyword string, query QueryOptions) ([]Result, []string, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil, errors.New("搜索关键词不能为空")
	}
	base, err := xiagebaBaseURL(p.cfg)
	if err != nil {
		return nil, nil, err
	}
	requested := query.CloudTypes
	if len(requested) == 0 {
		requested = []string{"quark"}
	}
	var notes []string
	var pans []string
	pansForDisk := make(map[string]string)
	seenPan := make(map[string]bool)
	seenUnsupported := make(map[string]bool)
	for _, raw := range requested {
		disk := canonicalXiagebaDiskType(raw)
		if disk == "" {
			label := strings.TrimSpace(raw)
			if label != "" && !seenUnsupported[label] {
				notes = append(notes, fmt.Sprintf("下歌吧不支持 %s 网盘，已跳过", label))
				seenUnsupported[label] = true
			}
			continue
		}
		pan := xiagebaDiskToUpstream[disk]
		if seenPan[pan] {
			continue
		}
		seenPan[pan] = true
		pans = append(pans, pan)
		pansForDisk[pan] = disk
	}
	if len(pans) == 0 {
		return nil, notes, nil
	}

	var results []Result
	seenIDs := make(map[string]bool)
	var failures []string
	var firstRequestErr error
	attempted := 0
	for _, pan := range pans {
		attempted++
		values := url.Values{
			"q":        {keyword},
			"page":     {"1"},
			"pageSize": {"10"},
			"pan":      {pan},
			"sort":     {"newest"},
		}
		raw, requestErr := xiagebaDoJSON(ctx, base, http.MethodGet, "/api/source/search", values, nil, p.http)
		if requestErr != nil {
			if firstRequestErr == nil {
				firstRequestErr = requestErr
			}
			failures = append(failures, fmt.Sprintf("%s: %v", pan, requestErr))
			notes = append(notes, fmt.Sprintf("下歌吧 %s 搜索失败：%v", pan, requestErr))
			var typed *XiagebaError
			if errors.As(requestErr, &typed) && typed.Status == http.StatusTooManyRequests {
				break
			}
			continue
		}
		var payload xiagebaSearchResponse
		if unmarshalErr := json.Unmarshal(raw, &payload); unmarshalErr != nil {
			failures = append(failures, fmt.Sprintf("%s: 响应解析失败", pan))
			notes = append(notes, fmt.Sprintf("下歌吧 %s 响应解析失败", pan))
			continue
		}
		for _, item := range payload.Data {
			item.ID = strings.TrimSpace(item.ID)
			if item.ID == "" || seenIDs[item.ID] {
				continue
			}
			seenIDs[item.ID] = true
			disk := canonicalXiagebaDiskType(item.Type)
			if disk == "" {
				disk = pansForDisk[pan]
			}
			results = append(results, Result{
				TaskName:        strings.TrimSpace(item.Title),
				Content:         strings.TrimSpace(item.Menu),
				Datetime:        isoToCST(item.CreatedAt),
				Channel:         xiagebaSourceName,
				Source:          xiagebaSourceName,
				DiskType:        disk,
				ResultID:        item.ID,
				ResolveRequired: true,
				State:           "uncertain",
			})
		}
	}
	if len(results) == 0 && len(failures) == attempted {
		if firstRequestErr != nil {
			return nil, notes, fmt.Errorf("下歌吧搜索失败：%w", firstRequestErr)
		}
		return nil, notes, errors.New("下歌吧搜索失败：" + strings.Join(failures, "；"))
	}
	if len(results) > 0 {
		checkNotes := xiagebaCheckIDs(ctx, base, results, p.http)
		notes = append(notes, checkNotes...)
	}
	return results, notes, nil
}

func xiagebaCheckIDs(ctx context.Context, base string, results []Result, client *http.Client) []string {
	ids := make([]string, 0, len(results))
	for _, item := range results {
		if item.ResultID != "" {
			ids = append(ids, item.ResultID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	raw, err := xiagebaDoJSON(ctx, base, http.MethodPost, "/api/source/check", nil, map[string]any{"ids": ids}, client)
	if err != nil {
		return []string{"下歌吧有效性预检失败，候选状态暂不确定：" + err.Error()}
	}
	var payload struct {
		Success  bool              `json:"success"`
		Statuses map[string]string `json:"statuses"`
		Message  string            `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return []string{"下歌吧有效性预检响应解析失败"}
	}
	allInvalid := !payload.Success && strings.Contains(payload.Message, "没有有效")
	if !payload.Success && !allInvalid {
		message := strings.TrimSpace(payload.Message)
		if message == "" {
			message = "候选状态暂不确定"
		}
		return []string{"下歌吧有效性预检未完成：" + message}
	}
	for index := range results {
		status := strings.ToLower(strings.TrimSpace(payload.Statuses[results[index].ResultID]))
		switch status {
		case "valid", "ok":
			results[index].State = "ok"
		case "invalid", "bad", "expired":
			results[index].State = "bad"
		default:
			if allInvalid {
				results[index].State = "bad"
			}
		}
	}
	return nil
}

// XiagebaResolved is the trusted share link returned by /api/source/geturl.
type XiagebaResolved struct {
	ShareURL            string `json:"shareurl"`
	DiskType            string `json:"disk_type"`
	Password            string `json:"password,omitempty"`
	PasswordFromPayload bool   `json:"-"`
}

type xiagebaResolveEntry struct {
	ready   chan struct{}
	value   XiagebaResolved
	err     error
	done    bool
	expires time.Time
}

type xiagebaResolveStore struct {
	mu      sync.Mutex
	entries map[string]*xiagebaResolveEntry
	ttl     time.Duration
	now     func() time.Time
}

func newXiagebaResolveStore(ttl time.Duration) *xiagebaResolveStore {
	return &xiagebaResolveStore{entries: make(map[string]*xiagebaResolveEntry), ttl: ttl, now: time.Now}
}

var defaultXiagebaResolves = newXiagebaResolveStore(xiagebaResolveTTL)

func (s *xiagebaResolveStore) do(
	ctx context.Context,
	key string,
	load func(context.Context) (XiagebaResolved, error),
) (XiagebaResolved, error) {
	s.mu.Lock()
	now := s.now()
	if entry, ok := s.entries[key]; ok {
		if !entry.done || entry.expires.After(now) {
			s.mu.Unlock()
			select {
			case <-entry.ready:
				return entry.value, entry.err
			case <-ctx.Done():
				return XiagebaResolved{}, ctx.Err()
			}
		}
		delete(s.entries, key)
	}
	entry := &xiagebaResolveEntry{ready: make(chan struct{})}
	s.entries[key] = entry
	s.mu.Unlock()

	value, err := load(ctx)
	s.mu.Lock()
	if err == nil {
		entry.value = value
		entry.done = true
		entry.expires = s.now().Add(s.ttl)
	} else {
		entry.err = err
		delete(s.entries, key)
	}
	close(entry.ready)
	s.mu.Unlock()
	return value, err
}

func xiagebaAllowedHosts(disk string) []string {
	switch disk {
	case "quark":
		return []string{"pan.quark.cn"}
	case "baidu":
		return []string{"pan.baidu.com", "yun.baidu.com"}
	case "xunlei":
		return []string{"pan.xunlei.com"}
	case "guangya":
		return []string{"guangyapan.com", "www.guangyapan.com"}
	case "mobile":
		return []string{"yun.139.com", "caiyun.139.com"}
	case "uc":
		return []string{"drive.uc.cn", "fast.uc.cn"}
	case "aliyun":
		return []string{"alipan.com", "www.alipan.com", "aliyundrive.com", "www.aliyundrive.com"}
	default:
		return nil
	}
}

func xiagebaHostAllowed(disk, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, allowed := range xiagebaAllowedHosts(disk) {
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func xiagebaDiskForHost(host string) string {
	for _, disk := range xiagebaDiskOrder {
		if xiagebaHostAllowed(disk, host) {
			return disk
		}
	}
	return ""
}

// ResolveXiageba turns an internal search id into a validated share URL. The
// per-id single-flight cache prevents double clicks from spending two upstream
// geturl calls.
func ResolveXiageba(
	ctx context.Context,
	cfg XiagebaConfig,
	resultID, diskType string,
	client *http.Client,
) (XiagebaResolved, error) {
	resultID = strings.TrimSpace(resultID)
	if resultID == "" || len(resultID) > 128 {
		return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadRequest, Path: "/api/source/geturl", Message: "result_id 无效"}
	}
	for _, char := range resultID {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '_' && char != '-' {
			return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadRequest, Path: "/api/source/geturl", Message: "result_id 无效"}
		}
	}
	expectedDisk := canonicalXiagebaDiskType(diskType)
	if strings.TrimSpace(diskType) != "" && expectedDisk == "" {
		return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadRequest, Path: "/api/source/geturl", Message: "disk_type 不受支持"}
	}
	base, err := xiagebaBaseURL(cfg)
	if err != nil {
		return XiagebaResolved{}, err
	}
	key := base + cacheKeySeparator + resultID
	resolved, resolveErr := defaultXiagebaResolves.do(ctx, key, func(ctx context.Context) (XiagebaResolved, error) {
		raw, requestErr := xiagebaDoJSON(ctx, base, http.MethodPost, "/api/source/geturl", nil, map[string]string{"id": resultID}, client)
		if requestErr != nil {
			return XiagebaResolved{}, requestErr
		}
		var payload struct {
			URL      string `json:"url"`
			Password string `json:"password"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadGateway, Path: "/api/source/geturl", Message: "下歌吧取链响应解析失败"}
		}
		shareURL := strings.TrimSpace(payload.URL)
		parsed, parseErr := url.Parse(shareURL)
		if parseErr != nil || parsed.Host == "" {
			return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadGateway, Path: "/api/source/geturl", Message: "下歌吧返回了无效的分享链接"}
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadGateway, Path: "/api/source/geturl", Message: "下歌吧返回了不安全的链接协议"}
		}
		if parsed.User != nil {
			return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadGateway, Path: "/api/source/geturl", Message: "下歌吧返回的链接包含账号信息"}
		}
		actualDisk := xiagebaDiskForHost(parsed.Hostname())
		if actualDisk == "" {
			return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadGateway, Path: "/api/source/geturl", Message: "下歌吧返回了不受信任的分享链接域名"}
		}
		if expectedDisk != "" && actualDisk != expectedDisk {
			return XiagebaResolved{}, &XiagebaError{Status: http.StatusBadGateway, Path: "/api/source/geturl", Message: "下歌吧返回的链接类型与候选不一致"}
		}
		password := strings.TrimSpace(payload.Password)
		passwordFromPayload := password != ""
		if password == "" {
			password = strings.TrimSpace(parsed.Query().Get("pwd"))
		}
		if password == "" {
			password = strings.TrimSpace(parsed.Query().Get("password"))
		}
		return XiagebaResolved{
			ShareURL:            shareURL,
			DiskType:            actualDisk,
			Password:            password,
			PasswordFromPayload: passwordFromPayload,
		}, nil
	})
	if resolveErr != nil {
		return XiagebaResolved{}, resolveErr
	}
	if expectedDisk != "" && resolved.DiskType != expectedDisk {
		return XiagebaResolved{}, &XiagebaError{
			Status:  http.StatusBadGateway,
			Path:    "/api/source/geturl",
			Message: "下歌吧返回的链接类型与候选不一致",
		}
	}
	return resolved, nil
}

type xiagebaDiscoveryEntry struct {
	ready   chan struct{}
	value   json.RawMessage
	err     error
	done    bool
	expires time.Time
}

type xiagebaDiscoveryStore struct {
	mu      sync.Mutex
	entries map[string]*xiagebaDiscoveryEntry
	ttl     time.Duration
	now     func() time.Time
}

func newXiagebaDiscoveryStore(ttl time.Duration) *xiagebaDiscoveryStore {
	return &xiagebaDiscoveryStore{entries: make(map[string]*xiagebaDiscoveryEntry), ttl: ttl, now: time.Now}
}

var defaultXiagebaDiscovery = newXiagebaDiscoveryStore(xiagebaDiscoveryTTL)

func (s *xiagebaDiscoveryStore) do(
	ctx context.Context,
	key string,
	load func(context.Context) (json.RawMessage, error),
) (json.RawMessage, error) {
	s.mu.Lock()
	now := s.now()
	if entry, ok := s.entries[key]; ok {
		if !entry.done || entry.expires.After(now) {
			s.mu.Unlock()
			select {
			case <-entry.ready:
				return append(json.RawMessage(nil), entry.value...), entry.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		delete(s.entries, key)
	}
	entry := &xiagebaDiscoveryEntry{ready: make(chan struct{})}
	s.entries[key] = entry
	s.mu.Unlock()

	value, err := load(ctx)
	s.mu.Lock()
	if err == nil {
		entry.value = append(json.RawMessage(nil), value...)
		entry.done = true
		entry.expires = s.now().Add(s.ttl)
	} else {
		entry.err = err
		delete(s.entries, key)
	}
	close(entry.ready)
	s.mu.Unlock()
	return value, err
}

var xiagebaDiscoveryEndpoints = map[string]bool{
	"/api/home/douban":  true,
	"/api/home/bangumi": true,
	"/api/category":     true,
}

// FetchXiagebaDiscoveryJSON proxies the three public discovery endpoints used
// by the search page. Only those fixed paths are accepted so callers cannot turn
// this helper into an arbitrary upstream proxy.
func FetchXiagebaDiscoveryJSON(
	ctx context.Context,
	cfg XiagebaConfig,
	endpoint string,
	query url.Values,
	client *http.Client,
) (json.RawMessage, error) {
	if !xiagebaDiscoveryEndpoints[endpoint] {
		return nil, &XiagebaError{Status: http.StatusBadRequest, Path: endpoint, Message: "不支持的下歌吧发现页接口"}
	}
	base, err := xiagebaBaseURL(cfg)
	if err != nil {
		return nil, err
	}
	encoded := query.Encode()
	key := strings.Join([]string{base, endpoint, encoded}, cacheKeySeparator)
	return defaultXiagebaDiscovery.do(ctx, key, func(ctx context.Context) (json.RawMessage, error) {
		return xiagebaDoJSON(ctx, base, http.MethodGet, endpoint, query, nil, client)
	})
}
