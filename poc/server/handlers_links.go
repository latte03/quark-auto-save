package server

// 本文件是 P3-M2/M3 的运行时接线层：内置 pansou 的初始化 / 搜索 / 校验 / 健康
// 检查都收在这里，server.go 只在 New() 里调一次 startPansou，搜索与校验的
// handler 则通过这里的方法进出 bridge。
//
// 三条边界（细节见 docs/pansou-embed-spike.md 与 docs/qas-next.md §3.3/§3.6/§3.7）：
//  1. pansou 的全局状态是进程级单例，Init 只能生效一次；失败只降级 + warn，
//     绝不能让控制台起不来。
//  2. 内置模式下 pansou 自己的两级缓存就是缓存层：这里不再套 QAS 的单飞缓存，
//     refresh=1 直接透传成 bridge 的 ForceRefresh。
//  3. 校验（verify）发生在所有缓存**之后**：缓存里永远是未过滤的原始结果，
//     所以 verify 不需要进任何缓存键。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"qas-poc/pansoubridge"
	"qas-poc/quark"
	"qas-poc/source"
)

// ---------- bridge 调用面 ----------

// pansouBridgeHooks 是 server 对内置 pansou 的全部调用面。抽成一个可替换的
// 变量是因为 pansoubridge 的 Init 是进程级单例：单测里既不能真初始化（会创建
// 缓存目录、拉起后台工作池），也不能对同一个进程重复初始化。
type pansouBridgeHooks struct {
	init   func(appdata string, options pansoubridge.Options) error
	search func(ctx context.Context, keyword string, query pansoubridge.Query) (pansoubridge.Results, error)
	check  func(ctx context.Context, items []pansoubridge.CheckItem) ([]pansoubridge.CheckResult, error)
	health func() pansoubridge.HealthInfo
}

var pansouHooks = pansouBridgeHooks{
	init:   pansoubridge.Init,
	search: pansoubridge.Search,
	check:  pansoubridge.Check,
	health: pansoubridge.Health,
}

// sourceSearchContext 是 searchEmbedded 走 source 包（CloudSaver / 远程 PanSou
// 回退）的调用面。抽成变量与 pansouHooks 同理：单测可注入可控阻塞的假实现，
// 稳定验证并行、合并与回退顺序，不依赖真实网络或计时。
var sourceSearchContext = source.SearchContext

// 内置默认档位，与 defaultSources() 里的 embedded 默认值、与 pansoubridge 的
// 内置默认保持一致。老配置缺 embedded 这些键时由这里兜底，不需要报错。
const (
	defaultPansouCacheMB           = 64
	defaultPansouOutbound          = 8
	defaultPansouBackgroundWorkers = 8
	defaultPansouBackgroundTasks   = 32
	defaultPansouBatchTimeout      = 20 * time.Second
	defaultPansouPluginTimeout     = 10 * time.Second
	// defaultPansouAsyncTimeout 与 pansoubridge 的 defaultAsyncResponseTimeout、
	// defaultSources() 里的 embedded 默认值是同一个数：73 个插件共用 8 路出口，
	// 上游独立部署默认的 4 秒窗口收不齐，先拿回已回来的、其余后台补缓存。
	defaultPansouAsyncTimeout = 8 * time.Second
	// pansouHealthProbeTimeout 是 remote 健康探测的墙钟上限（docs/qas-next.md §3.7：3s）。
	pansouHealthProbeTimeout = 3 * time.Second
	// maxLinkCheckItems 与 pansou 的 /api/check/links 上限一致（api/limits.go:256）。
	// 没有这个上限，内置后 QAS 就会变成打上游的放大器。
	maxLinkCheckItems = 256
	// pansouEffectiveFailed 是 /api/pansou/health 的 effective_mode 取值：配置要求内置
	// 但 Init 失败。它既不是 embedded（不可用）也不是 remote（mode=embedded 不降级）。
	pansouEffectiveFailed = "failed"
)

// pansouRuntime 记录内置 pansou 在本进程里的初始化结果。Init 只尝试一次：
// 半初始化后重试比降级更危险（pansou 的全局状态不可重入）。
type pansouRuntime struct {
	mu    sync.Mutex
	tried bool
	ready bool
	// notified 保证"不可用（原因）…"那行日志整进程只打一次（启动路径与后续
	// 惰性初始化/健康检查都可能走到同一个失败状态）。
	notified bool
	err      error
}

// pansouStatus 返回内置 pansou 的初始化状态；未初始化时 ready=false、err=nil。
func (s *Server) pansouStatus() (bool, error) {
	s.pansou.mu.Lock()
	defer s.pansou.mu.Unlock()
	return s.pansou.ready, s.pansou.err
}

