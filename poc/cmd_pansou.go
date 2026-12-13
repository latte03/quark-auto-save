package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"qas-poc/pansoubridge"
)

// cmdPansou 是内置 pansou（进程内 bridge）的诊断入口。
//
//	qas pansou health [-appdata DIR] ...        初始化一次，打印插件/缓存/并发/认证
//	qas pansou search -kw 关键词 [-deep] ...    真跑一次搜索，人类可读输出前 N 条
//
// 只做诊断与冒烟：给任务面板/盘搜页用的 /api/search 在 M4 接同一套 bridge 调用。
func cmdPansou(args []string) {
	if len(args) == 0 {
		pansouUsage()
		os.Exit(2)
	}
	switch args[0] {
	case "health":
		cmdPansouHealth(args[1:])
	case "search":
		cmdPansouSearch(args[1:])
	case "-h", "--help", "help":
		pansouUsage()
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 pansou %q\n\n", args[0])
		pansouUsage()
		os.Exit(2)
	}
}

func pansouUsage() {
	fmt.Print(`内置 pansou（third_party/pansou + pansoubridge）诊断命令

子命令:
  health   初始化一次并打印插件数/白名单/缓存目录/出口并发/认证状态
  search   跑一次搜索（走进程内 bridge，不经过 HTTP）

公共参数:
  -appdata DIR   数据目录（默认 QAS_APPDATA / TRIM_PKGVAR / 用户缓存目录/qas-pansou）；
                 缓存落在 <appdata>/pansou-cache
  -plugins LIST  插件白名单，逗号分隔（默认内置 8 个夸克相关插件）
  -conc N        出口并发总闸（默认 8）
  -cache-mb N    两级磁盘缓存上限，单位 MB（默认 64）
  -proxy URL     出口代理（默认直连，不继承环境里的 HTTP(S)_PROXY）
  -async D       插件异步窗口（默认 4s；超过就返回"处理中"并后台补缓存）
  -batch D       插件批任务软截止（默认由 pansou 自行推导）
  -plugin-timeout D  单插件处理超时（pansou 默认 10s；冷启动想拿全结果就抬到 15~20s）

search 参数:
  -kw 关键词     必填
  -deep          深度：强制刷新（绕过缓存）+ 不截断结果 + 展开 merged_by_type
  -limit N       普通模式最多显示多少条（默认 10）
  -cloud LIST    只要这些网盘类型，逗号分隔（如 quark）
  -timeout D     调用方最多等多久（默认 60s；pansou 自己的批次超时会继续在后台收尾）

示例:
  go run . pansou health
  go run . pansou search -kw '沧元图'
  go run . pansou search -kw '沧元图' -deep -cloud quark
`)
}

// pansouOptions 把命令行参数折成 bridge 的 Options。
type pansouOptions struct {
	appdata   string
	plugins   string
	conc      int
	cacheMB   int
	proxy     string
	async     time.Duration
	batchTime time.Duration
	pluginTO  time.Duration
}

func (o *pansouOptions) bind(fs *flag.FlagSet) {
	fs.StringVar(&o.appdata, "appdata", "", "数据目录（缓存落在 <appdata>/pansou-cache）")
	fs.StringVar(&o.plugins, "plugins", "", "插件白名单，逗号分隔（默认内置 8 个）")
	fs.IntVar(&o.conc, "conc", 0, "出口并发总闸（默认 8）")
	fs.IntVar(&o.cacheMB, "cache-mb", 0, "缓存上限 MB（默认 64）")
	fs.StringVar(&o.proxy, "proxy", "", "出口代理 URL（默认直连）")
	fs.DurationVar(&o.async, "async", 0, "插件异步窗口（默认 4s）")
	fs.DurationVar(&o.batchTime, "batch", 0, "插件批任务软截止（默认由 pansou 推导）")
	fs.DurationVar(&o.pluginTO, "plugin-timeout", 0, "单插件处理超时（默认 pansou 的 10s）")
}

func (o *pansouOptions) options() pansoubridge.Options {
	return pansoubridge.Options{
		Plugins:                splitList(o.plugins),
		ProxyURL:               strings.TrimSpace(o.proxy),
		CacheMaxSizeMB:         o.cacheMB,
		OutboundMaxConcurrency: o.conc,
		AsyncResponseTimeout:   o.async,
		PluginBatchTimeout:     o.batchTime,
		PluginTimeout:          o.pluginTO,
	}
}

func (o *pansouOptions) appdataDir() string {
	if dir := strings.TrimSpace(o.appdata); dir != "" {
		return dir
	}
	for _, key := range []string{"QAS_APPDATA", "TRIM_PKGVAR"} {
		if dir := strings.TrimSpace(os.Getenv(key)); dir != "" {
			return dir
		}
	}
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "qas-pansou")
	}
	return filepath.Join(os.TempDir(), "qas-pansou")
}

