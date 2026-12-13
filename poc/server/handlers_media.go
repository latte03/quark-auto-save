package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"qas-poc/media"
)

// mediaIndexEntry 是索引条目在 API 上的形状。索引文件里字段叫 video_codec，
// 这里按 P2-2 的口径叫 codec —— 对外一个名字，别让前端猜。
type mediaIndexEntry struct {
	Path     string  `json:"path"`
	Size     int64   `json:"size"`
	Duration float64 `json:"duration"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	Codec    string  `json:"codec"`
	Bitrate  int     `json:"bitrate"`
	HDR      bool    `json:"hdr"`
	Error    string  `json:"error,omitempty"`
}

type mediaIndexSummary struct {
	Count      int `json:"count"`
	Min        int `json:"min"`
	Median     int `json:"median"`
	Max        int `json:"max"`
	BelowCount int `json:"below_count"`
}

// handleMediaIndex 只读地读一份 `qas probe -dir` 写出来的索引。
//
// 严格遵守 P2-2 的边界：**只读**。这里不触发 probe、不建目录、不写索引 ——
// 索引只由 CLI 生成，HTTP 面永远不会成为第二个写入口（否则 NAS 上随便一个
// 页面轮询就能把磁盘打满）。
func (s *Server) handleMediaIndex(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	rawPath := strings.TrimSpace(query.Get("path"))
	if rawPath == "" {
		writeError(w, http.StatusBadRequest, "缺少 path 参数：要查询的本地媒体目录，例如 /vol2/1000/影视")
		return
	}
	// 白名单沿用下载目录那套判定（必须是 /volN 下的绝对路径，且不是应用目录）：
	// 索引查询不能变成"任意路径探测"的后门。
	if !filepath.IsAbs(rawPath) {
		writeError(w, http.StatusBadRequest, "path 必须是绝对路径")
		return
	}
	cleaned := filepath.Clean(rawPath)
	if message := localRootValidator(cleaned); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}

	below, err := parseBelow(query.Get("below"), query.Get("max_bitrate"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := parseLimit(query.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	order := strings.ToLower(strings.TrimSpace(query.Get("sort")))
	switch order {
	case "", "bitrate", "path":
	default:
		writeError(w, http.StatusBadRequest, "sort 只支持 bitrate 或 path")
		return
	}

	appdata := media.AppdataDir("", s.dataDir)
	indexPath, err := media.Locate(appdata, cleaned)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	index, err := media.Load(indexPath)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			// 路径写全是刻意的：probe 与 serve 用错数据目录时，用户看到的就是
			// "我明明刚跑过 probe"。把两边该对齐的那个目录直接点出来。
			writeError(w, http.StatusNotFound, fmt.Sprintf(
				"索引不存在：先运行 qas probe --dir %s，且必须和服务端用同一个数据目录 %s"+
					"（probe 加 -appdata %s；在别的应用的 shell 里跑 probe 时，"+
					"环境变量 TRIM_PKGVAR 会指向那个应用的目录）。索引文件 %s",
				cleaned, appdata, appdata, indexPath))
		case errors.Is(err, media.ErrUnsupportedSchema):
			writeError(w, http.StatusNotFound, fmt.Sprintf("索引格式已过期，请重跑 qas probe --dir %s", cleaned))
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	entries := make([]mediaIndexEntry, 0, len(index.Entries))
	for _, entry := range index.Entries {
		entries = append(entries, mediaIndexEntry{
			Path:     entry.Path,
			Size:     entry.Size,
			Duration: entry.Duration,
			Width:    entry.Width,
			Height:   entry.Height,
			Codec:    entry.VideoCodec,
			Bitrate:  entry.Bitrate,
			HDR:      entry.HDR,
			Error:    entry.Error,
		})
	}
	// summary 描述整份索引（不是筛选后的子集），这样 below_count 才能回答
	// "这个目录里到底有多少集低于阈值"。
	summary := summarize(entries, below)

	// below 过滤会把 probe 失败的条目一起去掉：它们没有码率，说"低于阈值"
	// 是错的。要排查失败原因就看 summary.count 与 total 的差。
	if below > 0 {
		filtered := entries[:0]
		for _, entry := range entries {
			if entry.Error == "" && entry.Bitrate > 0 && entry.Bitrate < below {
				filtered = append(filtered, entry)
			}
		}
		entries = filtered
	}
	sortEntries(entries, order)
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"root":         index.Root,
			"index":        indexPath,
			"generated_at": index.GeneratedAt,
			"total":        len(index.Entries),
			"below":        below,
			"entries":      entries,
			"summary":      summary,
		},
	})
}

// parseBelow 解析码率阈值（kbps）。max_bitrate 是 docs/qas-next.md 里写的旧
// 参数名，保留成别名，省得前端和文档对不上。
func parseBelow(belowRaw, aliasRaw string) (int, error) {
	raw := strings.TrimSpace(belowRaw)
	if raw == "" {
		raw = strings.TrimSpace(aliasRaw)
	}
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("below 必须是非负整数（单位 kbps）")
	}
	return value, nil
}

func parseLimit(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("limit 必须是非负整数")
	}
	return value, nil
}

// summarize 只统计能用的条目（probe 成功且码率 > 0）。
func summarize(entries []mediaIndexEntry, below int) mediaIndexSummary {
	summary := mediaIndexSummary{}
	rates := make([]int, 0, len(entries))
	for _, entry := range entries {
		if entry.Error != "" || entry.Bitrate <= 0 {
			continue
		}
		rates = append(rates, entry.Bitrate)
		if below > 0 && entry.Bitrate < below {
			summary.BelowCount++
		}
	}
	if len(rates) == 0 {
		return summary
	}
	sort.Ints(rates)
	summary.Count = len(rates)
	summary.Min = rates[0]
	summary.Max = rates[len(rates)-1]
	summary.Median = median(rates)
	return summary
}

// median 取中间那个数；偶数个时取中间两个的均值（四舍五入到 kbps）。
func median(sorted []int) int {
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle] + 1) / 2
}

// sortEntries：默认按码率从低到高（"先看最烂的那几集"是这套索引的主要用途），
// 或者按路径。
func sortEntries(entries []mediaIndexEntry, order string) {
	sort.SliceStable(entries, func(i, j int) bool {
		if order == "path" {
			return entries[i].Path < entries[j].Path
		}
		if entries[i].Bitrate != entries[j].Bitrate {
			return entries[i].Bitrate < entries[j].Bitrate
		}
		return entries[i].Path < entries[j].Path
	})
}