func defaultInt(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func defaultSeconds(value int, fallback time.Duration) time.Duration {
	if value > 0 {
		return time.Duration(value) * time.Second
	}
	return fallback
}

// buildPansouOptions 把配置里的 embedded 段折成 bridge 的 Options。
// 零值一律落到内置默认档，不回落 pansou 独立部署的默认（那是 128 并发、100MB 缓存）。
func buildPansouOptions(cfg source.PanSouEmbeddedConfig) pansoubridge.Options {
	return pansoubridge.Options{
		Plugins:                   append([]string(nil), cfg.Plugins...),
		Channels:                  append([]string(nil), cfg.Channels...),
		ProxyURL:                  strings.TrimSpace(cfg.ProxyURL),
		CacheMaxSizeMB:            defaultInt(cfg.CacheMaxSizeMB, defaultPansouCacheMB),
		OutboundMaxConcurrency:    defaultInt(cfg.OutboundConcurrency, defaultPansouOutbound),
		AsyncMaxBackgroundWorkers: defaultInt(cfg.BackgroundWorkers, defaultPansouBackgroundWorkers),
		AsyncMaxBackgroundTasks:   defaultInt(cfg.BackgroundTasks, defaultPansouBackgroundTasks),
		AsyncResponseTimeout:      defaultSeconds(cfg.AsyncResponseTimeoutSeconds, defaultPansouAsyncTimeout),
		PluginBatchTimeout:        defaultSeconds(cfg.BatchTimeoutSeconds, defaultPansouBatchTimeout),
		PluginTimeout:             defaultSeconds(cfg.PluginTimeoutSeconds, defaultPansouPluginTimeout),
	}
}

// wantsEmbedded 判断这个进程是否该把 pansou 跑在进程内。
//
// **auto（缺键/未知）是内置优先**：只要搜索源启用就 Init，成功走内置、失败才回退
// 远程。这一版的目的是去掉外部 pansou 容器，所以不能让"老配置里还留着 server 指向
// 容器"的现场升级后依旧打远程——那样内置对最需要它的人反而是隐形的。只有
// mode=remote 才明确不用内置；mode=embedded 时 Init 失败就是失败，不会偷偷换源。
// enable=false 一律不 Init：用户关掉了搜索源，没必要常驻那份内存与后台工作池。
func wantsEmbedded(cfg source.PanSouConfig) bool {
	if !cfg.Enable {
		return false
	}
	return cfg.ModeOrDefault() != source.PanSouModeRemote
}

// pansouFallbackText 说明 Init 失败后这次搜索会落到哪：启动日志与运行期日志共用。
func pansouFallbackText(cfg source.PanSouConfig) string {
	if cfg.ModeOrDefault() == source.PanSouModeEmbedded {
		return "mode=embedded 不降级到远程（搜索会返回错误）"
	}
	if len(cfg.Endpoints()) > 0 {
		return "auto 已降级到远程"
	}
	return "且未配置远程实例（/api/search 会返回明确错误）"
}

// resolvePansouMode 返回 /api/search 现在实际该用的后端：
//
//	embedded — 内置已就绪（auto / embedded）
//	remote   — mode=remote，或 auto 下内置 Init 失败后的降级
//	""       — 没有可用后端（mode=embedded 失败且不降级；或搜索源未启用）
func (s *Server) resolvePansouMode(cfg source.PanSouConfig) string {
	if !cfg.Enable {
		return ""
	}
	mode := cfg.ModeOrDefault()
	if mode == source.PanSouModeRemote {
		if len(cfg.Endpoints()) > 0 {
			return source.PanSouModeRemote
		}
		return ""
	}
	if s.ensurePansou(cfg, true) {
		return source.PanSouModeEmbedded
	}
	if mode == source.PanSouModeEmbedded {
		return "" // 显式内置：失败就是失败，不偷偷换源
	}
	if len(cfg.Endpoints()) > 0 {
		return source.PanSouModeRemote // auto：内置失败才回退远程
	}
	return ""
}

// ensurePansou 初始化内置 pansou（每个进程只尝试一次），返回是否可用。
// 失败只记 warn：控制台必须能启动，搜索接口也必须还能给出可读错误。
// notify 控制失败时那行日志：启动路径打一行完整的；后续入口最多补一次。
func (s *Server) ensurePansou(cfg source.PanSouConfig, notify bool) bool {
	runtime := &s.pansou
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if runtime.ready {
		return true
	}
	if runtime.tried {
		return false
	}
	runtime.tried = true
	err := pansouHooks.init(s.dataDir, buildPansouOptions(cfg.Embedded))
	if err != nil {
		if errors.Is(err, pansoubridge.ErrAlreadyInitialized) {
			// 同一进程里已有一份 bridge（多 Server 场景/测试）：单例本来就只能
			// 有一份，沿用它比把搜索降级更接近事实。
			runtime.ready = true
			s.logger.Printf("内置 pansou：本进程已初始化过（%v），沿用现有实例", err)
			return true
		}
		runtime.err = err
		if notify && !runtime.notified {
			runtime.notified = true
			s.logger.Printf("内置 pansou：不可用（%v），%s", err, pansouFallbackText(cfg))
		}
		return false
	}
	runtime.ready = true
	info := pansouHooks.health()
	s.logger.Printf("内置 pansou：已就绪（插件 %d，缓存 %d MB，出口 %d）",
		len(info.Plugins), info.CacheMaxSizeMB, info.OutboundMaxConcurrency)
	return true
}

// startPansou 是启动时的一次性接线（server.New 调用）。启动日志把最终选择说清楚：
// 已就绪 / 不可用（原因）+ 降级去向 / 未启用（mode=remote 或搜索源关着）。
func (s *Server) startPansou(cfg source.PanSouConfig) {
	switch {
	case cfg.ModeOrDefault() == source.PanSouModeRemote:
		s.logger.Printf("内置 pansou：未启用（mode=remote）")
	case !cfg.Enable:
		s.logger.Printf("内置 pansou：未启用（搜索源未启用；启用后首次搜索会自动初始化）")
	default:
		// auto 与 embedded 都在这里 Init；成功/失败的日志由 ensurePansou 打（一行）。
		s.ensurePansou(cfg, true)
	}
}

// ---------- 搜索（内置路径） ----------

// searchPansouBridge 走进程内 bridge（不经过 source 的 HTTP 适配器）。
//
// 这里**没有**QAS 的单飞缓存：pansou 自己的两级缓存就是缓存层，再套一层会让
// refresh 语义变成"刷了外层没刷内层"。refresh=1 因此直接透传成 ForceRefresh。
func (s *Server) searchPansouBridge(ctx context.Context, keyword string, query source.QueryOptions) ([]source.Result, error) {
	cloudTypes := query.CloudTypes
	if len(cloudTypes) == 0 {
		// 与远程适配器保持一致：默认只要 quark 链接。
		cloudTypes = []string{"quark"}
	}
	results, err := pansouHooks.search(ctx, keyword, pansoubridge.Query{
		Plugins:      query.Plugins,
		Channels:     query.Channels,
		CloudTypes:   cloudTypes,
		SourceType:   query.SourceType,
		Concurrency:  query.Concurrency,
		ForceRefresh: query.Refresh || query.Deep,
	})
	if err != nil {
		return nil, err
	}
	return bridgeResultsToSource(results), nil
}

// searchEmbedded 组合内置 pansou 与其余 HTTP 搜索源（CloudSaver / 下歌吧）。
// 其余源仍走 source 包，各路结果用 source.MergeResults 合并（与远程模式同序同形，
// 前端不用分支）。
func (s *Server) searchEmbedded(ctx context.Context, keyword string, query source.QueryOptions, options source.Options, sourceReady bool) ([]source.Result, []string) {
	type cloudOutcome struct {
		results []source.Result
		notes   []string
		token   string
	}

	var messages []string
	var cloudResults []source.Result
	var cloudCh chan cloudOutcome

	if sourceReady {
		// 缓冲 1：主 goroutine 收集后即便已提前返回，子 goroutine 的写入也不会阻塞，
		// ctx 取消时也能正常退出。两路结果仍由主 goroutine 按固定顺序合并。
		cloudCh = make(chan cloudOutcome, 1)
		go func() {
			cloudOnly := options
			cloudOnly.PanSou.Enable = false
			items, notes, token := sourceSearchContext(ctx, keyword, query, cloudOnly)
			cloudCh <- cloudOutcome{results: items, notes: notes, token: token}
		}()
	}

	var fallbackToken string
	fallbackCalled := false
	results, err := s.searchPansouBridge(ctx, keyword, query)
	if err != nil {
		messages = append(messages, "内置 PanSou: "+err.Error())
		// 内置这次失败了，但配了远程实例就顺手回退一次：模式是 auto 的场景
		// 不该因为一次运行时失败就变成空结果。
		if len(options.PanSou.Endpoints()) > 0 {
			remoteOnly := options
			remoteOnly.CloudSaver.Enable = false
			remoteOnly.Xiageba.Enable = false
			items, notes, token := sourceSearchContext(ctx, keyword, query, remoteOnly)
			fallbackCalled = true
			fallbackToken = token
			results = items
			messages = append(messages, "内置 PanSou 本次失败，已回退远程实例")
			messages = append(messages, notes...)
		}
	}

	if cloudCh != nil {
		cloud := <-cloudCh
		// token 仍由主 goroutine 落库，且保持原有先后：CloudSaver 先、远程回退后。
		s.persistSourceToken(cloud.token)
		cloudResults = cloud.results
		// CloudSaver 的 notes 始终排在 PanSou 侧 notes / 失败回退提示之前。
		messages = append(append([]string(nil), cloud.notes...), messages...)
	}
	if fallbackCalled {
		s.persistSourceToken(fallbackToken)
	}
	return source.MergeResults([][]source.Result{cloudResults, results}), messages
}

// bridgeResultsToSource 把 bridge 的 Results 摊平成 /api/search 的 source.Result
// 形状：一条链接一条结果，与远程适配器解析 merged_by_type 的口径一致。
func bridgeResultsToSource(results pansoubridge.Results) []source.Result {
	var out []source.Result
	for _, item := range results.Results {
		for _, link := range item.Links {
			url := strings.TrimSpace(link.URL)
			if url == "" {
				continue
			}
			out = append(out, source.Result{
				ShareURL: url,
				TaskName: item.Title,
				Content:  item.Content,
				Datetime: formatCST(item.Datetime),
				Channel:  item.Source,
				Source:   "PanSou",
				Tags:     append([]string(nil), item.Tags...),
				DiskType: strings.ToLower(strings.TrimSpace(link.Type)),
				Password: strings.TrimSpace(link.Password),
			})
		}
	}
	return out
}

// formatCST 与 source 包解析远程时间戳的口径一致：统一渲染成中国时间，
// 避免 NAS 时区不同导致前端显示差 8 小时。
func formatCST(value time.Time) string {
	if value.IsZero() || value.Year() < 1970 {
		return ""
	}
	return value.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
}

func (s *Server) persistSourceToken(token string) {
	if token == "" {
		return
	}
	if err := s.store.UpdateSourceToken(token); err != nil {
		s.logger.Printf("保存 CloudSaver token 失败: %v", err)
	}
}

// ---------- 链接校验：verify 过滤 ----------

const (
	// maxVerifyLinks 是一次 verify 最多打多少条上游。它在 /api/links/check 的
	// 256 上限之外再收一道：verify 是搜索"顺手"做的，预算更小。
	maxVerifyLinks = 64
	// verifyWorkers 是夸克链接的并发校验度（每条一次 share/token 请求）。
	verifyWorkers = 4
	// verifyBudget 限定夸克链接的排队窗口；单次请求本身的超时在 quark.Client
	// 里（30s），ack 不到的请求不会被这里强行掐断。
	verifyBudget = 15 * time.Second
)

// verifyOutcome 是 verify 过滤的可观测面：过滤后的结果、丢弃条数、是否真的有
// 校验器可用，以及退化时的提示（不写进 messages，避免老客户端把提示当错误）。
type verifyOutcome struct {
	Results   []source.Result
	Filtered  int
	Available bool
	Note      string
}

// verifyAvailable 报告当前是否有任何可用的校验器：夸克 Cookie，或已就绪的内置
// pansou（非夸克链接的兜底校验）。它不触发任何上游请求。
func (s *Server) verifyAvailable(cfg source.PanSouConfig) bool {
	if len(s.store.Cookies()) > 0 {
		return true
	}
	return s.resolvePansouMode(cfg) == source.PanSouModeEmbedded
}

// filterVerifiedResults 丢弃 state=bad 的链接，保留 locked/uncertain。
//
// 分工（docs/qas-next.md §3.6）：夸克链接优先用 QAS 自己的 GetStoken（带 Cookie，
// 能拿标题/文件数，失败即失效）；非夸克链接，以及没配 Cookie 时的夸克链接，走
// 内置 pansou 的 Check 兜底。两路都没有时退化为"未过滤 + verify_available=false"；
// 校验本身失败（网络/超时）同样只退化，绝不让搜索 500。
//
// 位置很关键：过滤发生在 pansou 两级缓存与 source 单飞缓存**之后**，缓存里存的
// 永远是未过滤的原始结果。所以既不需要把 verify 塞进 providerCacheKey，也不需要
// 塞进 pansou 的缓存键（修正 docs/qas-next.md §0.3 里那条待办）。
func (s *Server) filterVerifiedResults(ctx context.Context, cfg source.PanSouConfig, results []source.Result, xiagebaReady bool) verifyOutcome {
	outcome := verifyOutcome{Results: results, Available: xiagebaReady}
	if len(results) == 0 {
		outcome.Available = s.verifyAvailable(cfg) || xiagebaReady
		return outcome
	}
	// 下歌吧在搜索阶段已经批量调用过自己的 check；失效条目没有真实 URL，
	// 不能让后面的 URL 校验顺手漏过去。先按来源状态过滤，再沿用原有 URL 校验。
	prechecked := 0
	if len(results) > 0 {
		kept := make([]source.Result, 0, len(results))
		for _, item := range results {
			if strings.EqualFold(strings.TrimSpace(item.State), "bad") {
				outcome.Filtered++
				continue
			}
			if strings.TrimSpace(item.State) != "" {
				prechecked++
			}
			kept = append(kept, item)
		}
		outcome.Results = kept
	}
	results = outcome.Results
	if len(results) == 0 {
		outcome.Available = s.verifyAvailable(cfg) || xiagebaReady || prechecked > 0
		return outcome
	}

	bridgeReady := s.resolvePansouMode(cfg) == source.PanSouModeEmbedded
	client, clientErr := s.client()
	if clientErr != nil {
		client = nil // 没配 Cookie：夸克链接改用内置 pansou 的 Check 兜底
	}

	// 按链接归组；同一 URL 只校验一次（两条结果指向同一分享是常态）。
	diskTypes := make(map[string]string, len(results))
	passwords := make(map[string]string, len(results))
	var quarkURLs, checkURLs []string
	seen := make(map[string]bool, len(results))
	for _, item := range results {
		url := strings.TrimSpace(item.ShareURL)
		if url == "" || seen[url] {
			continue
		}
		seen[url] = true
		diskType := strings.ToLower(strings.TrimSpace(item.DiskType))
		if diskType == "" {
			diskType = guessDiskType(url)
		}
		diskTypes[url] = diskType
		passwords[url] = strings.TrimSpace(item.Password)
		switch {
		case diskType == "quark" && client != nil:
			quarkURLs = append(quarkURLs, url)
		case diskType != "" && bridgeReady:
			checkURLs = append(checkURLs, url)
		}
	}

	verdicts := make(map[string]string, len(quarkURLs)+len(checkURLs))
	verified := 0
	truncated := false
	if len(quarkURLs)+len(checkURLs) > maxVerifyLinks {
		truncated = true
		if len(quarkURLs) > maxVerifyLinks {
			quarkURLs = quarkURLs[:maxVerifyLinks]
		}
		room := maxVerifyLinks - len(quarkURLs)
		if room < 0 {
			room = 0
		}
		if len(checkURLs) > room {
			checkURLs = checkURLs[:room]
		}
	}

	if len(quarkURLs) > 0 {
		states, err := verifyQuarkLinks(ctx, client, quarkURLs)
		if err != nil {
			outcome.Note = "夸克链接校验失败（网络异常），本次结果未过滤：" + err.Error()
			return outcome
		}
		for url, state := range states {
			verdicts[url] = state
		}
		verified += len(quarkURLs)
	}

	if len(checkURLs) > 0 {
		items := make([]pansoubridge.CheckItem, 0, len(checkURLs))
		for _, url := range checkURLs {
			items = append(items, pansoubridge.CheckItem{
				DiskType: diskTypes[url],
				URL:      url,
				Password: passwords[url],
			})
		}
		checkCtx, cancel := context.WithTimeout(ctx, pansoubridge.CheckTimeout)
		checked, err := pansouHooks.check(checkCtx, items)
		cancel()
		if err != nil {
			outcome.Note = "链接校验失败（" + err.Error() + "），本次结果未过滤"
			return outcome
		}
		for index, item := range checked {
			state := "ok"
			if strings.EqualFold(strings.TrimSpace(item.State), "bad") {
				state = "bad"
			}
			// bridge 保留上游的返回顺序；优先按位置对齐，退化时再按 URL 匹配。
			if index < len(items) {
				verdicts[items[index].URL] = state
			}
			if item.URL != "" {
				verdicts[item.URL] = state
			}
		}
		verified += len(checkURLs)
	}

	unverifiedURLs := len(seen) - verified
	outcome.Available = verified > 0 || (prechecked > 0 && unverifiedURLs <= 0)
	switch {
	case !outcome.Available:
		reasons := make([]string, 0, 2)
		if client == nil {
			reasons = append(reasons, "未配置夸克 Cookie")
		}
		if !bridgeReady {
			reasons = append(reasons, "内置 pansou 未就绪")
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "没有可校验的链接")
		}
		if prechecked > 0 {
			outcome.Note = "下歌吧候选已预检，其余链接没有可用的校验器（" +
				strings.Join(reasons, "，") + "），其余结果未过滤"
		} else {
			outcome.Note = "没有可用的校验器（" + strings.Join(reasons, "，") + "），本次结果未过滤"
		}
	case truncated:
		outcome.Note = fmt.Sprintf("只校验了前 %d 条链接，其余未过滤", maxVerifyLinks)
	}

	kept := make([]source.Result, 0, len(results))
	for _, item := range results {
		if verdicts[strings.TrimSpace(item.ShareURL)] == "bad" {
			outcome.Filtered++
			continue
		}
		kept = append(kept, item)
	}
	outcome.Results = kept
	return outcome
}

