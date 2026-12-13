// Package pansoubridge 在 QAS 进程内运行 pansou（源码见 third_party/pansou）。
//
// 对外只有四个入口：Init / Search / Check / Health（Health 的类型叫 HealthInfo，
// 因为 Go 不允许包内同名类型与函数共存）。调用方（CLI、server、MCP）不需要 import
// pansou 的任何包，也不需要知道它的全局状态与服务构造顺序。
//
// 三条硬约束（每一条都踩过，见 docs/pansou-embed-spike.md）：
//
//  1. **不要用 -tags sonic（或 -tags "sonic avx"）构建**。vendor 里的 util/json 已经
//     换成标准库，但那个 tag 会把 bytedance/sonic 重新拉回编译图，而在 go ≥1.26 上
//     sonic v1.14.0 直接编不过（undefined: GoMapIterator）。构建脚本一律不带 sonic。
//  2. pansou 的配置**全部来自环境变量**，且用的是一批通用名字（PORT、CACHE_PATH、
//     AUTH_ENABLED、CHANNELS、ENABLED_PLUGINS、OUTBOUND_MAX_CONCURRENCY……）。fpk
//     启动脚本里任何全局 export 都会被它悄悄继承，所以 Init 必须在 config.Init()
//     之后把每个它关心的字段整段覆盖成本进程的值（见 applyHostOverrides）。
//  3. pansou 是"进程级单例"（config.AppConfig、插件注册表、两级缓存都在包里）。
//     Init 只生效一次；重复调用返回 ErrAlreadyInitialized，不会重建任何目录。
package pansoubridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	pansouconfig "pansou/config"
	pansouplugin "pansou/plugin"
	pansouservice "pansou/service"
	pansouutil "pansou/util"
	pansoucache "pansou/util/cache"
)

// CacheDirName 是 pansou 缓存目录在宿主 appdata 下的名字。
const CacheDirName = "pansou-cache"

// 内置默认档位。取值的依据见 docs/pansou-embed-spike.md §6（R1/R3/R8）：
// NAS 上一次搜索不该把家里上行打满，所以出口总闸与后台工作池都要压到个位数。
const (
	defaultCacheMaxSizeMB         = 64
	defaultOutboundMaxConcurrency = 8
	defaultAsyncBackgroundWorkers = 8
	defaultAsyncBackgroundTasks   = 32
	// defaultAsyncResponseTimeout 是插件异步窗口。上游默认 4 秒，是给"独立部署 +
	// 自己挑几个插件"定的；内置模式一次挂 21 个插件、共用一个 8 路出口，4 秒内
	// 能回来的源明显偏少，所以内置默认抬到 8 秒（先拿到已回来的，其它后台补）。
	// 超过这个窗口的插件不丢结果：返回"处理中"，后台补跑完再并进主缓存。
	defaultAsyncResponseTimeout   = 8 * time.Second
	minimumOutboundMaxConcurrency = 1
	maximumOutboundMaxConcurrency = 128
	maximumCacheMaxSizeMB         = 4096
)

// ErrAlreadyInitialized 表示 Init 已经生效过一次（pansou 的全局状态不可重入）。
var ErrAlreadyInitialized = errors.New("pansoubridge: 已初始化，Init 只能生效一次")

// ErrNotInitialized 表示在 Init 之前调用了 Search/Check。
var ErrNotInitialized = errors.New("pansoubridge: 尚未初始化，先调用 Init")

// ErrEmptyKeyword 表示搜索关键词为空（上游 Search 对空串没有意义，只能拿到 TG 频道兜底）。
var ErrEmptyKeyword = errors.New("pansoubridge: 关键词不能为空")

