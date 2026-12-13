package pansoubridge

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	pansouutil "pansou/util"
)

// 代理是内置模式里最容易"看起来配了、其实没生效"的一处，所以单独成文件：
//
//   - 上游在"没配 ProxyURL"时，把 DefaultTransport / 共享 client / 插件 Transport 的
//     选择器统统接到 http.ProxyFromEnvironment 上（util/http_util.go 的
//     BuildProxyFunc / ProxyFuncForTransport）。
//   - http.ProxyFromEnvironment 读的是**进程环境变量**（HTTP_PROXY/HTTPS_PROXY/
//     NO_PROXY/ALL_PROXY，且按 env 缓存一次）。所以要"关掉代理"只有两种办法：
//     (a) 让 util 的选择器知道"未配置 = 直连"——vendor patch 8/8 的
//     config.EnvProxyDisabled；(b) 在 Init 之后把已经装上去的 selector 逐个换掉。
//   - 两者都需要：插件在**请求时**才构造自己的 Transport（50 多个插件这么写），
//     (b) 管不到它们；(b) 则负责 DefaultTransport 与共享 client 这两个已经建好的对象，
//     并且让 Health 能读到"真的生效了什么"，而不是复述 Options。

// HealthInfo.ProxySource 的取值。direct 与 options 是正常状态；env 说明环境变量
// 又回来了（不该出现，出现就说明补丁 8/8 或重钉 selector 失效了）。
const (
	ProxySourceDirect  = "direct"
	ProxySourceOptions = "options"
	ProxySourceEnv     = "env"
	ProxySourceUnknown = "unknown"
)

// proxySelectorFor 把 Options.ProxyURL 编译成最终出口代理选择器。
//
//	空值  → 恒返回 nil 的选择器（直连），**不看任何环境变量**；
//	非空  → 解析该 URL 并原样返回（socks5h 归一化成 socks5）；非法地址立即报错。
func proxySelectorFor(rawProxyURL string) (func(*http.Request) (*url.URL, error), error) {
	direct := func(*http.Request) (*url.URL, error) { return nil, nil }

	trimmed := strings.TrimSpace(rawProxyURL)
	if trimmed == "" {
		return direct, nil
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("pansoubridge: 代理地址解析失败: %w", err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("pansoubridge: 代理地址必须包含协议和主机: %q", trimmed)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	case "socks5", "socks5h":
		// http.Transport 只认 socks5；socks5h 与它同为"本地解析域名"，归一化即可。
		clone := *parsed
		clone.Scheme = "socks5"
		parsed = &clone
	default:
		return nil, fmt.Errorf("pansoubridge: 不支持的代理协议 %q（只支持 http/https/socks5/socks5h）",
			parsed.Scheme)
	}
	proxy := parsed
	return func(*http.Request) (*url.URL, error) { return proxy, nil }, nil
}

// applyProxySelector 把选择器钉到内置 pansou 会用到的、**已经构造好**的 client 上。
//
// 覆盖面（与 vendor patch 8/8 的分工）：
//   - http.DefaultTransport：插件框架的客户端（`&http.Client{Timeout: ...}`，Transport
//     为 nil）与所有自建 `&http.Client{}` 都落在它上面 → 这里钉死；
//   - pansou 的共享 client（util.GetHTTPClient，check_service 与 searchTG 在用）：
//     InitHTTPClient 给它单独建了一个 Transport，和 DefaultTransport 不是同一个对象
//     → 也要钉；
//   - 50 多个插件自己 new 的 `&http.Transport{Proxy: util.ProxyFuncForTransport()}`
//     → 那些对象在请求时才创建，改不到；由 config.EnvProxyDisabled 在
//     util.proxyFuncForHost 里统一接管（vendor patch 8/8）。
//
// 类型不对时直接报错而不是静默放过：这类改动的失败模式是"代理悄悄换了一条路"，
// 静默比失败更难查。
func applyProxySelector(selector func(*http.Request) (*url.URL, error)) error {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || transport == nil {
		return fmt.Errorf("pansoubridge: http.DefaultTransport 不是 *http.Transport（%T），无法钉死代理",
			http.DefaultTransport)
	}
	transport.Proxy = selector

	client := pansouutil.GetHTTPClient()
	if client == nil {
		return fmt.Errorf("pansoubridge: pansou 共享 client 未初始化，无法钉死代理")
	}
	switch typed := client.Transport.(type) {
	case nil:
		// Transport 为 nil 等价于使用 DefaultTransport，上面已经钉过。
	case *http.Transport:
		typed.Proxy = selector
	default:
		return fmt.Errorf("pansoubridge: pansou 共享 client 的 Transport 类型是 %T，无法钉死代理", typed)
	}
	return nil
}

// effectiveProxy 读**实际生效**的选择器（而不是复述 Options），供 Health 使用。
//
// probe 用一个 https 目标即可：本包装的选择器不区分目标（直连返回 nil、显式代理
// 恒定返回同一个 URL）。返回：已打码的代理地址（空 = 直连）与来源标签。
func effectiveProxy(explicitProxyURL string) (string, string) {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || transport == nil || transport.Proxy == nil {
		// Proxy 为 nil = Go 的"永远直连"语义。
		return "", ProxySourceDirect
	}
	probe, err := http.NewRequest(http.MethodGet, "https://proxy-probe.invalid/", nil)
	if err != nil {
		return "", ProxySourceUnknown
	}
	proxy, err := transport.Proxy(probe)
	if err != nil {
		return "", ProxySourceUnknown
	}
	if proxy == nil {
		return "", ProxySourceDirect
	}
	masked := pansouutil.MaskProxyURL(proxy.String())
	if strings.TrimSpace(explicitProxyURL) != "" {
		return masked, ProxySourceOptions
	}
	// 没让宿主配代理，却解析出非空代理 → 只可能是环境变量回来了，必须显式标出来。
	return masked, ProxySourceEnv
}
