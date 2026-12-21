package pansoubridge

// 本文件守"插件集合"这一层：导入集合与 DefaultPlugins 一一对应、可启用集合
// （HealthInfo.AvailablePlugins）与生效集合（Plugins）是两件事、白名单原样回显。
//
// 为什么部分白名单要跑子进程：pansou 是进程级单例，bridge 的 Init 只能生效一次
// （bridge_test.go 的 TestMain 已经用默认白名单 Init 过了）。换白名单 = 换进程，
// 和 proxy_test.go 的做法一致。

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	// pluginsChildEnvVar 标记"这是被测子进程"：TestMain 看到它就直接 m.Run，
	// 不设污染环境变量、不做收尾检查。
	pluginsChildEnvVar     = "QAS_PANSOUBRIDGE_PLUGINS_CHILD"
	pluginsChildAppdataVar = "QAS_PANSOUBRIDGE_PLUGINS_APPDATA"
	pluginsChildWLVar      = "QAS_PANSOUBRIDGE_PLUGINS_WHITELIST"
	// pluginsChildMark 后面跟一行 JSON（HealthInfo）：Init 自己的日志会混进 stdout，
	// 用标记行把要读的数据摘出来。
	pluginsChildMark = "PLUGINS-CHILD-JSON:"
	// pluginsWantCount 是这一版的插件档位：上游 main.go 全量减去 diduan / gying。
	pluginsWantCount = 73
	// partialWhitelist 故意混进一个没编进二进制的名字：Missing 必须报出来，
	// 而且不能拖累另外两个生效。
	partialWhitelistRaw = "quark4k,melost,no-such-source"
)

// 导入集合（= 编译进二进制的全集）与 DefaultPlugins 必须一一对应：
// 两边都用同一个字母序，少一个就会在 HealthInfo.Missing 里冒出来。
func TestDefaultPluginsMatchCompiled(t *testing.T) {
	info := Health()
	if !info.Initialized {
		t.Fatal("Health.Initialized = false（TestMain 应该已经 Init 过）")
	}
	compiled := append([]string(nil), info.AvailablePlugins...)
	want := append([]string(nil), DefaultPlugins...)

	if len(compiled) != pluginsWantCount {
		t.Fatalf("可启用插件数 = %d，期望 %d：%v", len(compiled), pluginsWantCount, compiled)
	}
	if len(want) != pluginsWantCount {
		t.Fatalf("DefaultPlugins 数 = %d，期望 %d：%v", len(want), pluginsWantCount, want)
	}
	// 导入顺序 = 字母序 = DefaultPlugins 顺序，三者别漂。
	if !sort.StringsAreSorted(compiled) {
		t.Errorf("可启用集合没排序：%v", compiled)
	}
	if !sort.StringsAreSorted(want) {
		t.Errorf("DefaultPlugins 没按导入顺序（字母序）排列：%v", want)
	}
	if strings.Join(compiled, ",") != strings.Join(want, ",") {
		t.Errorf("导入集合与 DefaultPlugins 不是一一对应：\n  可启用 = %v\n  默认   = %v", compiled, want)
	}
	// 名单里不能有重复：重复会让"可启用 N 个"虚高，也会让白名单去重前后不一致。
	seen := map[string]bool{}
	for _, name := range compiled {
		if seen[name] {
			t.Errorf("可启用集合里有重复项 %q", name)
		}
		seen[name] = true
	}
}

// 内置默认（Options 零值）必须给出 8 秒异步窗口：73 个插件共用 8 路出口时，
// 上游默认的 4 秒收不齐主力源；这个数还要与 defaultSources() 里的默认值一致。
func TestAsyncResponseTimeoutDefaults(t *testing.T) {
	if got := (Options{}).normalized().AsyncResponseTimeout; got != 8*time.Second {
		t.Errorf("Options 零值的异步窗口 = %v，期望 8s", got)
	}
	// 显式配置要保留，不被默认值盖掉。
	if got := (Options{AsyncResponseTimeout: 3 * time.Second}).normalized().AsyncResponseTimeout; got != 3*time.Second {
		t.Errorf("显式异步窗口 = %v，期望 3s", got)
	}
	// 有默认白名单时 Options.Plugins 被兜成 DefaultPlugins，但 HealthInfo.Whitelist
	// 必须仍是"配置原样"（空）——两者语义不同，见 HealthInfo 的说明。
	if got := (Options{}).normalized(); len(got.Plugins) != pluginsWantCount {
		t.Errorf("Options 零值的白名单 = %d 个，期望 %d（空 = 全部可启用）", len(got.Plugins), pluginsWantCount)
	}
}