// Options 是宿主能决定的全部 pansou 参数。零值字段一律落到"内置默认档"，
// 不会回落到 pansou 自己的环境变量默认（那是独立部署的默认，写在 NAS 上就太大）。
type Options struct {
	// Plugins 是插件白名单（顺序即注册顺序）。空表示用 DefaultPlugins——而
	// DefaultPlugins 就是二进制可启用的全集，所以"空"在语义上等于"全部可用"。
	// 名单里写了二进制没导入的名字不会报错：pansou 只会安静地少一个源，
	// 所以 Init 会把它算进 HealthInfo.Missing 并打一行告警。
	Plugins []string
	// Channels 是要搜索的 TG 频道。默认空：内置模式只用插件，不打 t.me。
	Channels []string
	// ProxyURL 是 pansou 出口代理。默认空 = 直连，且**不继承**宿主环境的
	// HTTP(S)_PROXY/NO_PROXY/ALL_PROXY。
	//
	// 能让"空 = 直连"成立的只有一处：vendor patch 8/8。上游把代理选择藏在
	// http.ProxyFromEnvironment 里（util/http_util.go 的 BuildProxyFunc），那是读
	// 进程环境变量的，清空 config 字段并不能关掉它；所以 bridge 在 Init 里既打开
	// config.EnvProxyDisabled，又在 InitHTTPClient 之后把已经装好的 selector 逐个
	// 换成显式函数（见 proxy.go）。
	ProxyURL string
	// CacheMaxSizeMB 两级磁盘缓存上限（pansou 默认 100，内置压到 64）。
	CacheMaxSizeMB int
	// OutboundMaxConcurrency 全进程出口并发总闸（pansou 默认 128）。
	OutboundMaxConcurrency int
	// AsyncMaxBackgroundWorkers / AsyncMaxBackgroundTasks 是后台补跑的工作池。
	AsyncMaxBackgroundWorkers int
	AsyncMaxBackgroundTasks   int
	// AsyncResponseTimeout 是插件异步窗口（超时就返回"处理中"并后台补缓存）。
	// 零值落到内置默认 8s（上游独立部署的默认是 4s）。
	AsyncResponseTimeout time.Duration
	// PluginBatchTimeout 是插件批任务软截止（一次搜索最多等多久）。
	PluginBatchTimeout time.Duration
	// PluginTimeout 是单个插件的处理超时（pansou 的 PLUGIN_TIMEOUT，默认 10s）。
	// 这个值一身兼三职：没自定义超时的插件的后台客户端上限、批任务软截止的回退值、
	// 后台补齐批截止的回退值。NAS 上冷启动要拿到结果，通常要把它抬到 15~20s。
	PluginTimeout time.Duration
}

func (o Options) normalized() Options {
	n := o
	if len(n.Plugins) == 0 {
		n.Plugins = append([]string(nil), DefaultPlugins...)
	}
	if n.Channels == nil {
		n.Channels = []string{}
	} else {
		n.Channels = append([]string(nil), n.Channels...)
	}
	n.Plugins = dedupeTrimmed(n.Plugins)
	if n.CacheMaxSizeMB <= 0 {
		n.CacheMaxSizeMB = defaultCacheMaxSizeMB
	}
	if n.CacheMaxSizeMB > maximumCacheMaxSizeMB {
		n.CacheMaxSizeMB = maximumCacheMaxSizeMB
	}
	if n.OutboundMaxConcurrency <= 0 {
		n.OutboundMaxConcurrency = defaultOutboundMaxConcurrency
	}
	if n.OutboundMaxConcurrency < minimumOutboundMaxConcurrency {
		n.OutboundMaxConcurrency = minimumOutboundMaxConcurrency
	}
	if n.OutboundMaxConcurrency > maximumOutboundMaxConcurrency {
		n.OutboundMaxConcurrency = maximumOutboundMaxConcurrency
	}
	if n.AsyncMaxBackgroundWorkers <= 0 {
		n.AsyncMaxBackgroundWorkers = defaultAsyncBackgroundWorkers
	}
	if n.AsyncMaxBackgroundTasks <= 0 {
		n.AsyncMaxBackgroundTasks = defaultAsyncBackgroundTasks
	}
	if n.AsyncResponseTimeout <= 0 {
		n.AsyncResponseTimeout = defaultAsyncResponseTimeout
	}
	return n
}

