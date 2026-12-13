package media

import (
	"context"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultJobs 是并发 probe 上限的默认值。NAS 上两个已经够快，再多只是把磁盘
// 随机 I/O 打满、把正在播放的片子弄卡。
const DefaultJobs = 2

// maxJobs 兜住 `-jobs 64` 这种手滑：索引是后台一次性任务，不值得为它占满机器。
const maxJobs = 32

// ScanOptions 描述一次扫描。
type ScanOptions struct {
	// Dir 是媒体根目录（相对路径会先规范化）。
	Dir string
	// Exts 是要 probe 的扩展名（带点，小写）；空表示 DefaultExtensions。
	Exts []string
	// Jobs 是并发 probe 数，<=0 用 DefaultJobs。
	Jobs int
	// OnlyNewer 为真时，索引里已有且 mtime 没变的文件不再 probe（复用旧记录）。
	OnlyNewer bool
	// Previous 是 OnlyNewer 用的旧索引；nil 表示没有（等于全量）。
	Previous *Index
	// OnProbe 每完成一个文件回调一次（done/total），CLI 用它打进度点。
	// 回调被串行调用（内部有锁），可以安全地直接打印。
	OnProbe func(done, total int)
	// Now 是写进 generated_at 的时间，nil 用 time.Now（测试要可断言）。
	Now func() time.Time
}

// ScanResult 是一次扫描的统计与产物。
type ScanResult struct {
	Index   *Index
	Scanned int // 走到的文件总数（含非媒体）
	Probed  int // 真的跑了 ffprobe 的文件数
	Skipped int // 跳过的文件数（非媒体 + 未变化）
	Failed  int // ffprobe 失败的文件数（已记 Entry.Error）
	Elapsed time.Duration
}

type scanCandidate struct {
	path  string
	size  int64
	mtime time.Time
}

// Scan 遍历目录、按需跑 ffprobe，返回可落盘的索引。
//
// 先确认 ffprobe 存在再遍历：找不到就立刻 ErrFFprobeMissing，一个文件都不探、
// 一份索引都不写（半成品索引比没有索引更害人）。
func Scan(ctx context.Context, opts ScanOptions) (*ScanResult, error) {
	started := time.Now()
	root, err := CanonicalRoot(opts.Dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("读取目录失败: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s 不是目录", root)
	}
	ffprobe, err := FFprobePath()
	if err != nil {
		return nil, err
	}

	exts := opts.Exts
	if len(exts) == 0 {
		exts = DefaultExtensions()
	}
	candidates, scanned, skipped, err := collect(root, exts)
	if err != nil {
		return nil, err
	}

	// --newer：mtime 没变就复用旧记录，连 ffprobe 都不启动。索引内容仍以这次
	// 扫到的文件为准 —— 已经删掉的文件自然从索引里消失，不会被当成"还在"。
	pending := candidates
	reused := make([]Entry, 0, len(candidates))
	if opts.OnlyNewer && opts.Previous != nil {
		pending = make([]scanCandidate, 0, len(candidates))
		for _, item := range candidates {
			if old, ok := opts.Previous.Find(item.path); ok && old.Error == "" && old.MTime.Equal(item.mtime) {
				reused = append(reused, old)
				continue
			}
			pending = append(pending, item)
		}
		skipped += len(reused)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	batch := probeAll(ctx, ffprobe, pending, jobsOf(opts.Jobs), opts.OnProbe)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(reused)+len(batch.entries))
	entries = append(entries, reused...)
	entries = append(entries, batch.entries...)
	return finish(root, entries, scanned, len(batch.entries), skipped, batch.failed, started, opts.Now), nil
}

// collect 遍历目录，返回待 probe 的文件与计数。
//
// 读不了的子目录只跳过、不让整次扫描失败：NAS 上权限不对、存储空间掉线都很
// 常见，一个坏目录不该把整季的索引废掉。
func collect(root string, exts []string) ([]scanCandidate, int, int, error) {
	candidates := make([]scanCandidate, 0, 64)
	scanned, skipped := 0, 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		if entry.IsDir() {
			if path != root && strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		// 软链/设备文件不跟：NAS 上的软链常常指向同一份文件，跟进去就是重复探测。
		if !entry.Type().IsRegular() {
			return nil
		}
		// 隐藏文件（.DS_Store、.qas-write-*、隐藏的 .part 之类）连"扫到的文件"
		// 都不算：它们从来没被当成媒体候选，算进统计只会让人以为漏了。
		if strings.HasPrefix(entry.Name(), ".") {
			return nil
		}
		scanned++
		if !IsMediaFile(entry.Name(), exts) {
			skipped++
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			skipped++
			return nil
		}
		candidates = append(candidates, scanCandidate{path: path, size: info.Size(), mtime: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, 0, 0, fmt.Errorf("遍历目录失败: %w", err)
	}
	return candidates, scanned, skipped, nil
}

type probeBatch struct {
	entries []Entry
	failed  int
}

// probeAll 用固定大小的 worker 池跑 ffprobe。结果按下标回填：输出顺序与遍历
// 顺序无关（Save 会按 path 排序），但每个下标只被一个 goroutine 写，不需要锁。
func probeAll(ctx context.Context, ffprobe string, items []scanCandidate, jobs int, onProbe func(done, total int)) probeBatch {
	batch := probeBatch{entries: make([]Entry, len(items))}
	if len(items) == 0 {
		return batch
	}
	type job struct {
		index int
		item  scanCandidate
	}
	queue := make(chan job)
	var wait sync.WaitGroup
	var completed int64
	var callbackLock sync.Mutex
	for worker := 0; worker < jobs; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for task := range queue {
				batch.entries[task.index] = probeOne(ctx, ffprobe, task.item)
				if onProbe != nil {
					done := int(atomic.AddInt64(&completed, 1))
					callbackLock.Lock()
					onProbe(done, len(items))
					callbackLock.Unlock()
				}
			}
		}()
	}
	for index, item := range items {
		if ctx.Err() != nil {
			break
		}
		queue <- job{index: index, item: item}
	}
	close(queue)
	wait.Wait()

	for index := range items {
		if batch.entries[index].Error != "" {
			batch.failed++
		}
	}
	return batch
}

func probeOne(ctx context.Context, ffprobe string, item scanCandidate) Entry {
	entry := Entry{Path: item.path, Size: item.size, MTime: item.mtime}
	info, err := ProbeFile(ctx, ffprobe, item.path)
	if err != nil {
		entry.Error = err.Error()
		return entry
	}
	entry.Duration = math.Round(info.Duration*1000) / 1000
	entry.Width = info.Width
	entry.Height = info.Height
	entry.VideoCodec = info.VideoCodec
	entry.Bitrate = info.Bitrate
	if entry.Bitrate <= 0 && entry.Duration > 0 && entry.Size > 0 {
		// ffprobe 没给码率（.ts 常见）时按 大小/时长 估算，总比显示 0 kbps 强；
		// 估算值同样是 kbps，参与 below 过滤。
		entry.Bitrate = int(math.Round(float64(entry.Size) * 8 / entry.Duration / 1000))
	}
	entry.HDR = info.HDR
	return entry
}

func jobsOf(jobs int) int {
	switch {
	case jobs <= 0:
		return DefaultJobs
	case jobs > maxJobs:
		return maxJobs
	default:
		return jobs
	}
}

func finish(root string, entries []Entry, scanned, probed, skipped, failed int, started time.Time, now func() time.Time) *ScanResult {
	if now == nil {
		now = time.Now
	}
	index := &Index{Schema: SchemaVersion, Root: root, GeneratedAt: now(), Entries: entries}
	return &ScanResult{
		Index:   index,
		Scanned: scanned,
		Probed:  probed,
		Skipped: skipped,
		Failed:  failed,
		Elapsed: time.Since(started),
	}
}