// verifyQuarkLinks 用 QAS 自己的 GetStoken 并行校验一组夸克分享链接。
// 返回 URL→ok/bad；任何一条出现非 API 错误（拨号失败、TLS、超时）就整批判为
// "校验不可用"，由调用方退化成未过滤。
func verifyQuarkLinks(ctx context.Context, client *quark.Client, urls []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, verifyBudget)
	defer cancel()

	verdicts := make(map[string]string, len(urls))
	var mu sync.Mutex
	var wg sync.WaitGroup
	var fatal error
	var once sync.Once
	sem := make(chan struct{}, verifyWorkers)

	for _, url := range urls {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			defer func() { <-sem }()
			state, err := verifyQuarkLink(client, url)
			if err != nil {
				once.Do(func() { fatal = err })
				return
			}
			mu.Lock()
			verdicts[url] = state
			mu.Unlock()
		}(url)
	}
	wg.Wait()

	if fatal != nil {
		return nil, fatal
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("校验超过 %s 预算: %w", verifyBudget, ctx.Err())
	}
	return verdicts, nil
}

// verifyQuarkLink 校验一条夸克链接：解析不出 /s/<id> 或上游明确报错的视为失效，
// 其余错误（网络层）交给调用方决定是否退化。
func verifyQuarkLink(client *quark.Client, url string) (string, error) {
	ref, err := quark.ExtractShareURL(url)
	if err != nil {
		// 连分享 id 都解析不出来，本来就不可能被转存。
		return "bad", nil
	}
	if _, err := client.GetStoken(ref.PwdID, ref.Passcode); err != nil {
		var apiErr *quark.APIError
		if errors.As(err, &apiErr) {
			// Cookie 失效不是"这条链接坏了"：整批退化成未过滤，别把搜索结果清空。
			if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden ||
				apiErr.Code == 31001 || strings.Contains(apiErr.Message, "登录") {
				return "", fmt.Errorf("夸克 Cookie 可能已失效（%s）", apiErr.Message)
			}
			// 上游明确说这条分享不可用（不存在/已取消/密码错）。
			return "bad", nil
		}
		return "", err
	}
	return "ok", nil
}

