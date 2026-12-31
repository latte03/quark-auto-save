package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"qas-poc/quark"
)

// reArchiveFile mirrors the auto_unarchive plugin's archive detection. When a
// task unpacks archives in the cloud, a transferred archive is only a carrier:
// the payload arrives as a separate file that the cloud diff picks up, so the
// archive itself must never be queued for the local copy.
var reArchiveFile = regexp.MustCompile(`(?i)\.(zip|rar|7z)$`)

// taskUnarchives reports whether this task unpacks archives in the cloud. Both
// switches count: the per-task one (filled in by MergePluginDefaults) and the
// global one, which is how a drive-wide setup turns the plugin on without
// touching every task.
func taskUnarchives(task *quark.Task, global json.RawMessage) bool {
	if task != nil && sectionSwitch(task.AdditionSection("auto_unarchive"), "enable") {
		return true
	}
	return sectionSwitch(global, "global_enable")
}

// sectionSwitch reads one JSON switch that may be written as a bool, a number
// or a string ("global_enable" is hand-edited in some setups).
func sectionSwitch(section json.RawMessage, key string) bool {
	if len(section) == 0 {
		return false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(section, &fields); err != nil {
		return false
	}
	value := strings.Trim(strings.TrimSpace(string(fields[key])), `"`)
	switch strings.ToLower(value) {
	case "true", "1", "on", "yes":
		return true
	}
	return false
}

// localCopyVerdict is how one cloud entry compares with the copy on disk. The
// three cases are decided in exactly one place — judgeLocalCopy — and both the
// dry-run log and the transfer path act on that same decision.
type localCopyVerdict int

const (
	// localCopyMissing: 本地没有同名文件，需要下载。
	localCopyMissing localCopyVerdict = iota
	// localCopySame: 已存在（同名同大小），可以跳过。
	localCopySame
	// localCopyDiffers: 云端更大，本地像半截文件，将重下。
	localCopyDiffers
	// localCopyLarger: 本地比云端大，保留本地。
	localCopyLarger
)

// label is the wording used by the run log for each verdict.
func (v localCopyVerdict) label() string {
	switch v {
	case localCopySame:
		return "已存在（同名同大小）"
	case localCopyDiffers:
		return "大小不符，将重下"
	case localCopyLarger:
		return "本地更大，保留（云端可能不是更新版本）"
	default:
		return "缺失"
	}
}

// judgeLocalCopy compares one cloud entry with the file on disk and returns
// the verdict plus the local file's size (0 when absent). compareSize is false
// for the default task settings (verify=name, refresh=missing), where an
// existing name is enough — exactly the behaviour before P0-4.
// A cloud entry without a size (Size<=0) cannot be compared at all, so an
// existing local file is accepted instead of being re-downloaded blindly.
//
// The comparison is deliberately one-directional: a local file that is LARGER
// than the cloud copy is kept. In practice that is what a hand-replaced
// higher-bitrate episode looks like, and the cloud "re-release turned out
// smaller" case is rare; refreshing on it would destroy the user's own file for
// good. A user who really wants the cloud copy to win still has
// local_download.overwrite (whole batch) as the escape hatch.
func judgeLocalCopy(root, rel string, cloudSize int64, compareSize bool) (localCopyVerdict, int64) {
	clean, ok := safeRelPath(rel)
	if !ok {
		// An unusable path is never satisfied by anything on disk; the
		// transfer reports it as a failure.
		return localCopyMissing, 0
	}
	info, err := os.Stat(filepath.Join(filepath.Clean(root), clean))
	if err != nil || info.IsDir() {
		return localCopyMissing, 0
	}
	if !compareSize || cloudSize <= 0 {
		return localCopySame, info.Size()
	}
	switch {
	case info.Size() == cloudSize:
		return localCopySame, info.Size()
	case cloudSize > info.Size():
		return localCopyDiffers, info.Size()
	default:
		return localCopyLarger, info.Size()
	}
}

// localVerdicts tallies judgeLocalCopy results for one batch so a run can log
// how many files were already complete, how many differ and how many are new.
type localVerdicts struct {
	Same    int
	Differs int
	Larger  int
	Missing int
}

func (v *localVerdicts) add(verdict localCopyVerdict) {
	switch verdict {
	case localCopySame:
		v.Same++
	case localCopyDiffers:
		v.Differs++
	case localCopyLarger:
		v.Larger++
	default:
		v.Missing++
	}
}

func (v *localVerdicts) merge(other localVerdicts) {
	v.Same += other.Same
	v.Differs += other.Differs
	v.Larger += other.Larger
	v.Missing += other.Missing
}

// line renders the tally for the run log. compareSize=false keeps the wording
// free of any size claim for tasks that never compare sizes.
func (v localVerdicts) line(compareSize bool) string {
	if !compareSize {
		return fmt.Sprintf("已存在 %d，缺失 %d", v.Same, v.Missing)
	}
	return fmt.Sprintf("%s %d，%s %d，%s %d，%s %d",
		localCopySame.label(), v.Same,
		localCopyDiffers.label(), v.Differs,
		localCopyLarger.label(), v.Larger,
		localCopyMissing.label(), v.Missing)
}

// overwriteNote keeps the log honest when the per-task switch re-downloads
// files that the judgment found complete.
func overwriteNote(overwrite bool) string {
	if overwrite {
		return "（覆盖设置：同名文件也重下）"
	}
	return ""
}

// filterLocalCopies keeps the items that still need a download, applying
// judgeLocalCopy per file. It is the single place where verify/refresh turn
// into a per-file decision, so the dry run cannot plan something the transfer
// then refuses to do. overwrite keeps today's "re-download everything"
// behaviour of the per-task switch.
func filterLocalCopies(root string, items []downloadItem, compareSize, overwrite bool) ([]downloadItem, localVerdicts) {
	var verdicts localVerdicts
	kept := make([]downloadItem, 0, len(items))
	for _, item := range items {
		verdict, _ := judgeLocalCopy(root, item.RelPath, item.Size, compareSize)
		verdicts.add(verdict)
		// An existing copy is only replaced when it looks incomplete (cloud
		// bigger) or when the batch-level overwrite switch says so; a larger
		// local file is kept on purpose (see judgeLocalCopy).
		if overwrite || (verdict != localCopySame && verdict != localCopyLarger) {
			item.Replace = overwrite || verdict == localCopyDiffers
			kept = append(kept, item)
		}
	}
	return kept, verdicts
}

// collectDownloadItems turns saved tree leaves into local download items,
// keeping paths relative to the task's save root. globalUnarchive is the
// plugins.auto_unarchive config section, or nil.
func collectDownloadItems(tree *quark.Tree, task *quark.Task, globalUnarchive json.RawMessage) []downloadItem {
	return collectTreeItems(tree, task, globalUnarchive, false)
}

// collectPlannedDownloadItems is collectDownloadItems for a drill run: nothing
// is transferred, so every leaf of this run's tree is Planned and the transfer
// list would be empty. Paths and sizes are already known from the share
// listing, so the local comparison is still exact — and it costs no extra
// Quark call.
func collectPlannedDownloadItems(tree *quark.Tree, task *quark.Task, globalUnarchive json.RawMessage) []downloadItem {
	return collectTreeItems(tree, task, globalUnarchive, true)
}

func collectTreeItems(tree *quark.Tree, task *quark.Task, globalUnarchive json.RawMessage, includePlanned bool) []downloadItem {
	prefix := strings.TrimSuffix(strings.TrimSpace(task.SavePath), "/")
	skipArchive := taskUnarchives(task, globalUnarchive)
	var items []downloadItem
	tree.Walk(func(node *quark.TreeNode, isRoot bool) {
		// Consumed entries were already replaced by unpacked files: their fids
		// are gone from the drive and would only fail the transfer with 404.
		if isRoot || node.Data.IsDir || node.Data.Consumed {
			return
		}
		if node.Data.Planned {
			// A planned node is what a drill run would transfer: its path and
			// size come from the share listing, but it has no destination fid
			// yet, so the fid filter below must not apply to it.
			if !includePlanned {
				return
			}
		} else if node.Data.FID == "" {
			return
		}
		if skipArchive && reArchiveFile.MatchString(node.Name) {
			return
		}
		rel := node.Data.Path
		if prefix != "" && strings.HasPrefix(rel, prefix) {
			rel = strings.TrimPrefix(rel, prefix)
		}
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			rel = node.Data.FileNameRe
		}
		items = append(items, downloadItem{RelPath: rel, FID: node.Data.FID, Size: node.Data.Size})
	})
	return items
}