func splitList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if name := strings.TrimSpace(part); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func cmdPansouHealth(args []string) {
	var opts pansouOptions
	fs := flag.NewFlagSet("pansou health", flag.ExitOnError)
	opts.bind(fs)
	fs.Parse(args)

	appdata := opts.appdataDir()
	if err := initPansouQuietly(appdata, opts.options()); err != nil {
		fatalf("初始化内置 pansou 失败: %v", err)
	}

	info := pansoubridge.Health()
	fmt.Println("内置 pansou 健康检查")
	fmt.Printf("  状态        %s\n", "已初始化")
	fmt.Printf("  appdata     %s\n", info.Appdata)
	fmt.Printf("  缓存目录    %s（上限 %d MB）\n", info.CachePath, info.CacheMaxSizeMB)
	fmt.Printf("  插件        %d 个生效 / 白名单 %d 个 / 二进制导入 %d 个\n",
		len(info.Plugins), len(info.Whitelist), info.ImportedCount)
	fmt.Printf("              %s\n", strings.Join(info.Plugins, "  "))
	if len(info.Missing) > 0 {
		fmt.Printf("  缺失        %s（白名单里有，但这次编译没导入）\n", strings.Join(info.Missing, "  "))
	} else {
		fmt.Printf("  缺失        无\n")
	}
	if len(info.Channels) == 0 {
		fmt.Printf("  TG 频道     无（内置模式只用插件，不打 t.me）\n")
	} else {
		fmt.Printf("  TG 频道     %s\n", strings.Join(info.Channels, "  "))
	}
	fmt.Printf("  出口并发    %d（后台工作池 %d / 任务上限 %d）\n",
		info.OutboundMaxConcurrency, info.AsyncMaxBackgroundWorkers, info.AsyncMaxBackgroundTasks)
	if info.AuthEnabled {
		fmt.Printf("  认证        开启 ← 异常：内置模式必须关闭\n")
	} else {
		fmt.Printf("  认证        关闭（不挂 pansou 自己的 HTTP/JWT 面）\n")
	}
	switch info.ProxySource {
	case pansoubridge.ProxySourceDirect:
		fmt.Printf("  代理        直连（显式，不看 HTTP_PROXY/HTTPS_PROXY/NO_PROXY/ALL_PROXY）\n")
	case pansoubridge.ProxySourceOptions:
		fmt.Printf("  代理        %s（-proxy 指定）\n", info.ProxyURL)
	case pansoubridge.ProxySourceEnv:
		fmt.Printf("  代理        %s ← 来源环境变量，异常：内置模式应显式直连\n", info.ProxyURL)
	default:
		fmt.Printf("  代理        %s（来源未知：读 selector 失败）\n", info.ProxyURL)
	}
	if info.AsyncResponseTimeout > 0 {
		fmt.Printf("  异步窗口    %s（超时返回“处理中”并后台补缓存）\n", info.AsyncResponseTimeout)
	}
	if info.PluginBatchTimeout > 0 {
		fmt.Printf("  批次截止    %s\n", info.PluginBatchTimeout)
	}
	if info.PluginTimeout > 0 {
		fmt.Printf("  单插件超时  %s\n", info.PluginTimeout)
	}
}

