package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"qas-poc/notify"
	"qas-poc/plugins"
	"qas-poc/quark"
	"qas-poc/signin"
)

// runnableTask reports whether a manual run should include the task. One-shot
// tasks ignore the weekday and end date: the operator triggers them by hand,
// so a leftover schedule from the task they were converted from must not skip
// the run.
func runnableTask(task *quark.Task, now time.Time) (bool, error) {
	if task.Archived() {
		return false, nil
	}
	if task.IsOnce() {
		return true, nil
	}
	return task.IsScheduled(now)
}

// executeRun is the goroutine body behind /api/run, /api/sign and the scheduler.
func (s *Server) executeRun(run *Run, spec runSpec) error {
	started := time.Now()
	out := run.Writer()
	logf := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }

	snapshot := s.store.Snapshot()
	if len(snapshot.Cookies) == 0 {
		return errors.New("未配置 Cookie，请先在设置中填写")
	}
	write := spec.Write
	indices := spec.Indices
	if len(spec.TaskIDs) > 0 {
		resolved, err := resolveRunTaskIDs(snapshot.Tasks, spec.TaskIDs)
		if err != nil {
			return err
		}
		indices = resolved
	}

	logf("===============程序开始===============")
	logf("⏰ 执行时间: %s", started.Format("2006-01-02 15:04:05"))
	logf("")

	var collected []string
	if spec.SignOnly || (write && len(indices) == 0 && spec.Inline == nil) {
		logf("===============签到任务===============")
		accounts := make([]*quark.Client, 0, len(snapshot.Cookies))
		for _, cookie := range snapshot.Cookies {
			accounts = append(accounts, s.clientFor(cookie))
		}
		results := signin.Run(accounts, signin.Options{
			Out:        out,
			Collect:    func(text string) { collected = append(collected, text) },
			SignNotify: snapshot.Push.SignNotifyEnabled(),
		})
		signed := 0
		for _, result := range results {
			if result.Signed {
				signed++
			}
		}
		logf("签到账号 %d 个，新签 %d 个", len(results), signed)
		logf("")
	}
	if spec.SignOnly {
		s.sendNotifications(out, snapshot.Push, nil, collected)
		logf("===============程序结束===============")
		return nil
	}

	selected := indices
	if len(selected) == 0 && spec.Inline == nil {
		for index, task := range snapshot.Tasks {
			// Finished one-shot tasks stay in the list as a record but are
			// not part of "run everything" anymore; disabled tasks leave the
			// schedule but stay runnable by hand; archived tasks are read-only.
			if task.OnceFinished() || task.Disabled || task.Archived() {
				continue
			}
			selected = append(selected, index)
		}
	}

	type runJob struct {
		index int
		task  *quark.Task
	}
	var jobs []runJob
	if spec.Inline != nil {
		jobs = []runJob{{index: -1, task: spec.Inline}}
	} else {
		for _, index := range selected {
			if index >= 0 && index < len(snapshot.Tasks) {
				jobs = append(jobs, runJob{index: index, task: snapshot.Tasks[index]})
			}
		}
	}

	client := s.clientFor(snapshot.Cookies[0])
	runner := quark.NewRunner(client, snapshot.Magic)
	runner.DryRun = !write
	runner.CreateDirs = write
	runner.Out = out
	runner.Now = time.Now

	pluginHTTP := &http.Client{Timeout: 15 * time.Second}
	pluginLog := func(format string, args ...any) { logf(format, args...) }
	pluginList := plugins.Filter(
		plugins.Build(snapshot.Plugins, plugins.Deps{HTTP: pluginHTTP, Log: pluginLog}),
		os.Getenv("PLUGIN_FLAGS"),
	)
	activePlugins := 0
	for _, plugin := range pluginList {
		if plugin.Active() {
			activePlugins++
		}
	}
	if len(pluginList) > 0 {
		logf("🧩 插件：启用 %d/%d", activePlugins, len(pluginList))
	}
	if write {
		logf("模式：执行（会真正转存与改名）")
	} else {
		logf("模式：演练（不会写入网盘）")
	}
	// 事件告警：download_done / download_failed / disk_low 由队列在批次终结时发
	// （download_queue.go 的 raiseEvent），task_failed 在本循环里逐任务发。
	// push_config.events 决定哪些事件真的推送；演练不推送任何事件。
	var alerts *notify.Emitter
	if write {
		// 按本次运行的配置重挂一次：队列只刷新同一个 emitter 的配置（见 alerts.go），
		// 所以不会变成两份 emitter 各推一次。
		alerts = s.attachEventAlerts()
		logf("🔔 事件告警：%s", strings.Join(snapshot.Push.EnabledEvents(), "、"))
	}
	if spec.Inline != nil {
		logf("临时任务：执行后不写入任务列表")
	}

	var runTasks []*quark.Task
	for _, job := range jobs {
		// Download-only tasks have no cloud destination to pre-create.
		if job.task.DownloadOnly || job.task.Watch != nil {
			continue
		}
		runTasks = append(runTasks, job.task)
	}
	if err := runner.UpdateSavepathFID(runTasks); err != nil {
		logf("✗ 预解析保存目录失败: %v", err)
	}

	stats := map[string]int{}
	additions := map[int]json.RawMessage{}
	completed := map[int]bool{}
	saved := 0
	executed := 0
	// Tasks that hit their own error: the run as a whole still "finishes", but
	// the UI must not present that as success.
	failedTasks := 0
	// task_failed 是单任务级事件：运行摘要照样推，但用户不必等摘要才知道哪个
	// 任务挂了。去重键带本次运行 ID，一个任务在一次运行里只发一条。
	taskFailed := func(task *quark.Task, reason string) {
		failedTasks++
		if !write || task == nil {
			return
		}
		raiseTaskFailed(alerts, run, task.TaskName, reason)
	}
	for position, job := range jobs {
		index := job.index
		task := job.task
		logf("")
		logf("#%d------------------", position+1)
		logf("任务名称: %s", task.TaskName)
		if task.Watch != nil {
			logf("任务类型: 追更")
			logf("片名: %s / 年份: %s / 目标目录: %s",
				task.Watch.EffectiveTitle(task.TaskName), task.Watch.Year, task.SavePath)
		} else if task.DownloadOnly {
			logf("任务类型: 仅下载（网盘目录 → 本地）")
			logf("网盘源目录: %s", task.SavePath)
		} else {
			logf("分享链接: %s", task.ShareURL)
			logf("保存路径: %s", task.SavePath)
		}
		if task.Watch == nil && task.Pattern != "" {
			logf("正则匹配: %s", task.Pattern)
		}
		if task.Watch == nil && task.Replace != "" {
			logf("正则替换: %s", task.Replace)
		}
		if task.Watch == nil && task.UpdateSubdir != "" {
			logf("更子目录: %s", task.UpdateSubdir)
		}
		if task.HasRunWeek() {
			logf("运行星期: %v", task.RunWeek)
		}
		if len(task.RunTime) > 0 {
			logf("运行时间: %s", strings.Join(task.RunTime, "、"))
		}
		if task.IsOnce() {
			logf("运行方式: 单次")
		}
		if task.EndDate != "" {
			logf("截止日期: %s", task.EndDate)
		}
		if task.Watch == nil && task.ShareURLBan != "" {
			logf("《%s》：%s", task.TaskName, task.ShareURLBan)
			continue
		}

		scheduled, err := runnableTask(task, time.Now())
		if err != nil {
			logf("✗ 任务周期解析失败: %v", err)
			taskFailed(task, fmt.Sprintf("任务周期解析失败: %v", err))
			continue
		}
		if !scheduled {
			logf("任务不在运行周期内，跳过")
			continue
		}
		executed++
		// 失败判定用两类信号叠加：显式错误（err/新失效/仅下载配置问题）直接计数；
		// pipeline 容错继续的场景（转存失败后兜底、目录 fid 缺失）靠 ❌/✗ 日志标记扫描。
		markerLine := run.LineCount()
		counted := false

		// A one-shot task finishes when its download job finishes; one that
		// needs no download is done as soon as the transfer succeeded.
		// Failures and bans keep it runnable.
		finishOnce := func(queued bool) {
			if !write || index < 0 || !task.IsOnce() || task.OnceFinished() ||
				(task.Watch == nil && task.ShareURLBan != "") {
				return
			}
			if !queued {
				completed[index] = true
			}
		}
		var onDownloadDone func(string)
		// 临时任务不在任务列表里；装了回调会按重名误标已有的一次性任务。
		if write && index >= 0 && task.IsOnce() && !task.OnceFinished() {
			onDownloadDone = s.onceDoneCallback(task)
		}

		if task.Watch != nil {
			taskWrite := watchTaskWrite(write, spec.Scheduled, task.Watch)
			if write && !taskWrite {
				logf("自动转存关闭：本次只预览（手动运行或打开自动转存后才会转存）")
			}
			result := s.executeWatchTask(
				run, task, index, snapshot, client, taskWrite, logf, onDownloadDone,
			)
			if taskWrite {
				saved += result.Saved
			} else {
				saved += result.Planned
			}
			watchFailed := result.Failed || (taskWrite && run.HasErrorSince(markerLine))
			if watchFailed {
				taskFailed(task, "追更执行出现错误，详见运行日志")
			}
			if taskWrite && !watchFailed {
				finishOnce(!result.Queued)
			}
			continue
		}

		// 仅下载任务：savepath 是网盘源目录，跳过转存与插件，直接做云端 → 本地增量。
		if task.DownloadOnly {
			if task.LocalDownload == nil {
				logf("✗ 仅下载任务缺少「下载到 NAS」配置")
				taskFailed(task, "仅下载任务缺少「下载到 NAS」配置")
				continue
			}
			root := strings.TrimSpace(task.LocalDownload.Dir)
			if root == "" {
				root = snapshot.Download.Dir
			}
			overwrite := task.LocalDownload.Overwrite
			if write {
				if message := localRootValidator(root); message != "" {
					logf("✗ 本地下载目录无效：%s", message)
					taskFailed(task, "本地下载目录无效："+message)
					continue
				}
				queued, count := s.enqueueTaskDownload(task, nil, snapshot, client, logf, onDownloadDone)
				stats[task.TaskName] = count
				saved += count
				if !counted && run.HasErrorSince(markerLine) {
					// 云端目录读取失败等 pipeline 级 ❌：任务没有完成同步。
					taskFailed(task, "云端目录读取失败，任务没有完成同步")
				}
				finishOnce(queued)
				continue
			}
			if message := localRootValidator(root); message != "" {
				logf("✗ 本地下载目录无效：%s", message)
				continue
			}
			// The dry run uses the same three-way judgment as the real run, so
			// the plan it prints is what the transfer will actually do.
			items, verdicts := s.collectLocalCopies(client, task, root, overwrite, nil, logf)
			logf("（演练）本地比对：%s", verdicts.line(task.ComparesSize()))
			logf("（演练）计划下载 %d 个文件 → %s", len(items), root)
			saved += len(items)
			continue
		}

		tree, err := runner.DoSaveTask(task)
		if err != nil {
			logf("✗ 任务失败: %v", err)
			taskFailed(task, fmt.Sprintf("任务失败: %v", err))
			counted = true
			continue
		}
		if task.ShareURLBan != "" && (index < 0 || task.ShareURLBan != snapshot.Tasks[index].ShareURLBan) {
			// 本次运行发现分享失效：任务没有完成转存，计入失败数。
			taskFailed(task, task.ShareURLBan)
			counted = true
			if write && index >= 0 {
				// 立即落盘，运行过程被打断时封锁标记也不会丢。
				if err := s.store.ApplyRunResults(map[int]string{index: task.ShareURLBan}, nil, nil); err != nil {
					logf("✗ 回写封锁标记失败: %v", err)
				}
			}
		}
		if err := task.MergePluginDefaults(pluginList); err != nil {
			logf("✗ 合并插件默认配置失败: %v", err)
		}
		if write && index >= 0 && len(task.Addition) > 0 {
			additions[index] = task.Addition
		}
		if tree == nil || tree.Size() == 0 {
			// Nothing new in the cloud, but the NAS may still be missing
			// files from earlier runs.
			queued := false
			if write {
				queued, _ = s.enqueueTaskDownload(task, nil, snapshot, client, logf, onDownloadDone)
			}
			if !counted && run.HasErrorSince(markerLine) {
				// pipeline 容错继续了（转存失败兜底、目录缺失），但任务没转成。
				taskFailed(task, "执行过程中出现错误，详见运行日志")
			}
			finishOnce(queued)
			continue
		}
		count := countSavedFiles(tree)
		if write {
			stats[task.TaskName] = count
		}
		saved += count
		if !write {
			logDryRunLocalCopies(task, tree, snapshot, logf)
			logf("（演练）跳过插件执行")
			continue
		}
		if activePlugins > 0 {
			quark.RunTaskPlugins(task, pluginList, &quark.PluginEnv{
				Account:     client,
				Tree:        tree,
				SavepathFID: runner.SavepathFID(),
				Log:         pluginLog,
				HTTP:        pluginHTTP,
			})
		}
		queued, _ := s.enqueueTaskDownload(task, tree, snapshot, client, logf, onDownloadDone)
		if !counted && run.HasErrorSince(markerLine) {
			taskFailed(task, "执行过程中出现错误，详见运行日志")
		}
		finishOnce(queued)
	}

	run.SetFailed(failedTasks)
	if write {
		run.setStats(stats)
		if spec.Inline == nil {
			if err := s.store.ApplyRunResults(nil, additions, completed); err != nil {
				logf("✗ 回写配置失败: %v", err)
			}
		}
	}

	logf("")
	logf("===============结果===============")
	logf("执行 %d 个任务，%d 个文件%s", executed, saved, map[bool]string{true: "已转存", false: "待转存（演练）"}[write])
	logf("😃 运行时长: %.2fs", time.Since(started).Seconds())

	messages := append(collected, runner.Notifications...)
	// 运行摘要推送：即使本次没有任何更新/失败事件，正式运行结束也推一条
	// 执行结果，让「任务跑完了」本身可感知；QUARK_RUN_NOTIFY=false 可关闭。
	if write && executed > 0 && snapshot.Push.RunNotifyEnabled() {
		summary := fmt.Sprintf("执行 %d 个任务，%d 个文件已转存", executed, saved)
		if failedTasks > 0 {
			summary += fmt.Sprintf("，%d 个任务失败", failedTasks)
		}
		summary += fmt.Sprintf("\n运行时长: %.2fs", time.Since(started).Seconds())
		messages = append([]string{summary}, messages...)
	}
	// 本次运行期间排队的事件（如 task_failed）从批处理缓冲里取出，和运行摘要
	// 合并成一条推送；没被取走的下载完成/失败等事件由批处理定时器合并发送。
	var pending []notify.BatchItem
	if write && alerts != nil {
		pending = alerts.Drain()
	}
	if len(messages) > 0 || len(pending) > 0 {
		if write {
			s.sendNotifications(out, snapshot.Push, pending, messages)
		} else if len(messages) > 0 {
			logf("（演练）跳过推送：%d 条通知", len(messages))
		}
	}
	return nil
}

