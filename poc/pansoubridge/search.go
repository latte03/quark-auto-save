package pansoubridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pansou/model"
	pansouplugin "pansou/plugin"
)

// Link 是结果里的一条网盘链接（pansou model.Link 的子集，字段与上游 json tag 一致）。
type Link struct {
	Type     string
	URL      string
	Password string
}

// MergedLink 是 merged_by_type 里的一条（已按网盘类型分组、跨结果去重后的链接）。
type MergedLink struct {
	URL      string
	Password string
	Note     string
	Source   string
	Datetime time.Time
}

// Result 是一条搜索结果（pansou model.SearchResult 的子集）。
//
// 只镜像 QAS 真正要用的字段：M3 的"按校验结果过滤"需要 Links；M4 的盘搜页显示
// Boss 标题/来源/时间/tags；MergedByType 给"按网盘类型筛 quark"用。这样 server/MCP
// 不需要 import pansou，vendor 的依赖面就锁在 bridge 里。
type Result struct {
	UniqueID string
	Channel  string
	// Source 是"这条结果来自哪"的规范化标签，规则照上游
	// service.getResultSource：TG 结果 → "tg:<频道>"；插件结果 → "plugin:<插件名>"
	// （插件结果的 Channel 一律为空，插件名编码在 UniqueID 前缀里）；其余 → "unknown"。
	Source   string
	Title    string
	Content  string
	Datetime time.Time
	Links    []Link
	Tags     []string
}

// Results 是一次搜索的返回（对应上游 model.SearchResponse）。
type Results struct {
	Keyword      string
	Total        int
	Results      []Result
	MergedByType map[string][]MergedLink
	Elapsed      time.Duration
}

// Query 是本次搜索的参数（对应上游 /api/search 的 query）。
//
// 默认值（零值即内置模式的安全档）：
//   - SourceType 空 → "plugin"（**不打 TG**：内置模式默认 Channels 为空，
//     走 "all" 会去请求 t.me，对一个装在 NAS 上的应用来说不该是默认行为）；
//   - ResultType 空 → "all"（results + merged_by_type 都给）；
//   - ForceRefresh false（命中 pansou 自己的一级/二级缓存）。
type Query struct {
	// Plugins 是本次搜索的插件子集（空 = 白名单全部）。
	Plugins []string
	// Channels 是本次搜索的 TG 频道（空 = 用 config 的 DefaultChannels，内置模式为空）。
	Channels []string
	// CloudTypes 只要这些网盘类型的链接（如 []string{"quark"}），空 = 全部。
	CloudTypes []string
	// SourceType: "plugin"（默认）| "all" | "tg"。
	SourceType string
	// ResultType: "all"（默认）| "results" | "merged_by_type"。
	ResultType string
	// Concurrency 是并发上限（0 = pansou 的配置默认档）。
	Concurrency int
	// ForceRefresh 跳过缓存。
	ForceRefresh bool
	// Timeout 是调用方愿意等待多久（0 = 由 pansou 的 PluginBatchTimeout 决定）。
	Timeout time.Duration
}