// HealthInfo 是 Health() 的返回值：内置 pansou 的可观测面。全部字段只读，
// 不含任何 Cookie/密钥；代理地址按 pansou 的规则打码。
type HealthInfo struct {
	Initialized bool
	// Appdata 是宿主传入的数据目录，CachePath 是 <Appdata>/pansou-cache。
	Appdata   string
	CachePath string
	// CacheMaxSizeMB 是两级磁盘缓存上限。
	CacheMaxSizeMB int
	// Whitelist 是请求的白名单；Plugins 是真正注册上的（白名单 ∩ 二进制里导入的）；
	// Missing 是白名单里有、但这次编译没导入的（安静少源，不是错误）。
	//
	// Whitelist 是**配置原样**（去空白、去重，但空就是空）：空表示"没有指定"，也就是
	// 用 DefaultPlugins，而 DefaultPlugins 恰好等于二进制可启用的全集。所以把
	// Whitelist 当成"用户勾了哪些"来读，别把 DefaultPlugins 当成用户的意图。
	Whitelist []string
	// Plugins 是**本次生效**的插件（白名单 ∩ 二进制可启用集合），已排序。
	Plugins []string
	Missing []string
	// AvailablePlugins 是编译进本二进制的全部插件（排序）：这次不可用不代表下次不可用，
	// 它是"运行时能打开的开关集合"，UI/巡检据此画可选项。ImportedCount 是它的长度。
	AvailablePlugins []string
	ImportedCount    int
	// Channels 是 TG 频道列表，内置模式默认为空（只用插件）。
	Channels []string
	// OutboundMaxConcurrency 是全进程出口并发总闸。
	OutboundMaxConcurrency    int
	AsyncMaxBackgroundWorkers int
	AsyncMaxBackgroundTasks   int
	// AuthEnabled 恒为 false：内置模式不挂 pansou 自己的 HTTP/JWT 认证。
	AuthEnabled bool
	// ProxyURL 是**实际生效**的出口代理（已打码）；空表示直连。
	// 它是探 http.DefaultTransport 的选择器得到的，不是复述 Options——
	// 两者不一致时（例如环境变量又回来了）应以这里为准。
	ProxyURL string
	// ProxySource 说明 ProxyURL 的来源：direct（显式直连，不看环境变量）、
	// options（宿主用 Options.ProxyURL 指定）、env（异常：仍是环境变量代理）、
	// unknown（读选择器时出错）。
	ProxySource          string
	AsyncResponseTimeout time.Duration
	PluginBatchTimeout   time.Duration
	PluginTimeout        time.Duration
}

type bridgeState struct {
	appdata   string
	cachePath string
	options   Options
	search    *pansouservice.SearchService
	check     *pansouservice.CheckService
	writer    *pansoucache.DelayedBatchWriteManager

	// whitelist 是配置原样（空=未指定），imported 是本次编译导入的全集。
	whitelist []string
	active    []string
	missing   []string
	imported  []string
}

var (
	mu      sync.Mutex
	current *bridgeState
)