// onceDoneCallback returns the download completion hook for a one-shot task.
// Only a finished transfer completes it; canceled, failed and paused jobs stay
// runnable so the local copy is retried.
func (s *Server) onceDoneCallback(task *quark.Task) func(string) {
	return func(status string) {
		if status != "done" {
			return
		}
		var err error
		if task.ID != "" {
			err = s.store.MarkOnceDoneID(task.ID)
		} else {
			err = s.store.MarkOnceDone(task.TaskName)
		}
		if err != nil {
			s.logger.Printf("标记单次任务完成失败: %v", err)
		}
	}
}

// raiseTaskFailed pushes the single-task failure event. The dedup key carries
// the run id, so one task raises one alert per run even when several failure
// signals point at the same task.
func raiseTaskFailed(alerts *notify.Emitter, run *Run, taskName, reason string) {
	if taskName == "" {
		return
	}
	key := "task:" + taskName
	if run != nil {
		key = "task:" + run.ID + ":" + taskName
	}
	if strings.TrimSpace(reason) == "" {
		reason = "未知原因，详见运行日志"
	}
	alerts.Emit(context.Background(), notify.EventTaskFailed, key,
		fmt.Sprintf("任务：%s\n原因：%s", taskName, reason))
}

// sendNotifications pushes the aggregated run summary merged with any events
// that were still buffered during the run (pending); failures stay in the run
// log and never abort the transfer.
func (s *Server) sendNotifications(out io.Writer, cfg notify.Config, pending []notify.BatchItem, messages []string) {
	body := strings.TrimSpace(strings.Join(messages, "\n"))
	items := make([]notify.BatchItem, 0, len(pending)+1)
	if body != "" {
		items = append(items, notify.BatchItem{Title: notify.TitlePrefix, Content: body})
	}
	items = append(items, pending...)
	if len(items) == 0 {
		return
	}
	title, content := notify.MergeBatch(items)
	logf := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	logf("===============推送通知===============")
	results := notify.New(out).Send(context.Background(), cfg, title, content)
	if summary := notify.Summarize(results); summary != "" {
		logf("%s", summary)
	}
	logf("")
}

