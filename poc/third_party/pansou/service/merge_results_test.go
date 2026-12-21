package service

import (
	"fmt"
	"testing"
	"time"

	"pansou/model"
	"pansou/plugin"
)

// skipFilterTestPlugin 复用 BaseAsyncPlugin 的全部实现，只补齐接口要求的 Search。
type skipFilterTestPlugin struct {
	*plugin.BaseAsyncPlugin
}

func (p *skipFilterTestPlugin) Search(keyword string, ext map[string]interface{}) ([]model.SearchResult, error) {
	return nil, nil
}

func mergedURLs(links []model.MergedLink) []string {
	out := make([]string, 0, len(links))
	for _, link := range links {
		out = append(out, link.URL)
	}
	return out
}

func assertMergedURLs(t *testing.T, label string, links []model.MergedLink, want ...string) {
	t.Helper()
	got := mergedURLs(links)
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s[%d] = %q, want %q (all=%v)", label, i, got[i], want[i], got)
		}
	}
}

// 大规模重复/唯一 URL 混合输入下：输出遵循首次出现顺序、重复 URL 取较新时间、
// Type 取首次出现的那条、按首次出现的 Type 分组，并保持 cloudTypes 过滤语义。
func TestMergeResultsByTypeOrderDedupTypeAndCloudTypes(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(hours int) time.Time { return base.Add(time.Duration(hours) * time.Hour) }

	results := []model.SearchResult{
		{
			UniqueID: "a-1",
			Title:    "r1",
			Links: []model.Link{
				{Type: "quark", URL: "https://pan.quark.cn/s/u1", Password: "p1", Datetime: at(1), WorkTitle: "w1"},
				{Type: "uc", URL: "https://drive.uc.cn/s/u2", Password: "p2", Datetime: at(2), WorkTitle: "w2"},
				{Type: "quark", URL: "https://pan.quark.cn/s/u3", Password: "p3", Datetime: at(3), WorkTitle: "w3"},
			},
		},
		{
			UniqueID: "b-2",
			Title:    "r2",
			Links: []model.Link{
				// 重复 URL：时间更新 → 覆盖 Note/Password/Datetime，但分组仍用首次的 uc。
				{Type: "aliyun", URL: "https://drive.uc.cn/s/u2", Password: "p2-new", Datetime: at(5), WorkTitle: "w2-new"},
				// 重复 URL：时间更旧 → 不覆盖。
				{Type: "xunlei", URL: "https://pan.quark.cn/s/u1", Password: "p1-old", Datetime: at(0), WorkTitle: "w1-old"},
				{Type: "baidu", URL: "https://pan.baidu.com/s/u4", Password: "p4", Datetime: at(4), WorkTitle: "w4"},
			},
		},
		{
			UniqueID: "c-3",
			Title:    "r3",
			Links: []model.Link{
				// 重复 URL：时间更新 → 覆盖，分组与 Type 归属仍是首次出现的 quark。
				{Type: "xunlei", URL: "https://pan.quark.cn/s/u1", Password: "p1-new", Datetime: at(6), WorkTitle: "w1-new"},
				{Type: "mobile", URL: "https://pan.quark.cn/s/u3", Password: "p3-new", Datetime: at(6), WorkTitle: "w3-new"},
				// 首次出现的空 Type 落入 unknown 分组。
				{Type: "", URL: "https://example.com/u5", Password: "", Datetime: at(7), WorkTitle: "w5"},
			},
		},
	}

	merged := mergeResultsByType(results, "", nil)
	assertMergedURLs(t, "quark", merged["quark"],
		"https://pan.quark.cn/s/u1", "https://pan.quark.cn/s/u3")
	assertMergedURLs(t, "uc", merged["uc"], "https://drive.uc.cn/s/u2")
	assertMergedURLs(t, "baidu", merged["baidu"], "https://pan.baidu.com/s/u4")
	assertMergedURLs(t, "unknown", merged["unknown"], "https://example.com/u5")
	if len(merged) != 4 {
		t.Fatalf("merged groups = %v, want 仅 quark/uc/baidu/unknown", merged)
	}

	check := func(group string, index int, password, note string, when time.Time, source string) {
		t.Helper()
		link := merged[group][index]
		if link.Password != password || link.Note != note || !link.Datetime.Equal(when) || link.Source != source {
			t.Fatalf("merged[%s][%d] = %+v, want password=%q note=%q datetime=%v source=%q",
				group, index, link, password, note, when, source)
		}
	}
	check("quark", 0, "p1-new", "w1-new", at(6), "plugin:c")
	check("quark", 1, "p3-new", "w3-new", at(6), "plugin:c")
	check("uc", 0, "p2-new", "w2-new", at(5), "plugin:b")
	check("baidu", 0, "p4", "w4", at(4), "plugin:b")
	check("unknown", 0, "", "w5", at(7), "plugin:c")

	// cloudTypes：大小写/首尾空格归一，键和顺序保持不变。
	filtered := mergeResultsByType(results, "", []string{" QUARK ", "baidu", "UNKNOWN"})
	if len(filtered) != 3 {
		t.Fatalf("filtered groups = %v, want quark/baidu/unknown", filtered)
	}
	assertMergedURLs(t, "filtered quark", filtered["quark"],
		"https://pan.quark.cn/s/u1", "https://pan.quark.cn/s/u3")
	assertMergedURLs(t, "filtered baidu", filtered["baidu"], "https://pan.baidu.com/s/u4")
	assertMergedURLs(t, "filtered unknown", filtered["unknown"], "https://example.com/u5")
	if _, ok := filtered["uc"]; ok {
		t.Fatalf("filtered 应排除 uc：%v", filtered)
	}

	onlyUC := mergeResultsByType(results, "", []string{"uc"})
	if len(onlyUC) != 1 {
		t.Fatalf("onlyUC groups = %v, want 仅 uc", onlyUC)
	}
	assertMergedURLs(t, "onlyUC uc", onlyUC["uc"], "https://drive.uc.cn/s/u2")

	empty := mergeResultsByType(results, "", []string{"no-such-type"})
	if len(empty) != 0 {
		t.Fatalf("no-such-type = %v, want 空", empty)
	}
}

