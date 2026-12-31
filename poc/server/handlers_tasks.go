package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"qas-poc/plugins"
	"qas-poc/quark"
)

// ---------- tasks ----------

func (s *Server) pluginTaskDefaults() map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, plugin := range plugins.Build(nil, plugins.Deps{}) {
		if defaults := plugin.TaskDefaults(); defaults != nil {
			out[plugin.Name()] = defaults
		}
	}
	return out
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	snapshot := s.store.Snapshot()
	now := time.Now()
	stats := s.taskStats.all()
	views := make([]map[string]any, 0, len(snapshot.Tasks))
	for index, task := range snapshot.Tasks {
		view := taskView(index, task, now, snapshot.Crontab, stats, snapshot.Magic)
		if task.Watch != nil {
			view["watch_state"] = s.watchState.Summary(task.ID)
		}
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"tasks":                views,
			"task_plugins_default": s.pluginTaskDefaults(),
			"plugin_status":        plugins.Configured(snapshot.Plugins),
			"version":              s.opts.Version,
			"crontab":              snapshot.Crontab,
			"running":              s.runs.ActiveID(),
		},
	})
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	task, err := readTask(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateTask(task); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	task.OnceDoneAt = ""
	task.ID = ""
	s.watchIdentityMu.Lock()
	err = s.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		return append(tasks, task), nil
	})
	if err == nil && task.Watch != nil {
		s.watchState.SyncIdentity(task.ID, "", task.Watch.EffectiveIdentity(task.TaskName))
	}
	s.watchIdentityMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.logger.Printf("新增任务: %s", task.TaskName)
	s.respondTasks(w)
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "任务序号无效")
		return
	}
	task, err := readTask(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateTask(task); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	oldID, oldIdentity, newIdentity := "", "", ""
	s.watchIdentityMu.Lock()
	err = s.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		if index < 0 || index >= len(tasks) {
			return nil, errors.New("任务不存在")
		}
		previous := tasks[index]
		oldID = previous.ID
		if previous.Watch != nil {
			oldIdentity = previous.Watch.EffectiveIdentity(previous.TaskName)
		}
		// 归档是只读状态：只能通过 /archive 取消归档，不能带着改动直接保存。
		if previous.Archived() {
			return nil, errors.New("任务已归档，请先取消归档再编辑")
		}
		if task.ID != "" && task.ID != previous.ID {
			return nil, errors.New("追更任务 id 不可修改")
		}
		task.ID = previous.ID
		// Editing a finished one-shot task gives it a new run, so the
		// completion mark only survives an unchanged save.
		if task.IsOnce() && sameTaskContent(previous, task) {
			task.OnceDoneAt = previous.OnceDoneAt
		} else {
			task.OnceDoneAt = ""
		}
		if task.Watch != nil {
			newIdentity = task.Watch.EffectiveIdentity(task.TaskName)
		}
		tasks[index] = task
		return tasks, nil
	})
	if err == nil && oldID != "" {
		s.watchState.SyncIdentity(oldID, oldIdentity, newIdentity)
	}
	s.watchIdentityMu.Unlock()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.logger.Printf("更新任务: %s", task.TaskName)
	s.respondTasks(w)
}