// countSavedFiles counts leaves in the saved tree (dry-run nodes included).
func countSavedFiles(tree *quark.Tree) int {
	count := 0
	tree.Walk(func(node *quark.TreeNode, isRoot bool) {
		if !isRoot && !node.Data.IsDir {
			count++
		}
	})
	return count
}

// logDryRunLocalCopies prints how this run's transfers compare with the NAS so
// a drill run shows which files would be re-downloaded and why. It only stats
// local files and reads the tree the run already built (a dry-run tree leaf is
// Planned, and its path and size come from the share listing), so this adds no
// Quark call. Tasks without "download to NAS" have nothing to compare.
func logDryRunLocalCopies(task *quark.Task, tree *quark.Tree, snapshot Snapshot, logf func(string, ...any)) {
	if task == nil || tree == nil || task.LocalDownload == nil || !task.LocalDownload.Enable {
		return
	}
	root := strings.TrimSpace(task.LocalDownload.Dir)
	if root == "" {
		root = snapshot.Download.Dir
	}
	if root == "" || localRootValidator(root) != "" {
		return
	}
	overwrite := task.LocalDownload.Overwrite
	items, verdicts := filterLocalCopies(root,
		collectPlannedDownloadItems(tree, task, snapshot.Plugins["auto_unarchive"]),
		task.ComparesSize(), overwrite)
	logf("（演练）本地比对：%s%s", verdicts.line(task.ComparesSize()), overwriteNote(overwrite))
	logf("（演练）计划下载 %d 个文件 → %s", len(items), root)
}
