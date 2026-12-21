package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"qas-poc/quark"
)

// ---------- upgrade (P2-1) ----------
//
// POST /api/tasks/{index}/upgrade re-fetches selected episodes from another
// share, using the task at index as the template (savepath, naming rules,
// plugins, local download settings) with local_download.overwrite=true.
//
// It is deliberately built on the existing "temporary task" run path (/api/run
// with the `task` field): the temporary task is never stored, so neither the
// task list nor config.json is touched, and there is exactly one runner.

// upgradeStrategyMaxBitrate is accepted by the schema but not implemented yet:
// comparing bitrates needs the P2-2 probe index, and pretending otherwise would
// silently pick a random copy.
const upgradeStrategyMaxBitrate = "max_bitrate"

func (s *Server) handleTaskUpgrade(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "任务序号无效")
		return
	}
	var request struct {
		ShareURL string `json:"shareurl"`
		Episodes string `json:"episodes"`
		Strategy string `json:"strategy"`
		// Replace switches the temporary task to resave: an episode that already
		// exists in the destination is deleted and fetched again, instead of
		// being skipped. It requires an explicit episodes list.
		Replace bool `json:"replace"`
		Confirm bool `json:"confirm"`
	}
	// An empty body means "all defaults", which then fails on the missing
	// confirm with a message that says what to send, not on a parse error.
	if err := decodeJSON(r, &request); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strategy := strings.TrimSpace(request.Strategy); strategy != "" {
		if strategy != upgradeStrategyMaxBitrate {
			writeError(w, http.StatusBadRequest, upgradeStrategyMessage(strategy))
			return
		}
		// max_bitrate 是唯一合法的非空取值，但本波没有 probe 索引可用，所以明说
		// 不支持，而不是挑一条分享假装是"最大码率"。
		writeError(w, http.StatusBadRequest, "strategy=max_bitrate 需要 probe 索引（P2-2 未实现），请改用 episodes 精确指定要替换的集")
		return
	}
	if !request.Confirm {
		writeError(w, http.StatusBadRequest, "upgrade 会真正转存并覆盖本地同名文件，请传 confirm=true")
		return
	}

	snapshot := s.store.Snapshot()
	if index < 0 || index >= len(snapshot.Tasks) {
		writeError(w, http.StatusBadRequest, "任务序号无效")
		return
	}
	template := snapshot.Tasks[index]
	if template.Archived() {
		writeError(w, http.StatusBadRequest, "任务已归档，请先取消归档再操作")
		return
	}
	if template.DownloadOnly {
		writeError(w, http.StatusBadRequest, "仅下载任务没有分享链接，不能 upgrade")
		return
	}

	task, err := upgradeTaskFromTemplate(template)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("复制任务模板失败: %v", err))
		return
	}
	if shareurl := strings.TrimSpace(request.ShareURL); shareurl != "" {
		task.ShareURL = shareurl
	}
	if task.ShareURL == "" {
		writeError(w, http.StatusBadRequest, "任务本身没有分享链接，请在请求里给 shareurl")
		return
	}
	if episodes := strings.TrimSpace(request.Episodes); episodes != "" {
		task.Episodes = episodes
	}
	if request.Replace && strings.TrimSpace(request.Episodes) == "" {
		// 没有集号就等于"把目标目录里所有命中 pattern 的旧文件全删了再存一遍"，
		// 这不是升级，是重洗整库，必须由调用方显式列出集号。
		writeError(w, http.StatusBadRequest, "replace=true 必须显式指定 episodes，否则会把整库重存")
		return
	}
	// 模板自己的 resave 不继承：升级是否替换旧集由本次请求决定。
	task.Resave = request.Replace
	if err := validateTask(&task); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	client, err := s.client()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 计划数：先用同一份临时任务演练一遍（不写网盘、不进任务表）。这样请求
	// 能当场回答"这次要换几集"，分享已失效也会立刻报错，而不是起一个跑完
	// 才发现没东西可做的运行。
	plan, err := planUpgrade(client, snapshot, task)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("无法规划本次升级: %s", apiMessage(err)))
		return
	}

	// 回显用的是启动前编码好的 JSON：运行一开始，后台就会改写这份临时任务
	// （合并插件默认值、标记封锁等），不能和运行 goroutine 抢同一份数据。
	taskView, err := json.Marshal(&task)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("编码临时任务失败: %v", err))
		return
	}
	run, err := s.startRun(runSpec{Label: "升级 · " + task.TaskName, Write: true, Inline: &task})
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"run_id":  run.ID,
		"planned": plan.Files,
		"replace": task.Resave,
		// 演练计划里"先删旧再重存"的那几行，按运行日志的原话回给调用方。
		"plan":     plan.lines(),
		"replaces": plan.Replaces,
		"episodes": task.Episodes,
		// 临时任务原样回显：调用方要看得到 overwrite 与 episodes 真的生效了，
		// 而它不会出现在任务列表里。
		"task": json.RawMessage(taskView),
	})
}

