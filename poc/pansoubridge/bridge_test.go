package pansoubridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"testing"

	pansouconfig "pansou/config"
	pansouutil "pansou/util"
)

// 本文件守住 bridge 的四条硬要求：Init 幂等、缓存落在 appdata、环境变量不被继承、
// 白名单插件数正确、Health 可读。
//
// 环境变量污染必须在**调用 Init 之前**注入，所以放在 TestMain 里；pansou 的配置是
// 全局单例，整个测试进程只能 Init 一次，所有用例共享这一份状态。

const (
	testCacheMaxSizeMB = 32
	// 这两个路径必须**不存在**：一个是被污染的环境变量指过去的，一个是 pansou
	// 默认的 ./cache（fpk 里 cwd 不可靠）。
	testLeakedCachePath = "/tmp/qas-pansoubridge-leaked-cache"
)

var (
	testAppdata  string
	testGCBefore int
)

func TestMain(m *testing.M) {
	// 子进程模式（proxy_test.go 的显式代理用例）：整个测试进程只跑那一条用例，
	// 不设污染环境变量、不调 Init、也不做收尾检查，因为父进程已经把状态定好了。
	// plugins_test.go 的部分白名单用例同理：白名单不同就得换一个进程 Init。
	if os.Getenv(proxyChildEnvVar) == "1" || os.Getenv(pluginsChildEnvVar) == "1" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "qas-pansoubridge-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "创建临时目录失败: %v\n", err)
		os.Exit(1)
	}
	testAppdata = filepath.Join(dir, "appdata")

	// 模拟"fpk 启动脚本里的全局 export"：全部是 pansou 会读的通用名，值都故意有害。
	for key, value := range map[string]string{
		"PORT":                         "19999",
		"CACHE_PATH":                   testLeakedCachePath,
		"CACHE_MAX_SIZE":               "4096",
		"AUTH_ENABLED":                 "true",
		"CHANNELS":                     "tgsearchers7,evilchannel",
		"OUTBOUND_MAX_CONCURRENCY":     "128",
		"ENABLED_PLUGINS":              "diduan,gying",
		"ASYNC_MAX_BACKGROUND_WORKERS": "64",
		"PROXY":                        "http://127.0.0.1:7890",
		"HTTP_PROXY":                   "http://127.0.0.1:7890",
		"HTTPS_PROXY":                  "http://127.0.0.1:7890",
		"ALL_PROXY":                    "http://127.0.0.1:7890",
	} {
		if err := os.Setenv(key, value); err != nil {
			fmt.Fprintf(os.Stderr, "设置环境变量 %s 失败: %v\n", key, err)
			os.Exit(1)
		}
	}

	// 记录 Init 之前的 GC 阈值：pansou 的 config.Init() 会无条件
	// debug.SetGCPercent(50)（它的默认值不是 Go 的 100），必须还原。
	testGCBefore = debug.SetGCPercent(-1)
	debug.SetGCPercent(testGCBefore)

	// 先取"插件包 init 阶段"的快照，再 Init：这是 quarktv/huban 这类插件的真实顺序。
	pluginInitTimeProxySelector = pansouutil.ProxyFuncForTransport()

	if err := Init(testAppdata, Options{CacheMaxSizeMB: testCacheMaxSizeMB}); err != nil {
		fmt.Fprintf(os.Stderr, "Init 失败: %v\n", err)
		os.Exit(1)
	}

	code := m.Run()

	// "第二次 Init 不重建缓存目录"只能放在所有用例之后：中途删目录会打乱其它用例
	// 的缓存写入（bbolt 文件还开着，Linux 上删掉的是 inode）。
	code = appendCode(code, checkSecondInitDoesNotRecreateCache())
	os.RemoveAll(dir)
	os.Exit(code)
}

func appendCode(code int, failures []string) int {
	for _, failure := range failures {
		fmt.Fprintln(os.Stderr, failure)
		if code == 0 {
			code = 1
		}
	}
	return code
}

func checkSecondInitDoesNotRecreateCache() []string {
	var failures []string
	cacheDir := filepath.Join(testAppdata, CacheDirName)
	if err := os.RemoveAll(cacheDir); err != nil {
		return append(failures, fmt.Sprintf("清理缓存目录失败: %v", err))
	}
	err := Init(testAppdata, Options{CacheMaxSizeMB: testCacheMaxSizeMB})
	if !errors.Is(err, ErrAlreadyInitialized) {
		failures = append(failures, fmt.Sprintf("第二次 Init 应返回 ErrAlreadyInitialized，实际 %v", err))
	}
	if _, statErr := os.Stat(cacheDir); !os.IsNotExist(statErr) {
		failures = append(failures, fmt.Sprintf("第二次 Init 重建了缓存目录 %s（stat err=%v）", cacheDir, statErr))
	}
	return failures
}