// Init 在进程内启动 pansou。appdata 是宿主的应用数据目录（fpk 里是
// /vol1/@appdata/qas），缓存落在 <appdata>/pansou-cache。
//
// 初始化顺序照搬上游 main.initApp（spike §5.6 已逐条实测）：
//
//	config.Init() → 覆盖字段 → util.InitHTTPClient() → 重钉代理 selector →
//	缓存写入管理器 → plugin.InitAsyncPluginSystem() → 插件管理器 + 白名单过滤 →
//	NewSearchService
//
// 顺序敏感点：service 包 init() 只在 AppConfig != nil 时建缓存（包 init 阶段恒为
// nil），真正的两级缓存在 NewSearchService 里惰性创建并读 CachePath，所以配置必须
// 在那之前就绪；缓存写入管理器必须在 SetGlobalCacheWriteManager 之前构造。
func Init(appdata string, opts Options) error {
	mu.Lock()
	defer mu.Unlock()

	if current != nil {
		return fmt.Errorf("%w（appdata=%s）；重复调用不会重建缓存目录",
			ErrAlreadyInitialized, current.appdata)
	}

	appdata = strings.TrimSpace(appdata)
	if appdata == "" {
		return errors.New("pansoubridge: appdata 不能为空")
	}
	abs, err := filepath.Abs(appdata)
	if err != nil {
		return fmt.Errorf("pansoubridge: 解析 appdata 失败: %w", err)
	}
	cachePath := filepath.Join(abs, CacheDirName)
	n := opts.normalized()
	// requested 是配置原样：空 = 没指定（下面用 DefaultPlugins 兜），不能把兜底后的
	// 名单当成"用户勾了 21 个"回显给 UI。
	requested := dedupeTrimmed(opts.Plugins)

	// 代理必须在动手之前就校验：非法地址要在这里就报错，而不是等到第一次搜索
	// 才在某个 goroutine 里炸（那时错误已经离开调用栈，只剩一行日志）。
	proxySelector, err := proxySelectorFor(n.ProxyURL)
	if err != nil {
		return err
	}

	// 宿主的 GC 设置必须前后成对：pansou 的 config.Init() 会无条件调用
	// debug.SetGCPercent(AppConfig.GCPercent)，而它的默认值是 50（不是 Go 的 100），
	// OPTIMIZE_MEMORY 默认还开着（会 FreeOSMemory）。这些都是进程级全局副作用，
	// 不还原就等于把 QAS 自己的 GC 阈值改成了别的东西。读取当前值要借
	// SetGCPercent(-1)（它返回旧值），读完立刻还原。
	previousGC := debug.SetGCPercent(-1)
	debug.SetGCPercent(previousGC)
	defer debug.SetGCPercent(previousGC)

	pansouconfig.Init() // 读环境变量（可能已被 fpk 的全局 export 污染）
	applyHostOverrides(n, cachePath, previousGC)

	pansouutil.InitHTTPClient()
	// InitHTTPClient 之后必须再"钉死"一次代理：上游在"没配 ProxyURL"时把
	// DEFAULT/PROXY 选择器接到 http.ProxyFromEnvironment 上，而那是读进程环境变量的
	// （fpk 的全局 export 就藏在这儿）。config 里的字段清空并不足以关掉它，
	// 所以这里把反悔的机会彻底断掉——见 applyProxySelector 的说明。
	if err := applyProxySelector(proxySelector); err != nil {
		return err
	}

	writer, err := pansoucache.NewDelayedBatchWriteManager()
	if err != nil {
		return fmt.Errorf("pansoubridge: 缓存写入管理器初始化失败: %w", err)
	}
	if err := writer.Initialize(); err != nil {
		return fmt.Errorf("pansoubridge: 缓存写入管理器启动失败: %w", err)
	}
	pansouservice.SetGlobalCacheWriteManager(writer)

	pansouplugin.InitAsyncPluginSystem()

	imported := pluginNames(pansouplugin.GetRegisteredPlugins())
	pm := pansouplugin.NewPluginManager()
	pm.RegisterGlobalPluginsWithFilter(n.Plugins)
	active := pluginNames(pm.GetPlugins())
	if len(active) == 0 {
		return fmt.Errorf("pansoubridge: 白名单 %v 与本次编译导入的插件（%v）没有交集",
			n.Plugins, imported)
	}

	svc := pansouservice.NewSearchService(pm)

	if info, statErr := os.Stat(cachePath); statErr != nil || !info.IsDir() {
		return fmt.Errorf("pansoubridge: 缓存目录 %s 未就绪（%v）", cachePath, statErr)
	}

	missing := difference(n.Plugins, imported)
	if len(missing) > 0 {
		// 上游行为是"安静地少一个源"，内置模式必须显式说出来，否则 UI 上「裁掉了」
		// 和「拼错了名字」长得一模一样。
		fmt.Printf("[pansoubridge] 白名单里的插件没有编进二进制，将不会参与搜索: %v\n", missing)
	}

	current = &bridgeState{
		appdata:   abs,
		cachePath: cachePath,
		options:   n,
		search:    svc,
		check:     pansouservice.NewCheckService(),
		writer:    writer,
		whitelist: requested,
		active:    active,
		missing:   missing,
		imported:  imported,
	}
	return nil
}