// Search 在进程内调用 pansou 的 SearchService。
//
// 关于 ctx：pansou 的 Search 签名里没有 context——它给插件批任务自建一个
// context.WithTimeout(Background, PluginBatchTimeout)，per-request 的 ctx 传不进
// 插件（service/pluginExtWithContext 会用批任务 ctx 覆盖 ext 里的 _ctx）。所以这里
// 的做法是：把 Search 放进 goroutine，ctx 只决定"调用方等多久"；一旦 ctx 结束就立刻
// 返回错误，pansou 那边继续按自己的批次超时/后台补缓存收尾——这与它自己的
// "处理中，后台继续..." 语义一致。真要收窄一次搜索的墙钟时间，改的是
// Options.PluginBatchTimeout（对应 pansou 的 PLUGIN_BATCH_TIMEOUT_SECONDS）。
func Search(ctx context.Context, keyword string, q Query) (Results, error) {
	st, err := snapshot()
	if err != nil {
		return Results{}, err
	}
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return Results{}, ErrEmptyKeyword
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sourceType := strings.TrimSpace(q.SourceType)
	if sourceType == "" {
		sourceType = "plugin"
	}
	resultType := strings.TrimSpace(q.ResultType)
	if resultType == "" {
		resultType = "all"
	}

	searchCtx := ctx
	if q.Timeout > 0 {
		var cancel context.CancelFunc
		searchCtx, cancel = context.WithTimeout(ctx, q.Timeout)
		defer cancel()
	}

	start := time.Now()
	ext := map[string]interface{}{pansouplugin.ExtContextKey: searchCtx}
	if q.ForceRefresh {
		ext["refresh"] = true
	}

	type outcome struct {
		response model.SearchResponse
		err      error
	}
	done := make(chan outcome, 1)
	go func() {
		response, searchErr := st.search.Search(
			keyword,
			q.Channels,
			q.Concurrency,
			q.ForceRefresh,
			resultType,
			sourceType,
			q.Plugins,
			q.CloudTypes,
			ext,
		)
		done <- outcome{response: response, err: searchErr}
	}()

	select {
	case result := <-done:
		if result.err != nil {
			return Results{}, fmt.Errorf("pansoubridge: 搜索失败: %w", result.err)
		}
		results := convertResponse(result.response)
		results.Keyword = keyword
		results.Elapsed = time.Since(start)
		return results, nil
	case <-searchCtx.Done():
		if errors.Is(searchCtx.Err(), context.Canceled) {
			return Results{}, fmt.Errorf("pansoubridge: 搜索已取消（pansou 会按自己的批次超时在后台收尾）: %w", searchCtx.Err())
		}
		return Results{}, fmt.Errorf("pansoubridge: 搜索超时 %s（%w）；pansou 会按自己的批次超时在后台收尾",
			q.Timeout, searchCtx.Err())
	}
}

// convertResponse 把上游 model.SearchResponse 搬成 bridge 自己的类型，
// 守住"pansou 的类型不出 bridge"这一条（server/MCP 只依赖本包）。
func convertResponse(response model.SearchResponse) Results {
	out := Results{Total: response.Total}
	if len(response.Results) > 0 {
		out.Results = make([]Result, 0, len(response.Results))
		for _, item := range response.Results {
			out.Results = append(out.Results, convertResult(item))
		}
	}
	if len(response.MergedByType) > 0 {
		out.MergedByType = make(map[string][]MergedLink, len(response.MergedByType))
		for diskType, links := range response.MergedByType {
			converted := make([]MergedLink, 0, len(links))
			for _, link := range links {
				converted = append(converted, MergedLink{
					URL:      link.URL,
					Password: link.Password,
					Note:     link.Note,
					Source:   link.Source,
					Datetime: link.Datetime,
				})
			}
			out.MergedByType[diskType] = converted
		}
	}
	return out
}

func convertResult(item model.SearchResult) Result {
	result := Result{
		UniqueID: item.UniqueID,
		Channel:  item.Channel,
		Source:   resultSource(item),
		Title:    item.Title,
		Content:  item.Content,
		Datetime: item.Datetime,
		Tags:     append([]string(nil), item.Tags...),
	}
	if len(item.Links) > 0 {
		result.Links = make([]Link, 0, len(item.Links))
		for _, link := range item.Links {
			result.Links = append(result.Links, Link{
				Type:     link.Type,
				URL:      link.URL,
				Password: link.Password,
			})
		}
	}
	return result
}

// resultSource 复刻上游 service.getResultSource 的判定（那段是包内的，bridge 拿不到）。
// 插件把插件名编码在 UniqueID 的 "<插件名>-<id>" 前缀里，Channel 留空。
func resultSource(item model.SearchResult) string {
	if item.Channel != "" {
		return "tg:" + item.Channel
	}
	if index := strings.Index(item.UniqueID, "-"); index > 0 {
		return "plugin:" + item.UniqueID[:index]
	}
	return "unknown"
}
