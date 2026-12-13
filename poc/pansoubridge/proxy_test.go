package pansoubridge

import (
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"

	pansouutil "pansou/util"
)

// 本文件守"代理不被环境变量劫持"这一条。起因是评审发现的一个真漏洞：
//   - util/http_util.go 在"没配 ProxyURL"时把选择器接到 http.ProxyFromEnvironment；
//   - 那个函数读**进程环境变量**（且按 env 缓存），所以把 config 里的
//     ProxyURL/HTTPProxyURL/HTTPSProxyURL/NoProxy 清空并不能阻止插件走宿主代理；
//   - 于是 `qas pansou health` 里"代理 直连"和上游日志"代理=标准环境变量"同时出现。
// 修法见 proxy.go（显式 selector + config.EnvProxyDisabled 的 vendor patch 8/8）。

const (
	// proxyChildEnvVar 标记"这是被测子进程"：显式代理需要第二次 Init，而 pansou 的
	// 全局状态一个进程只能初始化一次，只能换个进程跑。
	proxyChildEnvVar  = "QAS_PANSOUBRIDGE_PROXY_CHILD"
	proxyChildURLVar  = "QAS_PANSOUBRIDGE_PROXY_URL"
	proxyProbeTarget  = "https://probe.example.com/"
	proxyChildOKMark  = "PROXY-CHILD-OK"
	proxyHostileProxy = "http://127.0.0.1:9"
)

// pluginInitTimeProxySelector 是 TestMain 在 Init **之前**按插件包 init() 的写法取到的
// 快照：50 多个插件就是这么干的（`&http.Transport{Proxy: util.ProxyFuncForTransport()}`），
// 因此它先于 config.Init 被求值。它必须在请求时仍解析成"直连"（vendor patch 8/8 的
// 延迟解析）——否则 quarktv/huban 这类插件的 Transport 会永远认环境变量代理。
var pluginInitTimeProxySelector func(*http.Request) (*url.URL, error)

func TestProxySelectorCreatedBeforeInitStaysDirect(t *testing.T) {
	if pluginInitTimeProxySelector == nil {
		t.Fatal("TestMain 没在 Init 之前取 selector 快照")
	}
	probe, err := http.NewRequest(http.MethodGet, proxyProbeTarget, nil)
	if err != nil {
		t.Fatalf("构造探针请求失败: %v", err)
	}
	proxy, err := pluginInitTimeProxySelector(probe)
	if err != nil {
		t.Fatalf("selector 返回错误: %v", err)
	}
	if proxy != nil {
		t.Fatalf("插件在 Init 之前取到的 selector 解析出了代理 %s；"+
			"环境里的 HTTP_PROXY/HTTPS_PROXY 必须对内嵌 pansou 无效", proxy)
	}
}

// 即使环境里塞满 HTTP_PROXY/HTTPS_PROXY/NO_PROXY/ALL_PROXY，且这些变量是在 Init
// **之后**才设的（证明选择器在调用时不看环境，而不是"初始化那一刻恰好没读到"），
// 三条路径都必须直连：DefaultTransport、pansou 的共享 client、插件用的 selector。
func TestProxyIgnoresEnvironment(t *testing.T) {
	t.Setenv("HTTP_PROXY", proxyHostileProxy)
	t.Setenv("HTTPS_PROXY", proxyHostileProxy)
	t.Setenv("ALL_PROXY", proxyHostileProxy)
	t.Setenv("NO_PROXY", "")
	t.Setenv("PROXY", proxyHostileProxy)

	probe, err := http.NewRequest(http.MethodGet, proxyProbeTarget, nil)
	if err != nil {
		t.Fatalf("构造探针请求失败: %v", err)
	}

	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Fatalf("http.DefaultTransport 类型异常: %T", http.DefaultTransport)
	}
	if transport.Proxy == nil {
		t.Fatal("DefaultTransport.Proxy 为 nil（Go 的直连语义）：bridge 应该装上显式 selector")
	}
	proxy, err := transport.Proxy(probe)
	if err != nil {
		t.Fatalf("DefaultTransport.Proxy 返回错误: %v", err)
	}
	if proxy != nil {
		t.Fatalf("环境里有 HTTP_PROXY=%s，DefaultTransport 仍解析出代理 %s；"+
			"内置模式必须直连", proxyHostileProxy, proxy)
	}

	client := pansouutil.GetHTTPClient()
	if client == nil {
		t.Fatal("pansou 共享 client 未初始化")
	}
	clientTransport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("共享 client 的 Transport 类型异常: %T", client.Transport)
	}
	if proxy, err := clientTransport.Proxy(probe); err != nil || proxy != nil {
		t.Fatalf("共享 client 仍解析出代理 (proxy=%v, err=%v)", proxy, err)
	}

	// 第 50 多个插件走的路径：util.ProxyFuncForTransport()（vendor patch 8/8 的开关）。
	if proxy, err := pansouutil.ProxyFuncForTransport()(probe); err != nil || proxy != nil {
		t.Fatalf("插件 selector 仍解析出代理 (proxy=%v, err=%v)", proxy, err)
	}
}