// upgradeStrategyMessage names the two accepted values for a wrong strategy.
func upgradeStrategyMessage(strategy string) string {
	return fmt.Sprintf("strategy 只支持空或 %q（当前为 %q）；本波不实现码率比较", upgradeStrategyMaxBitrate, strategy)
}

// upgradeTaskFromTemplate copies the stored task and rewrites the fields an
// immediate upgrade must not inherit: its own share ban, its schedule (an
// expired end date would skip the run), the start fid and the subdirectory
// rules (they point at the old share). The destination, naming rules, plugin
// config and local download settings stay, and overwrite is forced on.
func upgradeTaskFromTemplate(template *quark.Task) (quark.Task, error) {
	raw, err := json.Marshal(template)
	if err != nil {
		return quark.Task{}, err
	}
	var task quark.Task
	if err := json.Unmarshal(raw, &task); err != nil {
		return quark.Task{}, err
	}
	task.ClearSchedule()
	task.Mode = ""
	task.OnceDoneAt = ""
	task.DownloadOnly = false
	task.ShareURLBan = ""
	task.StartFID = ""
	task.UpdateSubdir = ""
	task.UpdateSubdirResaveMode = false
	task.RemoveFields("mode", "once_done_at", "shareurl_ban", "startfid", "update_subdir")
	if task.LocalDownload == nil {
		task.LocalDownload = &quark.TaskDownload{}
	}
	task.LocalDownload.Overwrite = true
	return task, nil
}

// upgradePlan is what the drilled run says it would do.
type upgradePlan struct {
	// Files is the number of leaves the run would transfer.
	Files int
	// Replaces names the destination files it would delete and fetch again.
	Replaces []string
}

// lines renders the replacements the way the drill logs them.
func (p upgradePlan) lines() []string {
	out := make([]string, 0, len(p.Replaces))
	for _, name := range p.Replaces {
		out = append(out, "（演练）将删除并重存 "+name)
	}
	return out
}

// planUpgrade drills the temporary task so the endpoint can report the plan
// size. It reuses the pipeline as-is (no second runner) and writes no log.
func planUpgrade(client *quark.Client, snapshot Snapshot, task quark.Task) (upgradePlan, error) {
	plan := task
	runner := quark.NewRunner(client, snapshot.Magic)
	runner.DryRun = true
	runner.CreateDirs = false
	runner.Out = io.Discard
	runner.Now = time.Now
	tree, err := runner.DoSaveTask(&plan)
	if err != nil {
		return upgradePlan{}, err
	}
	if plan.ShareURLBan != "" {
		return upgradePlan{}, errors.New(plan.ShareURLBan)
	}
	return upgradePlan{Files: countPlanLeaves(tree), Replaces: runner.Replacements}, nil
}

// countPlanLeaves counts the files a drilled run would transfer: directories are
// carriers, not files.
func countPlanLeaves(tree *quark.Tree) int {
	if tree == nil {
		return 0
	}
	count := 0
	tree.Walk(func(node *quark.TreeNode, isRoot bool) {
		if !isRoot && !node.Data.IsDir {
			count++
		}
	})
	return count
}