func TestInitIsNotReentrant(t *testing.T) {
	err := Init(filepath.Join(testAppdata, "other"), Options{})
	if !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("重复 Init 应返回 ErrAlreadyInitialized，实际 %v", err)
	}
	if got := Health(); got.Appdata != testAppdata {
		t.Errorf("重复 Init 不应改变 appdata：期望 %s，实际 %s", testAppdata, got.Appdata)
	}
}

func TestCachePathLandsUnderAppdata(t *testing.T) {
	want := filepath.Join(testAppdata, CacheDirName)
	info := Health()
	if info.CachePath != want {
		t.Fatalf("CachePath = %s，期望 %s", info.CachePath, want)
	}
	if stat, err := os.Stat(want); err != nil || !stat.IsDir() {
		t.Fatalf("缓存目录 %s 未创建: %v", want, err)
	}

	// 被污染的环境变量（CACHE_PATH）指过去的目录不能被创建。
	if _, err := os.Stat(testLeakedCachePath); !os.IsNotExist(err) {
		t.Errorf("泄漏的 CACHE_PATH 目录 %s 被创建了（stat err=%v）", testLeakedCachePath, err)
	}
	// pansou 默认的 ./cache 必须没有出现：go test 的 cwd 是包目录。
	for _, relative := range []string{"cache", filepath.Join("..", "cache")} {
		absolute, absErr := filepath.Abs(relative)
		if absErr != nil {
			t.Fatalf("解析 %s 失败: %v", relative, absErr)
		}
		if _, err := os.Stat(absolute); !os.IsNotExist(err) {
			t.Errorf("默认缓存目录 %s 被创建了（stat err=%v）", absolute, err)
		}
	}
}

// 环境变量里塞的每一个值都必须被 Init 覆盖掉，否则 fpk 里一次顺手的 export
// 就能改掉内置 pansou 的端口/缓存/认证/频道/并发。
func TestEnvVarsAreNotInherited(t *testing.T) {
	cfg := pansouconfig.AppConfig
	if cfg == nil {
		t.Fatal("config.AppConfig 未初始化")
	}
	if cfg.Port != "" {
		t.Errorf("Port = %q，期望被覆盖成空（内置不挂 pansou 的 HTTP 服务）", cfg.Port)
	}
	if cfg.CachePath != filepath.Join(testAppdata, CacheDirName) {
		t.Errorf("CachePath = %q，被 CACHE_PATH 污染了", cfg.CachePath)
	}
	if cfg.CacheMaxSizeMB != testCacheMaxSizeMB {
		t.Errorf("CacheMaxSizeMB = %d，期望 %d（Options 覆盖，非 CACHE_MAX_SIZE=4096）",
			cfg.CacheMaxSizeMB, testCacheMaxSizeMB)
	}
	if cfg.AuthEnabled {
		t.Error("AuthEnabled = true，被 AUTH_ENABLED 污染了；内置必须固定 false")
	}
	if len(cfg.DefaultChannels) != 0 {
		t.Errorf("DefaultChannels = %v，期望空（内置只用插件，不打 t.me）", cfg.DefaultChannels)
	}
	if cfg.OutboundMaxConcurrency != defaultOutboundMaxConcurrency {
		t.Errorf("OutboundMaxConcurrency = %d，期望 %d", cfg.OutboundMaxConcurrency, defaultOutboundMaxConcurrency)
	}
	if cfg.AsyncMaxBackgroundWorkers != defaultAsyncBackgroundWorkers {
		t.Errorf("AsyncMaxBackgroundWorkers = %d，期望 %d", cfg.AsyncMaxBackgroundWorkers, defaultAsyncBackgroundWorkers)
	}
	if cfg.ProxyURL != "" || cfg.HTTPProxyURL != "" || cfg.HTTPSProxyURL != "" {
		t.Errorf("代理被环境变量污染: ProxyURL=%q HTTP=%q HTTPS=%q",
			cfg.ProxyURL, cfg.HTTPProxyURL, cfg.HTTPSProxyURL)
	}
	if got := strings.Join(cfg.EnabledPlugins, ","); got != strings.Join(DefaultPlugins, ",") {
		t.Errorf("EnabledPlugins = %v，期望白名单 %v（不应被 ENABLED_PLUGINS=diduan,gying 污染）",
			cfg.EnabledPlugins, DefaultPlugins)
	}
}