// Health 的代理行必须如实反映实际生效的 selector，而不是复述 Options。
func TestHealthProxyReportsDirect(t *testing.T) {
	info := Health()
	if info.ProxyURL != "" {
		t.Errorf("ProxyURL = %q，期望空（直连）", info.ProxyURL)
	}
	if info.ProxySource != ProxySourceDirect {
		t.Errorf("ProxySource = %q，期望 %q", info.ProxySource, ProxySourceDirect)
	}
}

// proxySelectorFor 的边界：空 = 直连、合法 URL 原样返回、socks5h 归一化、
// 非法地址在 Init 阶段就报错（不是等到第一次请求）。
func TestProxySelectorFor(t *testing.T) {
	direct, err := proxySelectorFor("")
	if err != nil {
		t.Fatalf("空代理不该报错: %v", err)
	}
	if proxy, err := direct(nil); proxy != nil || err != nil {
		t.Fatalf("空代理应恒返回 (nil, nil)，实际 (%v, %v)", proxy, err)
	}

	for _, raw := range []string{"http://127.0.0.1:3128", "https://proxy.example.com:8443"} {
		selector, err := proxySelectorFor(raw)
		if err != nil {
			t.Fatalf("%s 不该报错: %v", raw, err)
		}
		proxy, err := selector(nil)
		if err != nil || proxy == nil {
			t.Fatalf("%s 应解析出代理，实际 (%v, %v)", raw, proxy, err)
		}
		if proxy.String() != raw {
			t.Errorf("%s 被改写成了 %s", raw, proxy)
		}
	}

	selector, err := proxySelectorFor("socks5h://127.0.0.1:7897")
	if err != nil {
		t.Fatalf("socks5h 不该报错: %v", err)
	}
	proxy, err := selector(nil)
	if err != nil || proxy == nil || proxy.Scheme != "socks5" || proxy.Host != "127.0.0.1:7897" {
		t.Fatalf("socks5h 应归一化为 socks5://127.0.0.1:7897，实际 (%v, %v)", proxy, err)
	}

	for _, raw := range []string{"ftp://127.0.0.1:7897", "127.0.0.1:7897", "://bad", "http://"} {
		if _, err := proxySelectorFor(raw); err == nil {
			t.Errorf("%q 应该报错（非法代理地址要到 Init 阶段就暴露）", raw)
		}
	}
}

// 显式代理：必须赢过环境变量，而且 Health 要标成 options。
//
// 需要第二个 Init，而 pansou 在一个进程里只能初始化一次，所以用子进程跑
// （子进程同样会进 TestMain，那边看到 proxyChildEnvVar 就直接 m.Run）。
func TestProxyOptionsWinsOverEnvironment(t *testing.T) {
	if os.Getenv(proxyChildEnvVar) != "1" {
		runProxyChild(t)
		return
	}
	runProxyChildAssertions(t)
}

