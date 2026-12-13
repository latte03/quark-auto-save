package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qas-poc/media"
)

// cmdProbeMedia 是 `qas probe -dir <目录>` 的实现：给一个本地媒体目录建离线
// 索引（每集时长/分辨率/编码/码率/HDR），供 /api/media/index 只读查询。
//
// 它绝不进下载热路径：下载完成回调里不 probe 任何东西，索引只在这里（人工
// 或 cron 触发的一次性命令）生成，写盘走"临时文件 + rename"。
//
// 与 `qas probe -share …`（分享校验）共用同一个 `probe` 入口，靠有没有 -dir
// 区分，见 isMediaProbeArgs。
func cmdProbeMedia(args []string) {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	dir := fs.String("dir", "", "要索引的媒体目录（必填，递归遍历）")
	out := fs.String("out", "", "索引文件路径（默认 <appdata>/media-index/<根目录 hash>.json）")
	match := fs.String("match", "", "媒体扩展名，逗号分隔（默认 "+strings.Join(media.DefaultExtensions(), ",")+"）")
	jobs := fs.Int("jobs", media.DefaultJobs, "并发 probe 数（NAS 上别开太大）")
	newer := fs.Bool("newer", false, "只 probe 索引里缺失或 mtime 变化的文件")
	asJSON := fs.Bool("json", false, "摘要输出成 JSON（给脚本用）")
	appdata := fs.String("appdata", "", "数据目录（默认 QAS_APPDATA / TRIM_PKGVAR / 用户缓存目录）")
	fs.Parse(args)

	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(os.Stderr, "probe 需要 -dir（要索引的媒体目录）")
		os.Exit(2)
	}

	root, err := media.CanonicalRoot(*dir)
	if err != nil {
		fatalf("目录无效: %v", err)
	}
	// 数据目录的来源要打出来：probe 与 serve 必须用同一个 @appdata 目录，否则
	// 索引写进去 API 也读不到（在别的应用的 shell 里跑 probe，TRIM_PKGVAR 会被
	// 那个应用的值带偏）。
	location := media.AppdataDirDetail(*appdata)
	indexPath := strings.TrimSpace(*out)
	if indexPath == "" {
		indexPath = media.IndexPath(location.Dir, root)
	} else {
		indexPath, err = filepath.Abs(indexPath)
		if err != nil {
			fatalf("解析 -out 失败: %v", err)
		}
		indexPath = filepath.Clean(indexPath)
	}
	if *asJSON {
		// stdout 只留 JSON，给人看的行走 stderr。
		fmt.Fprintf(os.Stderr, "数据目录 %s（来源 %s）\n", location.Dir, location.Origin)
	} else {
		fmt.Printf("数据目录 %s（来源 %s）\n", location.Dir, location.Origin)
	}
	if warning := appdataWarning(location, *appdata); warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}

	// --newer 的旧索引读不出来（不存在/版本不认识/坏 JSON）就当没有，退化成全量，
	// 不报错：用户要的是"补齐索引"，不是被一份旧文件挡住。
	var previous *media.Index
	if *newer {
		if loaded, err := media.Load(indexPath); err == nil {
			previous = loaded
		}
	}

	result, err := media.Scan(context.Background(), media.ScanOptions{
		Dir:       root,
		Exts:      media.NormalizeExtensions(splitList(*match)),
		Jobs:      *jobs,
		OnlyNewer: *newer,
		Previous:  previous,
		OnProbe:   progressReporter(*asJSON),
	})
	if errors.Is(err, media.ErrFFprobeMissing) {
		// 固定文案 + 退出码 2：不猜、不写半成品索引。
		fmt.Fprintln(os.Stderr, "未找到 ffprobe，请先安装 ffmpeg")
		os.Exit(2)
	}
	if err != nil {
		fatalf("扫描失败: %v", err)
	}
	if err := media.Save(indexPath, result.Index); err != nil {
		fatalf("写索引失败: %v", err)
	}

	if *asJSON {
		payload := map[string]any{
			"root":         result.Index.Root,
			"index":        indexPath,
			"appdata":      location.Dir,
			"appdata_from": string(location.Origin),
			"scanned":      result.Scanned,
			"probed":       result.Probed,
			"skipped":      result.Skipped,
			"failed":       result.Failed,
			"entries":      len(result.Index.Entries),
			"elapsed_ms":   result.Elapsed.Milliseconds(),
			"generated_at": result.Index.GeneratedAt.Format(time.RFC3339),
		}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			fatalf("编码摘要失败: %v", err)
		}
		fmt.Println(string(encoded))
		return
	}

	fmt.Printf("扫描 %d 个文件，probe %d 个，跳过 %d 个（非媒体/未变化），耗时 %.1fs，索引 → %s\n",
		result.Scanned, result.Probed, result.Skipped, result.Elapsed.Seconds(), indexPath)
	fmt.Printf("根目录 %s · 条目 %d 个\n", result.Index.Root, len(result.Index.Entries))
	if result.Failed > 0 {
		fmt.Printf("有 %d 个文件 probe 失败：已记在 error 字段里，不计入码率统计（可 -json 看详情）\n", result.Failed)
	}
}

// appdataWarning 只在"数据目录明显不是 QAS 自己的"时出声。
//
// QAS_APPDATA / -appdata 都是用户显式指定的，不提示；只有当 TRIM_PKGVAR 把
// probe 带到了别的应用的 @appdata 目录（例如在另一个应用的 shell 里跑），
// 才提醒它 serve 读不到这份索引。
func appdataWarning(location media.AppdataLocation, override string) string {
	if strings.TrimSpace(override) != "" || location.Origin != media.OriginEnvTrim {
		return ""
	}
	if media.LooksLikeQASAppdata(location.Dir) {
		return ""
	}
	return fmt.Sprintf(
		"⚠ 数据目录取自 TRIM_PKGVAR=%s，看起来不是 QAS 自己的目录；serve 只读它自己的 -data 目录，"+
			"若 /api/media/index 报「索引不存在」，请加 -appdata <serve 的 -data 目录> 重跑（或先 unset TRIM_PKGVAR）",
		location.Dir)
}

// isMediaProbeArgs 判断 `qas probe` 这次是媒体索引还是分享校验。
//
// 两个用途的入参完全不重叠：媒体索引要 -dir，分享校验要 -share。写在这里而不是
// cmd_debug.go，是因为 cmd_debug.go 属于别的改动范围。
func isMediaProbeArgs(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "-dir", arg == "--dir", arg == "-dir=", arg == "--dir=":
			return true
		case strings.HasPrefix(arg, "-dir="), strings.HasPrefix(arg, "--dir="):
			return true
		}
	}
	return false
}

// progressReporter 在 stderr 上打进度点（不污染 stdout 的摘要/JSON）。
func progressReporter(quiet bool) func(done, total int) {
	if quiet {
		return nil
	}
	last := 0
	return func(done, total int) {
		// 每 25 个刷一次，最后一条必打：几百集的 NAS 目录否则会安静好几分钟。
		if done != total && done-last < 25 {
			return
		}
		last = done
		fmt.Fprintf(os.Stderr, "\r已 probe %d/%d …", done, total)
		if done == total {
			fmt.Fprintln(os.Stderr)
		}
	}
}