// 关键词过滤必须仍按每条 link 的最终标题判断（WorkTitle / linkTitleMap / result.Title），
// 同时保持 Telegram 正文命中、插件 SkipServiceFilter 与 source 取值不变。
func TestMergeResultsByTypeKeywordFilterAndTitleSelection(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	skipPlugin := "qasperftestskip"
	if _, exists := plugin.GetPluginByName(skipPlugin); !exists {
		plugin.RegisterGlobalPlugin(&skipFilterTestPlugin{
			BaseAsyncPlugin: plugin.NewBaseAsyncPluginWithFilter(skipPlugin, 0, true),
		})
	}

	results := []model.SearchResult{
		{
			// TG：标题字段被日期覆盖，正文命中关键词 → 所有 link 保留，source=tg:。
			UniqueID: "testchannel_1",
			Channel:  "testchannel",
			Title:    "📅 9月10日",
			Content:  "简介：包含 FooBar 的内容",
			Datetime: now,
			Links: []model.Link{
				{Type: "baidu", URL: "https://pan.baidu.com/s/tg1", WorkTitle: "无关标题"},
				{Type: "baidu", URL: "https://pan.baidu.com/s/tg2"},
			},
		},
		{
			// result.Title 命中：无 WorkTitle 的 link 保留；WorkTitle 覆盖成不匹配的 link 丢弃。
			UniqueID: "x-1",
			Title:    "FooBar 标题",
			Content:  "no keyword here",
			Datetime: now,
			Links: []model.Link{
				{Type: "quark", URL: "https://pan.quark.cn/s/title-hit"},
				{Type: "quark", URL: "https://pan.quark.cn/s/worktitle-miss", WorkTitle: "无关标题"},
			},
		},
		{
			// 非 TG（无 Channel）：正文命中不能救回标题不匹配的 link。
			UniqueID: "x-2",
			Title:    "无关标题",
			Content:  "正文里有 foobar 但这不是 TG",
			Datetime: now,
			Links: []model.Link{
				{Type: "uc", URL: "https://drive.uc.cn/s/non-tg-content-miss", WorkTitle: "无关标题"},
			},
		},
		{
			// linkTitleMap 精确标题命中：map 中的标题参与关键词过滤与 Note 选取；
			// 同 result 中另一个 link 回退到不匹配的 result.Title，应被丢弃。
			UniqueID: "x-3",
			Title:    "无关标题",
			Content:  "FooBar 映射标题\nhttps://pan.quark.cn/s/map-hit",
			Datetime: now,
			Links: []model.Link{
				{Type: "quark", URL: "https://pan.quark.cn/s/map-hit"},
				{Type: "quark", URL: "https://pan.quark.cn/s/map-miss"},
			},
		},
		{
			// 插件 SkipServiceFilter=true：标题完全不匹配也保留，source=plugin:<插件名>。
			UniqueID: skipPlugin + "-42",
			Title:    "无关标题",
			Content:  "无关正文",
			Datetime: now,
			Links: []model.Link{
				{Type: "quark", URL: "https://pan.quark.cn/s/skip-filter", WorkTitle: "还是无关"},
			},
		},
		{
			// 未注册插件（skip=false）且标题不匹配：丢弃。
			UniqueID: "unknownplugin-7",
			Title:    "无关标题",
			Content:  "无关正文",
			Datetime: now,
			Links: []model.Link{
				{Type: "quark", URL: "https://pan.quark.cn/s/unknown-plugin-miss"},
			},
		},
	}

	merged := mergeResultsByType(results, "FooBar", nil)
	assertMergedURLs(t, "baidu", merged["baidu"],
		"https://pan.baidu.com/s/tg1", "https://pan.baidu.com/s/tg2")
	assertMergedURLs(t, "quark", merged["quark"],
		"https://pan.quark.cn/s/title-hit",
		"https://pan.quark.cn/s/map-hit",
		"https://pan.quark.cn/s/skip-filter")
	if _, ok := merged["uc"]; ok {
		t.Fatalf("uc 不应有结果：%v", merged["uc"])
	}

	for _, link := range merged["baidu"] {
		if link.Source != "tg:testchannel" {
			t.Fatalf("tg source = %q, want tg:testchannel", link.Source)
		}
	}
	byURL := map[string]model.MergedLink{}
	for _, links := range merged {
		for _, link := range links {
			byURL[link.URL] = link
		}
	}
	if got := byURL["https://pan.quark.cn/s/map-hit"].Note; got != "FooBar 映射标题" {
		t.Fatalf("map-hit note = %q, want FooBar 映射标题", got)
	}
	if got := byURL["https://pan.quark.cn/s/map-hit"].Source; got != "plugin:x" {
		t.Fatalf("map-hit source = %q, want plugin:x", got)
	}
	if got := byURL["https://pan.quark.cn/s/title-hit"].Source; got != "plugin:x" {
		t.Fatalf("title-hit source = %q, want plugin:x", got)
	}
	if got := byURL["https://pan.quark.cn/s/skip-filter"].Source; got != "plugin:"+skipPlugin {
		t.Fatalf("skip-filter source = %q, want plugin:%s", got, skipPlugin)
	}
}

// BenchmarkMergeResultsByTypeManyDuplicates 用大量重复 URL 对比线性收集与旧的
// O(L²) 查重；正确性由上面的单测保证。
func BenchmarkMergeResultsByTypeManyDuplicates(b *testing.B) {
	results := make([]model.SearchResult, 0, 100)
	now := time.Now()
	for i := 0; i < 100; i++ {
		links := make([]model.Link, 0, 200)
		for j := 0; j < 200; j++ {
			idx := (i*200 + j) % 400
			links = append(links, model.Link{
				Type:      "quark",
				URL:       fmt.Sprintf("https://pan.quark.cn/s/%04d", idx),
				WorkTitle: fmt.Sprintf("title-%d", idx),
				Datetime:  now.Add(time.Duration(idx) * time.Minute),
			})
		}
		results = append(results, model.SearchResult{
			UniqueID: fmt.Sprintf("bench-%d", i),
			Title:    "bench",
			Datetime: now,
			Links:    links,
		})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := mergeResultsByType(results, "", nil); len(got["quark"]) != 400 {
			b.Fatalf("unique links = %d, want 400", len(got["quark"]))
		}
	}
}