// handleArchiveTask toggles the archived mark. Archiving is a pure state
// switch: it never edits the task, and the read-only guard on update/run is
// lifted by unarchiving here.
func (s *Server) handleArchiveTask(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "任务序号无效")
		return
	}
	var request struct {
		Archived *bool `json:"archived"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if request.Archived == nil {
		writeError(w, http.StatusBadRequest, "缺少 archived 字段")
		return
	}
	archived := *request.Archived
	err = s.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		if index < 0 || index >= len(tasks) {
			return nil, errors.New("任务不存在")
		}
		task := tasks[index]
		if archived {
			if !task.Archived() {
				task.ArchivedAt = time.Now().Format(time.RFC3339)
			}
		} else {
			task.ArchivedAt = ""
		}
		s.logger.Printf("%s任务: %s", map[bool]string{true: "归档", false: "取消归档"}[archived], task.TaskName)
		return tasks, nil
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.respondTasks(w)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "任务序号无效")
		return
	}
	s.watchIdentityMu.Lock()
	err = s.store.MutateTasks(func(tasks []*quark.Task) ([]*quark.Task, error) {
		if index < 0 || index >= len(tasks) {
			return nil, errors.New("任务不存在")
		}
		name := tasks[index].TaskName
		s.logger.Printf("删除任务: %s", name)
		return append(tasks[:index], tasks[index+1:]...), nil
	})
	s.watchIdentityMu.Unlock()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.respondTasks(w)
}

func (s *Server) respondTasks(w http.ResponseWriter) {
	if err := s.scheduler.Reload(); err != nil {
		s.logger.Printf("调度器重载失败: %v", err)
	}
	snapshot := s.store.Snapshot()
	now := time.Now()
	stats := s.taskStats.all()
	views := make([]map[string]any, 0, len(snapshot.Tasks))
	for index, task := range snapshot.Tasks {
		view := taskView(index, task, now, snapshot.Crontab, stats, snapshot.Magic)
		if task.Watch != nil {
			view["watch_state"] = s.watchState.Summary(task.ID)
		}
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"tasks": views}})
}

// sameTaskContent compares every field except the one-shot completion mark.
func sameTaskContent(a, b *quark.Task) bool {
	left, right := cloneTask(a), cloneTask(b)
	left.OnceDoneAt = ""
	right.OnceDoneAt = ""
	return reflect.DeepEqual(taskFields(left), taskFields(right))
}

func taskFields(task *quark.Task) any {
	raw, err := json.Marshal(task)
	if err != nil {
		return nil
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func readTask(r *http.Request) (*quark.Task, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Task json.RawMessage `json:"task"`
	}
	raw := body
	if err := json.Unmarshal(body, &envelope); err == nil && len(envelope.Task) > 0 {
		raw = envelope.Task
	}
	var task quark.Task
	if err := json.Unmarshal(raw, &task); err != nil {
		return nil, fmt.Errorf("任务格式错误: %w", err)
	}
	task.StripDerivedFields()
	task.SavePath = quark.NormalizePath(task.SavePath)
	task.NormalizeMode()
	return &task, nil
}

func validateTask(task *quark.Task) error {
	if task.ArchivedAt != "" {
		// 归档标记只由 POST /api/tasks/{index}/archive 维护。静默清掉会让调用方
		// 以为归档成功，直接报错更不容易误导。
		return errors.New("archived_at 不能通过新建、编辑或临时任务传入：已归档状态由归档接口维护（POST /api/tasks/{index}/archive）")
	}
	if strings.TrimSpace(task.TaskName) == "" &&
		(task.Watch == nil || strings.TrimSpace(task.Watch.Title) == "") {
		return errors.New("任务名称不能为空")
	}
	if strings.TrimSpace(task.SavePath) == "" || task.SavePath == "/" {
		return errors.New("保存路径不能为空")
	}
	if task.ID != "" && !validWatchTaskID(task.ID) {
		return errors.New("任务 id 不是 32 位小写十六进制")
	}
	if task.Watch != nil {
		if task.DownloadOnly {
			return errors.New("追更任务不能同时开启仅下载模式")
		}
		if strings.TrimSpace(task.Episodes) != "" {
			return errors.New("追更任务请改用 watch.skip_units，episodes 必须为空")
		}
		if strings.TrimSpace(task.TaskName) == "" && strings.TrimSpace(task.Watch.Title) == "" {
			return errors.New("任务名称和追更片名不能同时为空")
		}
		switch task.Watch.EffectiveKind() {
		case "tv", "movie", "anime":
		default:
			return errors.New("watch.kind 只能是 tv、movie 或 anime")
		}
		if year := strings.TrimSpace(task.Watch.Year); year != "" {
			if len(year) != 4 {
				return errors.New("watch.year 必须是 4 位年份或留空")
			}
			for _, char := range year {
				if char < '0' || char > '9' {
					return errors.New("watch.year 必须是 4 位年份或留空")
				}
			}
		}
		if task.Watch.Season < 0 || task.Watch.Season > 50 {
			return errors.New("watch.season 只能是 0 或 1–50")
		}
		if task.Watch.CadenceDays < 0 || task.Watch.CadenceDays > 31 {
			return errors.New("watch.cadence_days 只能是 0 或 1–31")
		}
		switch task.Watch.EffectiveQuality() {
		case "auto", "4k", "1080p":
		default:
			return errors.New("watch.quality_pref 只能是 auto、4k 或 1080p")
		}
		if task.Watch.ExpectedEpisodes < 0 || task.Watch.ExpectedEpisodes > 5000 {
			return errors.New("watch.expected_episodes 必须在 0–5000")
		}
		if task.Watch.DurationMinutes < 0 || task.Watch.DurationMinutes > 600 {
			return errors.New("watch.duration_minutes 必须在 0–600")
		}
		if task.Watch.MaxCandidates < 0 || task.Watch.MaxCandidates > 10 {
			return errors.New("watch.max_candidates 必须在 0–10")
		}
		if task.Watch.MaxSaves < 0 || task.Watch.MaxSaves > 200 {
			return errors.New("watch.max_saves 必须在 0–200")
		}
		if value := strings.TrimSpace(task.Watch.Pubdate); value != "" {
			if _, err := time.Parse("20060102", value); err != nil {
				return errors.New("watch.pubdate 必须是 YYYYMMDD 格式的有效日期")
			}
		}
		if _, err := parseWatchSkipUnitsForSeason(task.Watch.SkipUnits, task.Watch.EffectiveSeason()); err != nil {
			return fmt.Errorf("watch.skip_units: %w", err)
		}
	}
	if task.DownloadOnly {
		// 仅下载任务以 savepath 为网盘源目录，不解析分享链接。
		if task.LocalDownload == nil || !task.LocalDownload.Enable {
			return errors.New("仅下载任务需要开启「下载到 NAS」")
		}
	} else if task.Watch == nil {
		if task.ShareURL == "" {
			return errors.New("分享链接不能为空")
		}
		if _, err := quark.ExtractShareURL(task.ShareURL); err != nil {
			return errors.New("分享链接格式无效")
		}
	}
	for _, value := range task.RunTime {
		if _, ok := parseClock(value); !ok {
			return fmt.Errorf("运行时间格式无效: %s（应为 HH:MM）", value)
		}
	}
	if err := validateVerifyRefresh(task); err != nil {
		return err
	}
	if strings.TrimSpace(task.Episodes) != "" {
		// Bad segments are rejected here, at save time, with the offending
		// segment quoted: a silently ignored "30-10" would save the wrong
		// filter. Old config files still load; only the write path is strict.
		if _, err := quark.ParseEpisodes(task.Episodes); err != nil {
			return err
		}
	}
	// Both /api/tasks and the inline task of /api/run validate here, so a typo in
	// the queue priority is rejected once, at save time, with the legal values
	// listed. An empty value stays empty: a task that never chose a priority must
	// not grow a "priority": "normal" key in the config file.
	if priority, ok := quark.NormalizePriority(task.Priority); !ok {
		return fmt.Errorf("priority 只能是 %s 之一", strings.Join(quark.PriorityValues(), " / "))
	} else if strings.TrimSpace(task.Priority) != "" {
		task.Priority = priority
	}
	return nil
}

// verifyValues and refreshValues are what a save may store. The accessors
// (VerifyMode / RefreshMode) keep normalizing unknown values silently so a
// config written before P0-4 still loads; this check only guards the API.
var (
	verifyValues  = []string{quark.VerifyName, quark.VerifySize}
	refreshValues = []string{quark.RefreshMissing, quark.RefreshUpdate}
)

// quotedList renders the accepted values as `"name" / "size"`, so an error is
// literally copy-pasteable into the config.
func quotedList(values []string) string {
	quoted := make([]string, len(values))
	for index, value := range values {
		quoted[index] = `"` + value + `"`
	}
	return strings.Join(quoted, " / ")
}

// validateVerifyRefresh rejects unknown verify/refresh values on POST/PUT.
// "hash" gets its own wording: it is refused by design (a share listing carries
// no md5/sha, so hashing means downloading the episode again).
func validateVerifyRefresh(task *quark.Task) error {
	verify := strings.TrimSpace(task.Verify)
	switch verify {
	case "", quark.VerifyName, quark.VerifySize:
	default:
		if verify == "hash" {
			return fmt.Errorf("verify 不支持 \"hash\"：分享列表没有 md5/sha，校验等于重新下载（见 P0-4），请改用 %s", quotedList(verifyValues))
		}
		return fmt.Errorf("verify 只支持 %s（当前为 %q）", quotedList(verifyValues), verify)
	}
	refresh := strings.TrimSpace(task.Refresh)
	switch refresh {
	case "", quark.RefreshMissing, quark.RefreshUpdate:
	default:
		return fmt.Errorf("refresh 只支持 %s（当前为 %q）", quotedList(refreshValues), refresh)
	}
	return nil
}

func taskView(index int, task *quark.Task, now time.Time, crontab string, stats map[string]TaskStats, rules []quark.Rule) map[string]any {
	raw, _ := json.Marshal(task)
	var view map[string]any
	_ = json.Unmarshal(raw, &view)
	// The editor expects these keys even when the config omits them. A task
	// without runweek runs every day; show that explicitly so saving the form
	// does not turn it into a task with an empty (never-run) schedule.
	if _, ok := view["addition"]; !ok {
		view["addition"] = map[string]any{}
	}
	if _, ok := view["runweek"]; !ok {
		view["runweek"] = []int{1, 2, 3, 4, 5, 6, 7}
	}
	// Same idea for scheduling: show the effective times so editing a task
	// saved under the old global crontab keeps its cadence.
	if times := taskTimes(task, crontab); len(times) > 0 {
		view["runtime"] = times
	}
	if task.MagicID != "" {
		for _, rule := range rules {
			if rule.ID == task.MagicID {
				view["magic_name"] = rule.Name
				break
			}
		}
	}
	view["index"] = index
	view["status"] = statusOf(task, now)
	nextLabel, nextAt := nextRunInfo(task, crontab, now)
	view["next_run"] = nextLabel
	if !nextAt.IsZero() {
		view["next_run_at"] = nextAt.Format(time.RFC3339)
	}
	saved := 0
	latest := "—"
	if task.Watch == nil {
		if stat, ok := stats[task.TaskName]; ok && stat.Saved > 0 {
			saved = stat.Saved
			latest = fmt.Sprintf("+%d", stat.Saved)
		}
	}
	view["latest"] = latest
	view["progress"] = map[string]any{
		"saved":    saved,
		"expected": 0,
		"days":     runweekDays(task),
	}
	return view
}

func statusOf(task *quark.Task, now time.Time) string {
	if task.Archived() {
		return "archived"
	}
	if task.Disabled {
		return "paused"
	}
	if task.OnceFinished() {
		return "once_done"
	}
	if task.Watch == nil && task.ShareURLBan != "" {
		return "banned"
	}
	if task.IsOnce() {
		return "once"
	}
	if task.EndDate != "" {
		end, err := time.ParseInLocation("2006-01-02", task.EndDate, now.Location())
		if err == nil {
			today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			if today.After(end) {
				return "done"
			}
		}
	}
	if task.HasRunWeek() {
		weekday := int(now.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		found := false
		for _, day := range task.RunWeek {
			if day == weekday {
				found = true
			}
		}
		if !found {
			return "waiting"
		}
	}
	return "tracking"
}

func runweekDays(task *quark.Task) []int {
	days := make([]int, 7)
	for _, day := range task.RunWeek {
		if day >= 1 && day <= 7 {
			days[day-1] = 1
		}
	}
	return days
}

var weekdayLabels = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// nextRunInfo renders the human label and the instant behind it, so the console
// can sort by absolute time instead of re-parsing localized weekday text.
func nextRunInfo(task *quark.Task, crontab string, now time.Time) (string, time.Time) {
	if task.IsOnce() || task.Disabled || task.Archived() {
		return "—", time.Time{}
	}
	var next time.Time
	if times := nextTimesForTask(task, crontab, now, 1); len(times) > 0 {
		next = times[0]
	} else {
		// A legacy crontab that cannot be expressed as clock times still
		// drives tasks without runtime; keep its preview accurate.
		schedule, err := cron.ParseStandard(strings.TrimSpace(crontab))
		if err != nil {
			return "—", time.Time{}
		}
		cursor := now
		for i := 0; i < 100 && next.IsZero(); i++ {
			cursor = schedule.Next(cursor)
			if cursor.IsZero() {
				return "—", time.Time{}
			}
			if scheduled, err := task.IsScheduled(cursor); err == nil && scheduled {
				next = cursor
			}
		}
		if next.IsZero() {
			return "—", time.Time{}
		}
	}
	label := next.Format("15:04")
	if next.Year() == now.Year() && next.YearDay() == now.YearDay() {
		return "今天 " + label, next
	}
	return weekdayLabels[int(next.Weekday())] + " " + label, next
}

func nextRunLabel(task *quark.Task, crontab string, now time.Time) string {
	label, _ := nextRunInfo(task, crontab, now)
	return label
}
