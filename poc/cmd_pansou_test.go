package main

// `qas pansou health` 的排版单测：这里不 Init 真的 pansou（那是进程级单例，
// 缓存目录也不该在单测里建），只喂 HealthInfo 给排版函数。
//
// 守的是一条产品语义：健康检查必须同时说清"可启用 / 本次生效 / 未编译"三个数。
// 只报"生效 N 个"分不清"这台机器上没有这个源"和"用户把它关了"——21 个插件之后
// 这两件事的概率都变高了。

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"qas-poc/pansoubridge"
)

func healthFixture(whitelist, active, missing []string) pansoubridge.HealthInfo {
	available := append([]string(nil), pansoubridge.DefaultPlugins...)
	return pansoubridge.HealthInfo{
		Initialized:               true,
		Appdata:                   "/vol1/@appdata/qas",
		CachePath:                 "/vol1/@appdata/qas/pansou-cache",
		CacheMaxSizeMB:            64,
		Whitelist:                 whitelist,
		Plugins:                   active,
		Missing:                   missing,
		AvailablePlugins:          available,
		ImportedCount:             len(available),
		OutboundMaxConcurrency:    8,
		AsyncMaxBackgroundWorkers: 8,
		AsyncMaxBackgroundTasks:   32,
		AsyncResponseTimeout:      8 * time.Second,
		PluginBatchTimeout:        20 * time.Second,
		PluginTimeout:             10 * time.Second,
		ProxySource:               pansoubridge.ProxySourceDirect,
	}
}

func TestPrintPansouHealthShowsAvailableAndActive(t *testing.T) {
	info := healthFixture(nil, append([]string(nil), pansoubridge.DefaultPlugins...), nil)
	var out bytes.Buffer
	printPansouHealth(&out, info)
	text := out.String()

	if len(pansoubridge.DefaultPlugins) != 21 {
		t.Fatalf("DefaultPlugins = %d 个，期望 21", len(pansoubridge.DefaultPlugins))
	}
	for _, want := range []string{
		"可启用 21 个 / 本次生效 21 个 / 未编译 0 个",
		"可启用      " + strings.Join(pansoubridge.DefaultPlugins, "  "),
		"生效        " + strings.Join(pansoubridge.DefaultPlugins, "  "),
		"白名单      空（= 全部可启用）",
		"缺失        无",
		"异步窗口    8s",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("health 输出缺少 %q：\n%s", want, text)
		}
	}
}

func TestPrintPansouHealthShowsPartialWhitelist(t *testing.T) {
	info := healthFixture(
		[]string{"quark4k", "melost", "didiuan"},
		[]string{"melost", "quark4k"},
		[]string{"didiuan"},
	)
	var out bytes.Buffer
	printPansouHealth(&out, info)
	text := out.String()

	for _, want := range []string{
		"可启用 21 个 / 本次生效 2 个 / 未编译 1 个",
		"白名单      quark4k  melost  didiuan",
		"生效        melost  quark4k",
		"缺失        didiuan（白名单里有，但这次编译没导入）",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("health 输出缺少 %q：\n%s", want, text)
		}
	}
}

// 一个插件都没导入（有人手滑清空了 plugins.go）时不能只印一行空名单。
func TestPrintPansouHealthHandlesEmptyAvailable(t *testing.T) {
	var out bytes.Buffer
	printPansouHealth(&out, pansoubridge.HealthInfo{})
	text := out.String()
	if !strings.Contains(text, "可启用 0 个 / 本次生效 0 个 / 未编译 0 个") {
		t.Fatalf("空集合的输出：\n%s", text)
	}
	if !strings.Contains(text, "检查 plugins.go 的导入集合") {
		t.Fatalf("空集合应给出可执行的排查提示：\n%s", text)
	}
}