// missingWalkBudget caps the cloud listing per run so a large save tree cannot
// serialize an unbounded number of Quark calls on the run's critical path. The
// walk stops at the budget; entries past it are reported and left for a manual
// check rather than being promised to a later run.
const missingWalkBudget = 4000

// collectMissingDownloads walks the task's cloud save path and keeps the
// files without a local copy, so a run also repairs gaps from earlier runs.
// Entries in skip (this run's transfers) are ignored: they are already
// queued with their final names.
func (s *Server) collectMissingDownloads(client *quark.Client, task *quark.Task, root string, overwrite bool, skip map[string]bool, logf func(string, ...any)) []downloadItem {
	items, _ := s.collectLocalCopies(client, task, root, overwrite, skip, logf)
	return items
}

// collectLocalCopies is collectMissingDownloads plus the verdict tally the run
// log needs. Every candidate goes through filterLocalCopies, the same decision
// the transfer path relies on.
func (s *Server) collectLocalCopies(client *quark.Client, task *quark.Task, root string, overwrite bool, skip map[string]bool, logf func(string, ...any)) ([]downloadItem, localVerdicts) {
	savepath := quark.NormalizePath(task.SavePath)
	if len(savepath) > 1 {
		savepath = strings.TrimRight(savepath, "/")
	}
	if savepath == "/" {
		return nil, localVerdicts{}
	}
	resolved, err := client.GetFids([]string{savepath})
	if err != nil {
		logf("✗ 读取云端保存目录失败，跳过本地补齐：%v", err)
		return nil, localVerdicts{}
	}
	rootFID := ""
	for _, item := range resolved {
		if item.FilePath == savepath && item.FID != "" {
			rootFID = item.FID
			break
		}
	}
	if rootFID == "" {
		logf("✗ 云端保存目录不存在，跳过本地补齐：%s", savepath)
		return nil, localVerdicts{}
	}

	var candidates []downloadItem
	visited := map[string]bool{}
	var visitLog []string
	walked := 0
	truncated := false
	var walk func(fid, prefix string, depth int)
	walk = func(fid, prefix string, depth int) {
		if fid == "" || depth > 16 || visited[fid] || truncated {
			return
		}
		if walked >= missingWalkBudget {
			truncated = true
			return
		}
		walked++
		visited[fid] = true
		visitLog = append(visitLog, fid)
		// LsDir used to return all pages atomically, so an error on a later
		// page dropped that directory's whole result. Keep the same boundary:
		// if the streaming walk fails, undo entries and visits from this call.
		mark := len(visitLog)
		startWalked, startTruncated, startCandidates := walked, truncated, len(candidates)
		more, err := client.LsDirEach(fid, func(entry quark.ShareFile) bool {
			if truncated {
				return false
			}
			rel := entry.FileName
			if prefix != "" {
				rel = prefix + "/" + entry.FileName
			}
			if entry.Dir {
				walk(entry.FID, rel, depth+1)
				// Stop paging at the file boundary that exhausted the budget.
				// If this directory has siblings left, LsDirEach reports them
				// through more without paying for another page.
				return !truncated && walked < missingWalkBudget
			}
			walked++
			if walked > missingWalkBudget {
				truncated = true
				return false
			}
			if entry.FID == "" || skip[entry.FID] {
				return walked < missingWalkBudget
			}
			candidates = append(candidates, downloadItem{RelPath: rel, FID: entry.FID, Size: entry.Size})
			return walked < missingWalkBudget
		})
		if err != nil {
			candidates = candidates[:startCandidates]
			walked = startWalked
			truncated = startTruncated
			for _, added := range visitLog[mark:] {
				delete(visited, added)
			}
			visitLog = visitLog[:mark]
			logf("✗ 读取云端目录失败 %s：%v", savepath+prefix, err)
			return
		}
		if more {
			truncated = true
		}
	}
	walk(rootFID, "", 0)
	if truncated {
		logf("⚠ 云端保存目录超过遍历上限（%d 条目），本次补齐只覆盖前面部分；目录过大时请手动核对本地文件：%s",
			missingWalkBudget, savepath)
	}
	items, verdicts := filterLocalCopies(root, candidates, task.ComparesSize(), overwrite)
	return items, verdicts
}