func runProxyChild(t *testing.T) {
	t.Helper()

	appdata, err := os.MkdirTemp("", "qas-pansoubridge-proxy-child-*")
	if err != nil {
		t.Fatalf("创建子进程 appdata 失败: %v", err)
	}
	defer os.RemoveAll(appdata)

	command := exec.Command(os.Args[0], "-test.run=^TestProxyOptionsWinsOverEnvironment$", "-test.v")
	command.Env = childProxyEnv(map[string]string{
		proxyChildEnvVar:                 "1",
		proxyChildURLVar:                 "http://127.0.0.1:3128",
		"QAS_PANSOUBRIDGE_CHILD_APPDATA": appdata,
		// 敌对环境变量：显式代理必须赢过它们，NO_PROXY 命中探针主机也不行。
		"HTTP_PROXY":  proxyHostileProxy,
		"HTTPS_PROXY": proxyHostileProxy,
		"ALL_PROXY":   proxyHostileProxy,
		"NO_PROXY":    "probe.example.com,proxy-probe.invalid",
	})
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("子进程失败: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), proxyChildOKMark) {
		t.Fatalf("子进程没打印成功标记，输出：\n%s", output)
	}
}

// childProxyEnv 去掉继承来的代理类环境变量再追加受控值：execve 对重复键的处理
// 依 libc 实现而定（glibc 取第一个），直接 append 会拿到父进程那份值。
func childProxyEnv(extra map[string]string) []string {
	blocked := map[string]bool{
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true,
		"NO_PROXY": true, "PROXY": true,
	}
	env := make([]string, 0, len(os.Environ())+len(extra))
	for _, entry := range os.Environ() {
		key, _, found := strings.Cut(entry, "=")
		if found && blocked[strings.ToUpper(key)] {
			continue
		}
		env = append(env, entry)
	}
	for key, value := range extra {
		env = append(env, key+"="+value)
	}
	return env
}

func runProxyChildAssertions(t *testing.T) {
	t.Helper()

	want, err := url.Parse(os.Getenv(proxyChildURLVar))
	if err != nil || want == nil {
		t.Fatalf("读取子进程期望代理失败: %v", err)
	}
	appdata := os.Getenv("QAS_PANSOUBRIDGE_CHILD_APPDATA")
	if appdata == "" {
		t.Fatal("子进程缺少 appdata")
	}
	if err := Init(appdata, Options{ProxyURL: want.String()}); err != nil {
		t.Fatalf("子进程 Init 失败: %v", err)
	}

	probe, err := http.NewRequest(http.MethodGet, proxyProbeTarget, nil)
	if err != nil {
		t.Fatalf("构造探针请求失败: %v", err)
	}

	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Fatalf("http.DefaultTransport 类型异常: %T", http.DefaultTransport)
	}
	proxy, err := transport.Proxy(probe)
	if err != nil {
		t.Fatalf("DefaultTransport.Proxy 返回错误: %v", err)
	}
	if proxy == nil || proxy.String() != want.String() {
		t.Fatalf("显式代理没生效：期望 %s，实际 %v（环境里 HTTP_PROXY=%s 不该赢）",
			want, proxy, os.Getenv("HTTP_PROXY"))
	}

	if proxy, err := pansouutil.ProxyFuncForTransport()(probe); err != nil || proxy == nil || proxy.String() != want.String() {
		t.Fatalf("插件 selector 没走显式代理：实际 (%v, %v)，期望 %s", proxy, err, want)
	}

	info := Health()
	if info.ProxySource != ProxySourceOptions {
		t.Fatalf("Health.ProxySource = %q，期望 %q", info.ProxySource, ProxySourceOptions)
	}
	if !strings.Contains(info.ProxyURL, want.Host) {
		t.Fatalf("Health.ProxyURL = %q，应包含 %q", info.ProxyURL, want.Host)
	}

	// 非法代理必须在 Init 阶段报错（这里已经 Init 过了，只能验证 selector 层）。
	if _, err := proxySelectorFor("ftp://127.0.0.1:7897"); err == nil {
		t.Fatal("非法代理协议应报错")
	}

	t.Log(proxyChildOKMark)
}