// applyHostOverrides 把 pansou 从环境变量读到的字段整段覆盖成 QAS 的值。
//
// 为什么必须"覆盖"而不是"设置环境变量"：
//   - pansou 的包 init()（各插件构造、util 的默认值）早于 main 执行，os.Setenv 来不及；
//   - 在 QAS 进程里 os.Setenv 会污染全局，影响 QAS 自己和插件。
//
// 覆盖清单与理由（键名 = pansou 读的环境变量名）：
//
//	PORT                    → 内置不挂 HTTP 服务，清空（默认 8080/8888 会误导日志）
//	PROXY/HTTP(S)_PROXY/NO_PROXY/ALL_PROXY → 一律不继承宿主环境；只认 Options.ProxyURL。
//	  注意：这一条**不是**清空四个字段就能成立的——上游把选择器接在
//	  http.ProxyFromEnvironment 上（它读进程环境变量），所以还要 EnvProxyDisabled
//	  （vendor patch 8/8）+ Init 之后重钉 selector（proxy.go）。
//	CACHE_PATH              → <appdata>/pansou-cache（默认是 ./cache，fpk 里 cwd 不可靠）
//	CACHE_MAX_SIZE          → 64MB
//	AUTH_ENABLED            → false（内置模式不暴露 pansou 自己的 JWT 面）
//	AUTH_USERS/JWT_SECRET   → 清空
//	CHANNELS                → Options.Channels（默认空，只用插件）
//	ENABLED_PLUGINS         → 白名单（上游"不设置就一个插件都不注册"）
//	OUTBOUND_MAX_CONCURRENCY→ 8（上游默认 128）
//	ASYNC_MAX_BACKGROUND_WORKERS/TASKS → 8/32
//	ASYNC_RESPONSE_TIMEOUT  → 8s（上游默认 4s；21 个插件共用 8 路出口，4s 收不齐）
//	GC_PERCENT/OPTIMIZE_MEMORY → 还原宿主的 GC 设置
//
// 没有覆盖的：GOMEMLIMIT。它只被 util/memlimit.ApplyFromCgroup 读取，而那条路
// 只有上游 main.go 会调；内置模式不调，所以 GOMEMLIMIT 对 pansou 无影响。不过
// Go runtime 自己读 GOMEMLIMIT、GC_PERCENT 之外的名字也都还在环境里，fpk 侧仍应
// 避免全局 export 这些通用名（这是"我们欠上游"的一条，见 VENDOR.md）。
func applyHostOverrides(n Options, cachePath string, previousGC int) {
	pansouconfig.ApplyOverrides(func(c *pansouconfig.Config) {
		c.Port = ""
		c.ProxyURL = n.ProxyURL
		c.HTTPProxyURL = ""
		c.HTTPSProxyURL = ""
		c.NoProxy = ""
		// 关键：清空上面四个字段**不足以**关掉环境变量代理——上游在"未配置"时用的是
		// http.ProxyFromEnvironment（vendor patch 8/8 之前的 BuildProxyFunc）。打开这个
		// 开关，util 侧的选择器才会把"未配置"解释成直连。
		c.EnvProxyDisabled = true

		c.CacheEnabled = true
		c.CachePath = cachePath
		c.CacheMaxSizeMB = n.CacheMaxSizeMB

		c.AuthEnabled = false
		c.AuthUsers = nil
		c.AuthJWTSecret = ""

		c.DefaultChannels = n.Channels
		c.EnabledPlugins = n.Plugins
		c.AsyncPluginEnabled = true

		c.OutboundMaxConcurrency = n.OutboundMaxConcurrency
		c.AsyncMaxBackgroundWorkers = n.AsyncMaxBackgroundWorkers
		c.AsyncMaxBackgroundTasks = n.AsyncMaxBackgroundTasks
		// normalized() 已经保证为正，所以这里无条件覆盖（不再"零值就沿用上游"）。
		if n.AsyncResponseTimeout > 0 {
			c.AsyncResponseTimeout = int(n.AsyncResponseTimeout / time.Second)
			c.AsyncResponseTimeoutDur = n.AsyncResponseTimeout
		}
		if n.PluginBatchTimeout > 0 {
			c.PluginBatchTimeout = n.PluginBatchTimeout
		}
		if n.PluginTimeout > 0 {
			c.PluginTimeout = n.PluginTimeout
		}

		c.GCPercent = previousGC
		c.OptimizeMemory = false
	})
}

