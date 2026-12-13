package plugin

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pansou/model"
)

// 本文件是 QAS vendor 补丁的回归门（见 third_party/pansou/VENDOR.md patch 3/4）。
// 上游 AsyncSearchWithResult 里的 doneChan 有两个写者，各自"select 判空 + close"，
// 非原子；两路同时走到 default 就是 `panic: close of closed channel`。上游没有对应用例，
// 所以这一条必须跟着 vendor 一起来：上游升级后重跑它，panic 复活会立刻暴露。

// 两路 searchFunc（原始 goroutine 与超时后的后台补跑）都阻塞在同一个门（gate）上，
// 由第三个 goroutine 在"两路都到齐"后同时放行。
//
// 为什么必须双人门：让第二路自己关门不行——它关完就继续跑，几乎总是先到 close，
// 另一路醒来只看到"已关闭"，撞不上；实测这种写法单轮 0 次 panic。双人门才能让两个
// defer 在同一时刻进入 default 分支。
func TestDoneChanCloseRaceAsyncSearchWithResult(t *testing.T) {
	const rounds = 200

	for i := 0; i < rounds; i++ {
		keyword := fmt.Sprintf("donerace-kw-%d", i)
		p := NewBaseAsyncPlugin("donerace", 1)

		gate := make(chan struct{})
		arrived := make(chan struct{}, 2)

		searchFunc := func(_ *http.Client, kw string, _ map[string]interface{}) ([]model.SearchResult, error) {
			arrived <- struct{}{}
			<-gate
			return []model.SearchResult{{UniqueID: "donerace:" + kw, Title: kw}}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())

		// 等第一路阻塞在 gate 上，再取消上下文 —— 这样 select 走的是
		// `case <-searchCtx.Done(): return pending()`，pending() 拉起后台补跑（第二路）。
		go func() {
			defer cancel()
			<-arrived
			cancel()
			<-arrived // 第二路（后台补跑）也到齐了
			close(gate)
		}()

		if _, err := p.AsyncSearchWithResult(keyword, searchFunc, "", map[string]interface{}{
			ExtContextKey: ctx,
			"refresh":     true,
		}); err != nil {
			t.Fatalf("第 %d 轮：不应返回错误: %v", i, err)
		}

		// 两路收尾都跑完再进下一轮，避免上一轮的 goroutine 渗到下一轮（-race 下尤其）。
		waitCacheComplete(t, keyword, 1, time.Second)
	}
}

// 语义守卫：超时/取消后返回"处理中"，后台补跑仍然把插件级缓存写成 Complete=true。
// 同时守住 pending() 里 Store(Complete:false) 必须排在后台上手之前（patch 4/4）：
// 反过来的话，后台毫秒级完成时两条 Store 会颠倒，缓存永远停在"处理中"。
func TestCompleteSearchInBackgroundStillFillsCache(t *testing.T) {
	const keyword = "pendsem-kw"
	p := NewBaseAsyncPlugin("pendsem", 1)

	var calls int32
	searchFunc := func(_ *http.Client, kw string, _ map[string]interface{}) ([]model.SearchResult, error) {
		// 第一路（同步）故意慢，保证 select 走 pending()；
		// 第二路（后台补跑）立即返回，专门去撞 Store 的顺序。
		if atomic.AddInt32(&calls, 1) == 1 {
			time.Sleep(100 * time.Millisecond)
			return nil, context.DeadlineExceeded
		}
		return []model.SearchResult{
			{UniqueID: "pendsem:1", Title: kw + "-1"},
			{UniqueID: "pendsem:2", Title: kw + "-2"},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	result, err := p.AsyncSearchWithResult(keyword, searchFunc, "", map[string]interface{}{
		ExtContextKey: ctx,
		"refresh":     true,
	})
	if err != nil {
		t.Fatalf("不应返回错误: %v", err)
	}
	if result.IsFinal || len(result.Results) != 0 {
		t.Fatalf("超时时应返回空结果且非最终，得到 %+v", result)
	}
	if result.Message != "处理中，后台继续..." {
		t.Errorf("Message = %q，期望“处理中，后台继续...”", result.Message)
	}

	cached := waitCacheComplete(t, keyword, 2, 3*time.Second)
	if len(cached.Results) != 2 || cached.Results[0].Title != keyword+"-1" {
		t.Errorf("缓存内容 = %+v，期望后台补跑写回的两条结果", cached.Results)
	}
}

// waitCacheComplete 等到指定关键词的插件级缓存变成"完整且至少 want 条结果"。
//
// 缓存键由 pluginCacheKey 拼装（name + keyword + ext 摘要），ext 里只有 ctx/refresh
// 这类被 ExtDigest 忽略的键，所以这里按 keyword 前缀扫一遍即可，不必复刻键格式
// （复刻过一次，格式一改测试就失配）。
func waitCacheComplete(t *testing.T, keyword string, want int, timeout time.Duration) cachedResponse {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var found cachedResponse
		hit := false
		apiResponseCache.Range(func(key, value interface{}) bool {
			str, ok := key.(string)
			if !ok || !strings.Contains(str, keyword) {
				return true
			}
			cached, ok := value.(cachedResponse)
			if !ok || !cached.Complete || len(cached.Results) < want {
				return true
			}
			found = cached
			hit = true
			return false
		})
		if hit {
			return found
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待缓存 %q 变完整超时（期望 %d 条）", keyword, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
