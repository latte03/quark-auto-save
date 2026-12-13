package pansoubridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pansou/model"
)

// MaxCheckItemsPerBatch 与上游 api/limits.go 的 items 上限一致（256）。
// Check 会按这个粒度分批，避免一次调用给上游站点造成放大效应。
const MaxCheckItemsPerBatch = 256

// CheckItem 是一条待校验的分享链接（对应上游 model.CheckItem）。
type CheckItem struct {
	// DiskType: quark / uc / aliyun / baidu / tianyi / 123 / xunlei / 115 / mobile。
	DiskType string
	URL      string
	Password string
}

// CheckResult 是一条校验结果（对应上游 model.CheckResult）。
//
// State 取值见 service/check_service.go 的状态机：
// ok / bad / locked / unsupported / uncertain。上游按状态给不同 TTL 缓存结果。
type CheckResult struct {
	DiskType      string
	URL           string
	NormalizedURL string
	State         string
	CacheHit      bool
	CheckedAt     int64
	ExpiresAt     int64
	Summary       string
}

// Check 在进程内校验一组分享链接（不联网落任何数据，只读状态）。
//
// 与 Search 一样：pansou 的校验器按单个站点自建 context.WithTimeout（8~12s），
// 没有 per-call ctx，所以 ctx 在这里只决定"调用方等多久"；超时就返回错误，
// 未完成的分批继续在后台跑完并把结果写进它自己的校验缓存。
//
// proxyURL 用的是 Options.ProxyURL（Init 时已经覆盖进 pansou 的配置），这里不再
// 逐次传：内置模式只有一套出口。
func Check(ctx context.Context, items []CheckItem) ([]CheckResult, error) {
	st, err := snapshot()
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	converted := make([]model.CheckItem, 0, len(items))
	for _, item := range items {
		diskType := strings.TrimSpace(item.DiskType)
		url := strings.TrimSpace(item.URL)
		if diskType == "" || url == "" {
			return nil, fmt.Errorf("pansoubridge: 第 %d 条校验项缺 disk_type 或 url", len(converted))
		}
		converted = append(converted, model.CheckItem{
			DiskType: diskType,
			URL:      url,
			Password: strings.TrimSpace(item.Password),
		})
	}

	out := make([]CheckResult, 0, len(converted))
	for start := 0; start < len(converted); start += MaxCheckItemsPerBatch {
		if err := ctx.Err(); err != nil {
			return out, fmt.Errorf("pansoubridge: 校验在已处理 %d 条后中止: %w", len(out), err)
		}
		end := start + MaxCheckItemsPerBatch
		if end > len(converted) {
			end = len(converted)
		}
		batch := converted[start:end]

		type outcome struct {
			response model.CheckResponse
			err      error
		}
		done := make(chan outcome, 1)
		go func() {
			response, checkErr := st.check.CheckWithProxy(batch, "")
			done <- outcome{response: response, err: checkErr}
		}()

		select {
		case result := <-done:
			if result.err != nil {
				return out, fmt.Errorf("pansoubridge: 校验失败: %w", result.err)
			}
			for _, item := range result.response.Results {
				out = append(out, convertCheckResult(item))
			}
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				return out, fmt.Errorf("pansoubridge: 校验已取消（上游会在后台跑完并写入校验缓存）: %w", ctx.Err())
			}
			return out, fmt.Errorf("pansoubridge: 校验超过调用方的截止时间（上游会在后台跑完并写入校验缓存）: %w", ctx.Err())
		}
	}
	return out, nil
}

func convertCheckResult(item model.CheckResult) CheckResult {
	return CheckResult{
		DiskType:      item.DiskType,
		URL:           item.URL,
		NormalizedURL: item.NormalizedURL,
		State:         item.State,
		CacheHit:      item.CacheHit,
		CheckedAt:     item.CheckedAt,
		ExpiresAt:     item.ExpiresAt,
		Summary:       item.Summary,
	}
}

// CheckTimeout 是给调用方的一个建议值：上游按站点分档 8~12s，
// 空调一次批量校验的常见墙钟时间在这个量级。
const CheckTimeout = 30 * time.Second