// Health 返回内置 pansou 的可观测面；未初始化时返回 Initialized=false 的零值，
// 不 panic、不触发任何初始化。
func Health() HealthInfo {
	mu.Lock()
	st := current
	mu.Unlock()
	if st == nil {
		return HealthInfo{}
	}
	info := HealthInfo{
		Initialized:               true,
		Appdata:                   st.appdata,
		CachePath:                 st.cachePath,
		CacheMaxSizeMB:            st.options.CacheMaxSizeMB,
		Whitelist:                 append([]string(nil), st.whitelist...),
		Plugins:                   append([]string(nil), st.active...),
		Missing:                   append([]string(nil), st.missing...),
		AvailablePlugins:          append([]string(nil), st.imported...),
		ImportedCount:             len(st.imported),
		Channels:                  append([]string(nil), st.options.Channels...),
		OutboundMaxConcurrency:    st.options.OutboundMaxConcurrency,
		AsyncMaxBackgroundWorkers: st.options.AsyncMaxBackgroundWorkers,
		AsyncMaxBackgroundTasks:   st.options.AsyncMaxBackgroundTasks,
		AuthEnabled:               false,
		AsyncResponseTimeout:      st.options.AsyncResponseTimeout,
		PluginBatchTimeout:        st.options.PluginBatchTimeout,
		PluginTimeout:             st.options.PluginTimeout,
	}
	if pansouconfig.AppConfig != nil {
		info.AuthEnabled = pansouconfig.AppConfig.AuthEnabled
		info.Channels = append([]string(nil), pansouconfig.AppConfig.DefaultChannels...)
		info.OutboundMaxConcurrency = pansouconfig.AppConfig.OutboundMaxConcurrency
		info.AsyncMaxBackgroundWorkers = pansouconfig.AppConfig.AsyncMaxBackgroundWorkers
		info.AsyncMaxBackgroundTasks = pansouconfig.AppConfig.AsyncMaxBackgroundTasks
		info.AsyncResponseTimeout = pansouconfig.AppConfig.AsyncResponseTimeoutDur
		info.PluginBatchTimeout = pansouconfig.AppConfig.PluginBatchTimeout
		info.PluginTimeout = pansouconfig.AppConfig.PluginTimeout
	}
	// 代理行必须反映**实际生效**的选择器：上游的日志/配置里"未配置"到底意味着直连
	// 还是"走环境变量"，只看 config 字段是分不出来的（见 proxy.go 的说明）。
	info.ProxyURL, info.ProxySource = effectiveProxy(st.options.ProxyURL)
	// 插件注册表是 map，遍历顺序随机；Health 是给人读的，排一下序（白名单本身保留
	// 请求顺序，因为那才是注册顺序）。
	sort.Strings(info.Plugins)
	sort.Strings(info.AvailablePlugins)
	return info
}

func snapshot() (*bridgeState, error) {
	mu.Lock()
	st := current
	mu.Unlock()
	if st == nil {
		return nil, ErrNotInitialized
	}
	return st, nil
}

func pluginNames(plugins []pansouplugin.AsyncSearchPlugin) []string {
	names := make([]string, 0, len(plugins))
	for _, p := range plugins {
		names = append(names, p.Name())
	}
	return names
}

func dedupeTrimmed(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		name := strings.TrimSpace(item)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func difference(want, have []string) []string {
	haveSet := make(map[string]bool, len(have))
	for _, name := range have {
		haveSet[name] = true
	}
	var out []string
	for _, name := range want {
		if !haveSet[name] {
			out = append(out, name)
		}
	}
	return out
}