// enqueueTaskDownload queues the run's new files plus any cloud files that
// are still missing locally. It reports whether a job was created and how
// many files were queued; onFinish runs when that job reaches a terminal
// status. The snapshot carries both the download settings and the plugin
// config, which decides whether transferred archives are carriers only.
func (s *Server) enqueueTaskDownload(task *quark.Task, tree *quark.Tree, snapshot Snapshot, client *quark.Client, logf func(string, ...any), onFinish func(status string)) (bool, int) {
	return s.enqueueTaskDownloadFiltered(task, tree, snapshot, client, logf, onFinish, nil)
}

func (s *Server) enqueueTaskDownloadFiltered(task *quark.Task, tree *quark.Tree, snapshot Snapshot, client *quark.Client, logf func(string, ...any), onFinish func(status string), include func(downloadItem) bool) (bool, int) {
	settings := snapshot.Download
	if task.LocalDownload == nil || !task.LocalDownload.Enable {
		return false, 0
	}
	root := strings.TrimSpace(task.LocalDownload.Dir)
	if root == "" {
		root = settings.Dir
	}
	if root == "" {
		logf("⚠ 已开启本地下载，但未配置下载目录")
		return false, 0
	}
	if message := localRootValidator(root); message != "" {
		logf("✗ 本地下载目录无效：%s", message)
		return false, 0
	}
	if message := checkStorageMounted(root); message != "" {
		logf("✗ 本地下载目录不可用：%s", message)
		return false, 0
	}
	overwrite := task.LocalDownload.Overwrite
	policy := s.downloads.currentDownloadPolicy()
	scanOverwrite := overwrite || policy.SameName == "overwrite"
	compareSize := task.ComparesSize()
	var items []downloadItem
	var verdicts localVerdicts
	// The cloud diff below only sees this run's transfers. Comparing the
	// whole save path with local files also repairs gaps left by earlier
	// runs that transferred but never reached the NAS. Entries in skip are
	// this run's transfers: their fids are already accounted for.
	skip := map[string]bool{}
	if tree != nil {
		items = collectDownloadItems(tree, task, snapshot.Plugins["auto_unarchive"])
		for _, item := range items {
			skip[item.FID] = true
		}
		// With size checking on, this run's transfers meet the same judgment
		// as the repair walk below: a same-size copy already on disk is up to
		// date and is not fetched again. The defaults keep the old flow, where
		// the transfer decides by name.
		if compareSize || scanOverwrite {
			items, verdicts = filterLocalCopies(root, items, compareSize, scanOverwrite)
		}
	}
	missing, missingVerdicts := s.collectLocalCopies(client, task, root, scanOverwrite, skip, logf)
	verdicts.merge(missingVerdicts)
	logf("本地增量：本次新增 %d，云端已有但本地缺失 %d", len(items), len(missing))
	logf("本地比对：%s%s", verdicts.line(compareSize), overwriteNote(overwrite))
	items = append(items, missing...)
	if include != nil {
		kept := items[:0]
		for _, item := range items {
			if include(item) {
				kept = append(kept, item)
			}
		}
		if filtered := len(items) - len(kept); filtered > 0 {
			logf("按跳过集过滤 %d 项", filtered)
		}
		items = kept
	}
	if len(items) == 0 {
		logf("⚠ 已开启本地下载：云端与本地都已是最新，无需下载")
		return false, 0
	}
	// The batch only carries files that still need a local copy, so the
	// per-file "replace" decision was already made above: Overwrite tells the
	// transfer not to skip those by name again (that is what the per-task
	// switch used to do for the whole batch).
	jobOverwrite := overwrite
	job := &downloadJob{
		TaskName:    task.TaskName,
		Root:        root,
		Items:       items,
		Concurrency: settings.Concurrency,
		MinFreeGB:   settings.MinFreeGB,
		Overwrite:   jobOverwrite,
		Client:      client,
		OnFinish:    onFinish,
		Priority:    task.Priority,
	}
	// Byte progress is only meaningful when every item carries its size.
	complete := true
	for _, item := range items {
		if item.Size <= 0 {
			complete = false
			break
		}
		job.TotalBytes += item.Size
	}
	if !complete {
		job.TotalBytes = 0
	}
	id := s.downloads.Enqueue(job)
	// The queue drops files another unfinished batch already owns. Report what
	// really went in, so the run summary adds up ("12 集只下 9 集" must show 9).
	queued := job.view().Total
	if id == "" {
		logf("（本次没有新增：全部已在队列或被其它批次处理）")
		return false, 0
	}
	if queued != len(items) {
		logf("本地队列去重：%d 个文件已在其它批次中，本次实际入队 %d", len(items)-queued, queued)
	}
	logf("⬇ 已加入本地下载队列：%d 个文件 → %s（%s）", queued, root, id)
	return true, queued
}