func cmdPansouSearch(args []string) {
	var opts pansouOptions
	fs := flag.NewFlagSet("pansou search", flag.ExitOnError)
	opts.bind(fs)
	keyword := fs.String("kw", "", "搜索关键词（必填）")
	deep := fs.Bool("deep", false, "深度：强制刷新 + 不截断 + 展开 merged_by_type")
	limit := fs.Int("limit", 10, "普通模式最多显示多少条")
	cloud := fs.String("cloud", "", "只要这些网盘类型，逗号分隔")
	timeout := fs.Duration("timeout", 60*time.Second, "调用方最多等多久")
	fs.Parse(args)

	if strings.TrimSpace(*keyword) == "" {
		fatalf("必须给 -kw（关键词）")
	}

	appdata := opts.appdataDir()
	if err := initPansouQuietly(appdata, opts.options()); err != nil {
		fatalf("初始化内置 pansou 失败: %v", err)
	}

	query := pansoubridge.Query{
		CloudTypes:   splitList(*cloud),
		ForceRefresh: *deep,
		Timeout:      *timeout,
	}
	start := time.Now()
	results, err := pansoubridge.Search(context.Background(), *keyword, query)
	if err != nil {
		fatalf("搜索失败: %v", err)
	}

	shown := results.Results
	if !*deep && *limit > 0 && len(shown) > *limit {
		shown = shown[:*limit]
	}
	fmt.Printf("搜索 %q · 用时 %s · 结果 %d 条 · 链接 %d 条\n",
		results.Keyword, time.Since(start).Round(time.Millisecond), results.Total, countLinks(results))
	if len(results.Results) != len(shown) {
		fmt.Printf("（只显示前 %d 条，加 -deep 看全部）\n", len(shown))
	}

	for i, item := range shown {
		fmt.Printf("\n%d. [%s] %s\n", i+1, item.Source, item.Title)
		if !item.Datetime.IsZero() {
			fmt.Printf("   %s", item.Datetime.Local().Format("2006-01-02 15:04"))
			if len(item.Tags) > 0 {
				fmt.Printf(" · %s", strings.Join(item.Tags, " "))
			}
			fmt.Println()
		} else if len(item.Tags) > 0 {
			fmt.Printf("   %s\n", strings.Join(item.Tags, " "))
		}
		if *deep {
			for _, link := range item.Links {
				if link.Password != "" {
					fmt.Printf("   %s  %s  密码 %s\n", link.Type, link.URL, link.Password)
				} else {
					fmt.Printf("   %s  %s\n", link.Type, link.URL)
				}
			}
			if len(item.Links) == 0 {
				fmt.Printf("   （这条结果没有可用的网盘链接）\n")
			}
		} else if len(item.Links) > 0 {
			fmt.Printf("   %s · %d 条链接\n", linkTypes(item), len(item.Links))
		}
	}

	if len(results.MergedByType) > 0 {
		fmt.Printf("\n按网盘类型汇总（merged_by_type）\n")
		for _, diskType := range sortedDiskTypes(results.MergedByType) {
			links := results.MergedByType[diskType]
			fmt.Printf("  %-8s %d 条\n", diskType, len(links))
			if !*deep {
				continue
			}
			for _, link := range links {
				if link.Password != "" {
					fmt.Printf("      %s  密码 %s  来源 %s\n", link.URL, link.Password, link.Source)
				} else {
					fmt.Printf("      %s  来源 %s\n", link.URL, link.Source)
				}
			}
		}
	}
	if len(results.Results) == 0 {
		fmt.Println("\n没有结果。可能原因：白名单插件全部被截止时间放弃（用 -deep 或调大 -timeout）、" +
			"关键词太窄，或者出口被墙。")
	}
}

func countLinks(results pansoubridge.Results) int {
	total := 0
	for _, item := range results.Results {
		total += len(item.Links)
	}
	return total
}

func linkTypes(item pansoubridge.Result) string {
	seen := make(map[string]bool, len(item.Links))
	types := make([]string, 0, len(item.Links))
	for _, link := range item.Links {
		if seen[link.Type] {
			continue
		}
		seen[link.Type] = true
		types = append(types, link.Type)
	}
	sort.Strings(types)
	return strings.Join(types, "+")
}

func sortedDiskTypes(merged map[string][]pansoubridge.MergedLink) []string {
	types := make([]string, 0, len(merged))
	for diskType := range merged {
		types = append(types, diskType)
	}
	sort.Slice(types, func(i, j int) bool {
		if len(merged[types[i]]) != len(merged[types[j]]) {
			return len(merged[types[i]]) > len(merged[types[j]])
		}
		return types[i] < types[j]
	})
	return types
}

// initPansouQuietly 把 pansou 的初始化日志（它无条件往 stdout 打印）收进缓冲区、
// 转到 stderr，让本命令自己的 stdout 保持可读/可管道。
//
// 不用 io.Discard：那些日志里有"工作池容量""缓存写入策略""调优连接池"这类排查
// 时需要的信息，丢掉只会让下次诊断更难。
func initPansouQuietly(appdata string, options pansoubridge.Options) error {
	logText, err := captureStdout(func() error {
		return pansoubridge.Init(appdata, options)
	})
	if logText != "" {
		fmt.Fprintln(os.Stderr, strings.TrimRight(logText, "\n"))
	}
	return err
}

func captureStdout(fn func() error) (string, error) {
	reader, writer, pipeErr := os.Pipe()
	if pipeErr != nil {
		return "", fn()
	}
	original := os.Stdout
	os.Stdout = writer

	drained := make(chan string, 1)
	go func() {
		var buffer bytes.Buffer
		_, _ = io.Copy(&buffer, reader)
		drained <- buffer.String()
	}()

	fnErr := fn()
	os.Stdout = original
	_ = writer.Close()
	text := <-drained
	_ = reader.Close()
	return text, fnErr
}