// 部分白名单：Plugins 是交集、AvailablePlugins 仍是 73、Whitelist 原样、Missing 正确。
func TestPartialWhitelistIsIntersection(t *testing.T) {
	if os.Getenv(pluginsChildEnvVar) == "1" {
		runPartialWhitelistChild(t)
		return
	}
	runPartialWhitelistParent(t)
}

func runPartialWhitelistChild(t *testing.T) {
	t.Helper()
	appdata := os.Getenv(pluginsChildAppdataVar)
	if appdata == "" {
		t.Fatal("子进程缺少 appdata")
	}
	whitelist := splitNames(os.Getenv(pluginsChildWLVar))
	if err := Init(appdata, Options{Plugins: whitelist, CacheMaxSizeMB: 16}); err != nil {
		t.Fatalf("子进程 Init(%v) 失败: %v", whitelist, err)
	}
	payload, err := json.Marshal(Health())
	if err != nil {
		t.Fatalf("序列化 Health 失败: %v", err)
	}
	// Init 会往 stdout 打自己的日志，所以用标记行承载机器可读的数据。
	fmt.Printf("\n%s%s\n", pluginsChildMark, payload)
}

func runPartialWhitelistParent(t *testing.T) {
	t.Helper()
	appdata, err := os.MkdirTemp("", "qas-pansoubridge-plugins-child-*")
	if err != nil {
		t.Fatalf("创建子进程 appdata 失败: %v", err)
	}
	defer os.RemoveAll(appdata)

	command := exec.Command(os.Args[0], "-test.run=^TestPartialWhitelistIsIntersection$", "-test.v")
	command.Env = childEnv(map[string]string{
		pluginsChildEnvVar:     "1",
		pluginsChildAppdataVar: appdata,
		pluginsChildWLVar:      partialWhitelistRaw,
	})
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("子进程失败: %v\n%s", err, output)
	}
	info, ok := parseChildHealth(string(output))
	if !ok {
		t.Fatalf("子进程没打印健康检查 JSON，输出：\n%s", output)
	}

	if len(info.AvailablePlugins) != pluginsWantCount {
		t.Errorf("部分白名单时 AvailablePlugins = %d 个，期望仍是全集 %d 个",
			len(info.AvailablePlugins), pluginsWantCount)
	}
	if got := strings.Join(info.Plugins, ","); got != "melost,quark4k" {
		t.Errorf("Plugins = %v，期望白名单与可启用集合的交集 {melost,quark4k}（排序）", info.Plugins)
	}
	// Whitelist 是配置原样：名字写错、顺序、都要照抄回来。
	if got := strings.Join(info.Whitelist, ","); got != partialWhitelistRaw {
		t.Errorf("Whitelist = %v，期望原样回显 %q", info.Whitelist, partialWhitelistRaw)
	}
	if got := strings.Join(info.Missing, ","); got != "no-such-source" {
		t.Errorf("Missing = %v，期望只报没编进二进制的 no-such-source", info.Missing)
	}
	if info.ImportedCount != pluginsWantCount {
		t.Errorf("ImportedCount = %d，期望 %d（与白名单无关）", info.ImportedCount, pluginsWantCount)
	}
}

func parseChildHealth(output string) (HealthInfo, bool) {
	var info HealthInfo
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		index := strings.Index(line, pluginsChildMark)
		if index < 0 {
			continue
		}
		if err := json.Unmarshal([]byte(line[index+len(pluginsChildMark):]), &info); err != nil {
			return HealthInfo{}, false
		}
		return info, true
	}
	return HealthInfo{}, false
}

// childEnv 去掉继承来的代理类环境变量再追加受控值（与 proxy_test.go 同因：
// execve 对重复键的处理依 libc 实现而定）。
func childEnv(extra map[string]string) []string {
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

func splitNames(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if name := strings.TrimSpace(part); name != "" {
			out = append(out, name)
		}
	}
	return out
}