// pansou 的 config.Init() 会 debug.SetGCPercent(50)，那是进程级副作用；
// bridge 必须把它还原成宿主原来的值。
func TestGCPercentRestored(t *testing.T) {
	current := debug.SetGCPercent(-1)
	debug.SetGCPercent(current)
	if current != testGCBefore {
		t.Errorf("Init 之后的 GC 阈值 = %d，宿主原来是 %d", current, testGCBefore)
	}
}

func TestHealth(t *testing.T) {
	info := Health()
	if !info.Initialized {
		t.Fatal("Health.Initialized = false")
	}
	if info.CacheMaxSizeMB != testCacheMaxSizeMB {
		t.Errorf("CacheMaxSizeMB = %d，期望 %d", info.CacheMaxSizeMB, testCacheMaxSizeMB)
	}
	if info.AuthEnabled {
		t.Error("Health.AuthEnabled = true，内置必须 false")
	}
	if info.OutboundMaxConcurrency != defaultOutboundMaxConcurrency {
		t.Errorf("OutboundMaxConcurrency = %d，期望 %d", info.OutboundMaxConcurrency, defaultOutboundMaxConcurrency)
	}
	if len(info.Channels) != 0 {
		t.Errorf("Channels = %v，期望空", info.Channels)
	}
	if len(info.Missing) != 0 {
		t.Errorf("Missing = %v，白名单应全部编进二进制了", info.Missing)
	}
	if info.ImportedCount < len(DefaultPlugins) {
		t.Errorf("ImportedCount = %d，至少应有 %d 个插件被导入", info.ImportedCount, len(DefaultPlugins))
	}
	// 可启用集合是"编译全集"，DefaultPlugins 就是它；73 个是这一版的档位。
	if len(info.AvailablePlugins) != 73 {
		t.Errorf("AvailablePlugins 数 = %d，期望 73（上游 main.go 全量 − diduan/gying）",
			len(info.AvailablePlugins))
	}
	if info.ImportedCount != len(info.AvailablePlugins) {
		t.Errorf("ImportedCount = %d，应等于 AvailablePlugins 的长度 %d",
			info.ImportedCount, len(info.AvailablePlugins))
	}
	// 这份 Init 没配白名单（Options{}），所以 Whitelist 必须原样为空 =
	// "没指定/全部可启用"，而不是兜底后的 73 个名字。
	if len(info.Whitelist) != 0 {
		t.Errorf("Whitelist = %v，配置没写白名单时应为空（空 = 全部可启用）", info.Whitelist)
	}
	if info.AsyncResponseTimeout != defaultAsyncResponseTimeout {
		t.Errorf("AsyncResponseTimeout = %v，期望内置默认 %v", info.AsyncResponseTimeout, defaultAsyncResponseTimeout)
	}
	want := append([]string(nil), DefaultPlugins...)
	got := append([]string(nil), info.Plugins...)
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, ",") != strings.Join(got, ",") {
		t.Errorf("生效插件 = %v，期望白名单 %v", info.Plugins, DefaultPlugins)
	}
	if len(info.Plugins) != 73 {
		t.Errorf("插件数 = %d，这一版的白名单档位是 73 个", len(info.Plugins))
	}
	if info.Appdata != testAppdata {
		t.Errorf("Appdata = %s，期望 %s", info.Appdata, testAppdata)
	}
}

func TestSearchRejectsEmptyKeyword(t *testing.T) {
	if _, err := Search(nil, "   ", Query{}); !errors.Is(err, ErrEmptyKeyword) {
		t.Fatalf("空关键词应返回 ErrEmptyKeyword，实际 %v", err)
	}
}

func TestCheckRejectsIncompleteItem(t *testing.T) {
	if _, err := Check(nil, []CheckItem{{DiskType: "quark"}}); err == nil {
		t.Fatal("缺少 url 的校验项应报错")
	}
	if results, err := Check(nil, nil); err != nil || results != nil {
		t.Fatalf("空校验项应返回 (nil, nil)，实际 (%v, %v)", results, err)
	}
}