// guessDiskType 从链接推断网盘类型（pansou 的 CheckItem 需要它）。
// 只覆盖 pansou 校验器支持的盘；推断不出来就返回空，调用方保留链接不校验。
func guessDiskType(rawURL string) string {
	lower := strings.ToLower(rawURL)
	for _, probe := range []struct {
		diskType string
		markers  []string
	}{
		{"quark", []string{"pan.quark.cn", "quark"}},
		{"uc", []string{"drive.uc.cn", "uc.cn"}},
		{"aliyun", []string{"aliyundrive.com", "alipan.com", "aliyundrive"}},
		{"baidu", []string{"pan.baidu.com", "baidu.com"}},
		{"tianyi", []string{"cloud.189.cn", "189.cn"}},
		{"123", []string{"123pan.com", "123684.com", "123865.com", "123pan.cn"}},
		{"xunlei", []string{"pan.xunlei.com", "xunlei"}},
		{"115", []string{"115.com", "115cdn.com", "anxia.com"}},
		{"mobile", []string{"yun.139.com", "139.com"}},
	} {
		for _, marker := range probe.markers {
			if strings.Contains(lower, marker) {
				return probe.diskType
			}
		}
	}
	return ""
}

// ---------- POST /api/links/check ----------

// handleLinksCheck 对齐 pansou 的 POST /api/check/links：{items:[{disk_type,url,password}]}。
// 内置未就绪时返回 503（并说明改用远程模式或配置搜索源），而不是伪装成 200。
func (s *Server) handleLinksCheck(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Items []struct {
			DiskType string `json:"disk_type"`
			URL      string `json:"url"`
			Password string `json:"password"`
		} `json:"items"`
		ProxyURL string `json:"proxy_url"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(request.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	if len(request.Items) > maxLinkCheckItems {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("items 最多 %d 条", maxLinkCheckItems))
		return
	}

	cfg := s.store.Sources().PanSou
	if s.resolvePansouMode(cfg) != source.PanSouModeEmbedded {
		writeError(w, http.StatusServiceUnavailable, s.linksCheckUnavailableMessage(cfg))
		return
	}

	items := make([]pansoubridge.CheckItem, 0, len(request.Items))
	for index, item := range request.Items {
		url := strings.TrimSpace(item.URL)
		if url == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("items[%d] 缺少 url", index))
			return
		}
		diskType := strings.ToLower(strings.TrimSpace(item.DiskType))
		if diskType == "" {
			diskType = guessDiskType(url)
		}
		if diskType == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("items[%d] 缺少 disk_type，且无法从链接推断网盘类型", index))
			return
		}
		items = append(items, pansoubridge.CheckItem{
			DiskType: diskType,
			URL:      url,
			Password: strings.TrimSpace(item.Password),
		})
	}

	// request.ProxyURL 本波次只接收不生效：内置模式只有一个出口（Init 时的
	// embedded.proxy_url），bridge.Check 没有逐次代理参数。
	ctx, cancel := context.WithTimeout(r.Context(), pansoubridge.CheckTimeout+2*time.Second)
	defer cancel()
	checked, err := pansouHooks.check(ctx, items)
	if err != nil {
		writeError(w, http.StatusBadGateway, "链接校验失败："+err.Error())
		return
	}

	views := make([]map[string]any, 0, len(checked))
	for _, item := range checked {
		views = append(views, map[string]any{
			"disk_type":      item.DiskType,
			"url":            item.URL,
			"normalized_url": item.NormalizedURL,
			"state":          item.State,
			"summary":        item.Summary,
			"cache_hit":      item.CacheHit,
			"checked_at":     item.CheckedAt,
			"expires_at":     item.ExpiresAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"mode":    source.PanSouModeEmbedded,
			"total":   len(views),
			"results": views,
		},
	})
}

func (s *Server) linksCheckUnavailableMessage(cfg source.PanSouConfig) string {
	mode := cfg.ModeOrDefault()
	if _, initErr := s.pansouStatus(); initErr != nil {
		return fmt.Sprintf("内置 pansou 不可用（%v）：/api/links/check 只在内置模式下可用；请改用远程 PanSou 的 /api/check/links", initErr)
	}
	return fmt.Sprintf("内置 pansou 未启用（mode=%s）：/api/links/check 只在内置模式下可用；把 search.pansou.mode 设为 embedded（或 auto 且不配远程实例），或改用远程 PanSou 的 /api/check/links", mode)
}

// ---------- GET /api/pansou/health ----------

// handlePansouHealth 暴露内置/远程的 liveness。探测失败一律是 200 + reachable=false，
// 用 5xx 表达"搜索源挂了"只会把控制台自己的健康检查一起拖红。
func (s *Server) handlePansouHealth(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Sources().PanSou
	mode := cfg.ModeOrDefault()
	data := map[string]any{"mode": mode, "reachable": false}

	// effective_mode 是 /api/search 现在真的会用的后端。mode=embedded 但 Init 失败时
	// 用 "failed" 表达"内置起不来且不会换源"——它既不是 embedded（不可用），也不是
	// remote（不会偷偷切过去），巡检/UI 必须能把这两种情况分开。
	effective := ""
	switch {
	case !cfg.Enable:
		data["message"] = "搜索源未启用：到「设置 → 搜索源」启用 PanSou（mode=auto/embedded 用内置，remote 用远程实例）"
	case mode == source.PanSouModeRemote:
		if len(cfg.Endpoints()) > 0 {
			effective = source.PanSouModeRemote
		} else {
			data["message"] = "mode=remote 但未配置远程实例：请填写 server 或 servers"
		}
	default:
		switch {
		case s.ensurePansou(cfg, true):
			effective = source.PanSouModeEmbedded
		case mode == source.PanSouModeEmbedded:
			effective = pansouEffectiveFailed
		case len(cfg.Endpoints()) > 0:
			effective = source.PanSouModeRemote // auto：内置失败才降级
		default:
			data["message"] = "内置 pansou 不可用且未配置远程实例：请修复内置配置，或填写 server/servers"
		}
	}
	data["effective_mode"] = effective
	if _, initErr := s.pansouStatus(); initErr != nil {
		data["embedded_error"] = initErr.Error()
	}

	// embedded 与 failed 都要给出内置细节：失败时 UI 需要看到原因与插件/缓存现状。
	if effective == source.PanSouModeEmbedded || effective == pansouEffectiveFailed {
		info := pansouHooks.health()
		view, warnings := embeddedHealthView(info)
		data["embedded"] = view
		// reachable 看的是"这个进程里内置能不能用"（runtime 状态），而不是本次
		// HealthInfo 的 initialized：Init 成功但 Health 尚未刷新也应当算可达。
		data["reachable"] = effective == source.PanSouModeEmbedded
		if len(warnings) > 0 {
			data["warnings"] = warnings
			for _, warning := range warnings {
				// 代理来源是 env 属于必须打 WARN 的异常（内置模式的默认是显式直连）。
				s.logger.Printf("WARN 内置 pansou：%s", warning)
			}
		}
	}
	if effective == source.PanSouModeRemote {
		probe := s.probeRemotePansou(r.Context(), cfg)
		data["remote"] = probe
		data["reachable"] = probe["reachable"]
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
}

// embeddedHealthView 把 bridge 的 HealthInfo 翻成 snake_case JSON（bridge 的类型
// 没有 json tag，直接塞进响应会露出 Go 字段名），并收集需要告警的项。
//
// 三个插件字段的语义别混：available_plugins 是编译进本二进制的全集（排序，UI 画
// "能开哪些源"要用它）；plugins 是本次生效的交集（白名单 ∩ 全集）；whitelist 是
// 配置原样（空 = 全部可启用）。拿 plugins 画可选项会把"用户关掉了"误画成
// "这台机器没有"。
func embeddedHealthView(info pansoubridge.HealthInfo) (map[string]any, []string) {
	view := map[string]any{
		"initialized":                    info.Initialized,
		"appdata":                        info.Appdata,
		"cache_path":                     info.CachePath,
		"cache_max_size_mb":              info.CacheMaxSizeMB,
		"whitelist":                      stringSlice(info.Whitelist),
		"plugins":                        stringSlice(info.Plugins),
		"missing":                        stringSlice(info.Missing),
		"available_plugins":              stringSlice(info.AvailablePlugins),
		"imported_count":                 info.ImportedCount,
		"channels":                       stringSlice(info.Channels),
		"outbound_max_concurrency":       info.OutboundMaxConcurrency,
		"background_workers":             info.AsyncMaxBackgroundWorkers,
		"background_tasks":               info.AsyncMaxBackgroundTasks,
		"auth_enabled":                   info.AuthEnabled,
		"proxy_url":                      info.ProxyURL,
		"proxy_source":                   info.ProxySource,
		"async_response_timeout_seconds": info.AsyncResponseTimeout.Seconds(),
		"plugin_batch_timeout_seconds":   info.PluginBatchTimeout.Seconds(),
		"plugin_timeout_seconds":         info.PluginTimeout.Seconds(),
	}
	var warnings []string
	if info.ProxySource == pansoubridge.ProxySourceEnv {
		warnings = append(warnings, "出口代理来自环境变量（内置模式默认显式直连；应清掉 HTTP(S)_PROXY 或配置 embedded.proxy_url）："+info.ProxyURL)
	}
	if !info.Initialized {
		warnings = append(warnings, "内置 pansou 尚未初始化")
	}
	if len(info.Missing) > 0 {
		warnings = append(warnings, "白名单里这些插件没有编进二进制："+strings.Join(info.Missing, ","))
	}
	return view, warnings
}

func stringSlice(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// probeRemotePansou 用 3s 超时探远程实例的 /api/health（pansou 自己的路由）。
// 失败返回 reachable=false + error，不返回 5xx。
func (s *Server) probeRemotePansou(ctx context.Context, cfg source.PanSouConfig) map[string]any {
	endpoints := cfg.Endpoints()
	result := map[string]any{"reachable": false}
	if len(endpoints) == 0 {
		result["message"] = "未配置远程实例"
		return result
	}
	endpoint := endpoints[0]
	result["server"] = endpoint

	ctx, cancel := context.WithTimeout(ctx, pansouHealthProbeTimeout)
	defer cancel()
	start := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/health", nil)
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	response, err := s.http.Do(request)
	if err != nil {
		result["latency_ms"] = time.Since(start).Milliseconds()
		result["error"] = err.Error()
		return result
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	result["latency_ms"] = time.Since(start).Milliseconds()
	result["status"] = response.StatusCode
	if response.StatusCode >= 400 {
		result["error"] = fmt.Sprintf("上游返回状态码 %d", response.StatusCode)
		return result
	}
	var payload struct {
		Status string `json:"status"`
		Code   int    `json:"code"`
	}
	if err := json.Unmarshal(raw, &payload); err == nil {
		if payload.Status != "" {
			result["upstream_status"] = payload.Status
		}
		if payload.Code != 0 {
			result["upstream_code"] = payload.Code
		}
	}
	result["reachable"] = true
	return result
}
