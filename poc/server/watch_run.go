package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"qas-poc/quark"
	"qas-poc/source"
)

type watchRunResult struct {
	Planned int
	Saved   int
	Queued  bool
	Failed  bool
	Reason  string
}

func (s *Server) executeWatchTask(
	run *Run,
	task *quark.Task,
	index int,
	snapshot Snapshot,
	client *quark.Client,
	write bool,
	logf func(string, ...any),
	onDownloadDone func(string),
) watchRunResult {
	watch := task.Watch
	if watch == nil {
		return watchRunResult{Failed: true}
	}
	identity := watch.EffectiveIdentity(task.TaskName)
	persistent := index >= 0 && task.ID != ""
	summary := watchSummary{At: watchNow(), Status: "running"}
	commit := func(status string) bool {
		summary.Status = status
		summary.At = watchNow()
		if !persistent {
			return true
		}
		s.watchIdentityMu.Lock()
		defer s.watchIdentityMu.Unlock()
		if !s.watchIdentityCurrentLocked(task, identity) {
			logf("运行期间任务身份已变化，本次追更结果不写回状态")
			return false
		}
		s.watchState.SaveLast(task.ID, identity, summary)
		return true
	}
	commitSuccess := func(aliases map[string]string, unitMode string) bool {
		summary.Status = "ok"
		summary.At = watchNow()
		if !persistent {
			return true
		}
		s.watchIdentityMu.Lock()
		defer s.watchIdentityMu.Unlock()
		if !s.watchIdentityCurrentLocked(task, identity) {
			logf("运行期间任务身份已变化，本次追更结果不写回状态")
			return false
		}
		s.watchState.SaveSuccess(task.ID, identity, summary, aliases, unitMode)
		return true
	}
	fail := func(reason string) watchRunResult {
		summary.Notes = append([]string{reason}, summary.Notes...)
		commit("failed")
		return watchRunResult{Failed: true, Reason: reason}
	}

	skip, err := parseWatchSkipUnitsForSeason(watch.SkipUnits, watch.EffectiveSeason())
	if err != nil {
		logf("✗ 追更跳过集配置无效：%v", err)
		return fail(err.Error())
	}
	terms := watch.SearchTerms(task.TaskName)
	logf("任务类型: 追更")
	logf("片名: %s / 年份: %s / 季: %d / 类型: %s",
		watch.EffectiveTitle(task.TaskName), watch.Year, watch.EffectiveSeason(), watch.EffectiveKind())
	logf("目标目录: %s", task.SavePath)
	logf("搜索词: %s", strings.Join(terms, "、"))
	logf("自动转存: %s", map[bool]string{true: "开启", false: "关闭"}[watch.AutoSaveEnabled()])
	logf("追更任务暂不执行插件")

	var results []source.Result
	seenResults := map[string]bool{}
	for _, term := range terms {
		items, notes, searchErr := s.searchWatchTerm(context.Background(), term)
		for _, note := range notes {
			logf("搜索提示：%s", note)
		}
		if searchErr != nil {
			logf("⚠ 搜索 %q 失败，继续其它关键词：%v", term, searchErr)
			continue
		}
		accepted := 0
		for _, item := range items {
			if !watchResultAllowed(item, watch, task.TaskName) {
				continue
			}
			key := strings.TrimSpace(item.ShareURL)
			if key != "" {
				key = "url|" + key
			} else {
				key = item.Source + "|" + strings.TrimSpace(item.ResultID)
			}
			if key == "url|" || key == "|" || seenResults[key] {
				continue
			}
			seenResults[key] = true
			results = append(results, item)
			accepted++
		}
		logf("搜索 %q：原始 %d，过滤后 %d", term, len(items), accepted)
	}
	if len(results) == 0 {
		return fail("没有找到与片名和年份匹配的候选")
	}
	sortWatchResults(results)

	maxCandidates := watch.MaxCandidateCount()
	maxAttempts := maxCandidates + 3
	var candidates []quark.WatchCandidate
	successful := 0
	for attempt, item := range results {
		if attempt >= maxAttempts || successful >= maxCandidates {
			break
		}
		candidate, scanErr := s.scanWatchCandidate(logf, client, item)
		err = scanErr
		if err != nil {
			logf("⚠ 候选 #%d 无法扫描，继续下一个：%v", attempt+1, err)
			continue
		}
		candidates = append(candidates, candidate)
		successful++
	}
	if successful == 0 {
		return fail("候选分享均未能完整扫描")
	}

	rootFID, existingFiles, exists, truncated, err := listCloudMediaPaths(client, task.SavePath)
	if err != nil {
		logf("✗ 读取云端目标目录失败：%v", err)
		return fail("读取云端目标目录失败")
	}
	existingPaths := make([]string, 0, len(existingFiles))
	for _, file := range existingFiles {
		existingPaths = append(existingPaths, file.RelPath)
	}
	alignKind := watch.EffectiveKind()
	if alignKind == "anime" {
		alignKind = "tv"
	}
	defaultSeason := watch.EffectiveSeason()
	alignItems := quark.AlignItemsFromPaths(existingPaths, alignKind, defaultSeason, "existing")
	for _, candidate := range candidates {
		paths := make([]string, 0, len(candidate.Files))
		for _, file := range candidate.Files {
			paths = append(paths, file.RelPath)
		}
		alignItems = append(alignItems,
			quark.AlignItemsFromPaths(paths, alignKind, defaultSeason, candidate.ID)...)
	}
	storedAliases, storedMode := s.watchState.Alignment(task.ID, identity)
	alignResult := quark.Align(alignItems, quark.AlignOptions{
		DefaultSeason: defaultSeason, Pubdate: watch.Pubdate,
		ExpectedEpisodes: watch.ExpectedEpisodes, CadenceDays: watch.CadenceDays,
		StoredAliases: storedAliases, StoredMode: storedMode,
	})
	skipUnits := map[string]bool{}
	for _, unit := range skip.values() {
		skipUnits[unit] = true
	}
	watchPlan := quark.BuildWatchPlan(candidates, existingPaths, quark.WatchPlanOptions{
		Kind: alignKind, DefaultSeason: defaultSeason, QualityPref: watch.EffectiveQuality(),
		ExpectedEpisodes: watch.ExpectedEpisodes, DurationMinutes: watch.DurationMinutes,
		Align: alignResult, SkipUnits: skipUnits,
		MaxCandidates: watch.MaxCandidateCount(), MaxSaves: watch.MaxSaveCount(),
		IncludeWords: splitWatchWordsLocal(watch.IncludeWords),
		ExcludeWords: splitWatchWordsLocal(watch.ExcludeWords), Year: strings.TrimSpace(watch.Year),
	})
	saves := watchPlan.Saves
	learnedAliases := map[string]string{}
	unitMode := alignResult.Mode
	if len(saves) > 0 {
		selectedCandidates := map[string]bool{}
		for _, save := range saves {
			selectedCandidates[save.CandidateID] = true
		}
		finalItems := quark.AlignItemsFromPaths(existingPaths, alignKind, defaultSeason, "existing")
		for _, candidate := range candidates {
			if !selectedCandidates[candidate.ID] {
				continue
			}
			paths := make([]string, 0, len(candidate.Files))
			for _, file := range candidate.Files {
				paths = append(paths, file.RelPath)
			}
			finalItems = append(finalItems,
				quark.AlignItemsFromPaths(paths, alignKind, defaultSeason, candidate.ID)...)
		}
		finalAlign := quark.Align(finalItems, quark.AlignOptions{
			DefaultSeason: defaultSeason, Pubdate: watch.Pubdate,
			ExpectedEpisodes: watch.ExpectedEpisodes, CadenceDays: watch.CadenceDays,
			StoredAliases: storedAliases, StoredMode: storedMode,
		})
		unitMode = finalAlign.Mode
		for _, learned := range finalAlign.Learned {
			learnedAliases[learned.Alias] = learned.Canonical
		}
	}
	summary.Existing = watchPlan.ExistingUnits
	summary.Available = watchPlan.AvailableUnits
	summary.Missing = watchPlan.MissingUnits
	summary.Unaligned = append(summary.Unaligned, alignResult.Unaligned...)
	for _, save := range saves {
		summary.Planned = append(summary.Planned, save.Unit)
	}
	for _, candidate := range watchPlan.Candidates {
		logf("候选：%s / 共 %d / 采用 %d / %s",
			candidate.Title, candidate.UnitsTotal, candidate.UnitsCovered,
			firstNonEmpty(candidate.SkipReason, candidate.Edition))
	}
	summary.Notes = append(summary.Notes,
		fmt.Sprintf("已存 %d，资源共 %d，缺 %d，将补 %d",
			len(summary.Existing), len(summary.Available), len(summary.Missing), len(saves)))
	if truncated {
		summary.Notes = append(summary.Notes, "目标目录遍历未证明穷尽")
	}
	summary.Notes = append(summary.Notes, watchPlan.Notes...)
	logf("追更对账：已存 %d，资源共 %d，缺 %d，将补 %d",
		len(summary.Existing), len(summary.Available), len(summary.Missing), len(saves))
	for _, note := range summary.Notes {
		logf("说明：%s", note)
	}
	if len(summary.Unaligned) > 0 {
		logf("无法对齐：%s", strings.Join(summary.Unaligned, "、"))
	}
	if len(saves) == 0 {
		logf("无需补更")
		if !write {
			commit("preview")
			return watchRunResult{}
		}
	} else {
		for _, save := range saves {
			logf("计划：%s ← %s", save.Unit, save.File.RelPath)
		}
	}
	if !write {
		commit("preview")
		return watchRunResult{Planned: len(saves)}
	}
	if truncated {
		return fail("目标目录文件过多或遍历截断，本次跳过转存以免重复")
	}
	if !s.watchIdentityCurrent(task, identity) {
		return fail("运行期间任务身份已变化")
	}
	commit("running")
	if !exists || rootFID == "" {
		rootFID, err = client.Mkdir(task.SavePath)
		if err != nil {
			logf("✗ 创建云端目标目录失败：%v", err)
			return fail("创建云端目标目录失败")
		}
	}

	failedFiles, savedFIDs := s.saveWatchBatches(client, task, rootFID, saves, logf)
	for index, plan := range saves {
		savedFID := savedFIDs[index]
		if savedFID == "" {
			continue
		}
		if persistent && savedFID != "" {
			s.addWatchSaved(task, identity, map[string]any{
				"unit": plan.Unit, "fid": savedFID, "file": plan.File.Name,
				"original": plan.File.Name, "canonical": false, "at": watchNow(),
			})
		}
		if savedFID != "" {
			s.renameSavedWatchFile(task, identity, client, plan, savedFID, logf)
		}
	}
	if failedFiles > 0 {
		reason := fmt.Sprintf("%d 个文件转存失败", failedFiles)
		summary.Notes = append([]string{reason}, summary.Notes...)
		commit("failed")
		return watchRunResult{Saved: len(saves) - failedFiles, Failed: true, Reason: reason}
	}
	if !s.watchIdentityCurrent(task, identity) {
		return fail("运行期间任务身份已变化")
	}
	result := watchRunResult{Planned: len(saves), Saved: len(saves)}
	if task.LocalDownload != nil && task.LocalDownload.Enable {
		season := watch.EffectiveSeason()
		include := func(item downloadItem) bool {
			return watchDownloadAllowed(item.RelPath, alignKind, season, alignResult, skipUnits)
		}
		result.Queued, _ = s.enqueueTaskDownloadFiltered(
			task, nil, snapshot, client, logf, onDownloadDone, include,
		)
	}
	if !commitSuccess(learnedAliases, unitMode) {
		result.Failed = true
	}
	return result
}

func watchDownloadAllowed(
	relPath, kind string,
	season int,
	align quark.AlignResult,
	skip map[string]bool,
) bool {
	info := quark.ParseMedia(relPath, season)
	unit := quark.MediaUnit(kind, info)
	if unit == "" {
		return true
	}
	resolved := quark.ResolveUnit(unit, align)
	return !skip[resolved] && !skip[unit]
}

func watchTaskWrite(requested, scheduled bool, watch *quark.WatchSpec) bool {
	return requested && (!scheduled || watch.AutoSaveEnabled())
}

func (s *Server) searchWatchTerm(ctx context.Context, keyword string) ([]source.Result, []string, error) {
	options := s.store.Sources()
	panMode := s.resolvePansouMode(options.PanSou)
	options.PanSou.Enable = options.PanSou.Enable && panMode != ""
	cloudReady := options.CloudSaver.Enable && len(options.CloudSaver.Endpoints()) > 0 &&
		(strings.TrimSpace(options.CloudSaver.Token) != "" ||
			(strings.TrimSpace(options.CloudSaver.Username) != "" &&
				strings.TrimSpace(options.CloudSaver.Password) != ""))
	options.CloudSaver.Enable = cloudReady
	options.HTTP = s.http
	if !options.PanSou.Enable && !cloudReady && !options.Xiageba.Enable {
		return nil, nil, errors.New("没有可用的搜索源")
	}
	query := source.QueryOptions{CloudTypes: []string{"quark"}, Verify: false}
	if panMode == source.PanSouModeEmbedded {
		results, messages := s.searchEmbedded(ctx, keyword, query, options, cloudReady || options.Xiageba.Enable)
		return results, messages, nil
	}
	results, messages, token := source.SearchContext(ctx, keyword, query, options)
	s.persistSourceToken(token)
	return results, messages, nil
}

func (s *Server) scanWatchCandidate(
	logf func(string, ...any),
	client *quark.Client,
	item source.Result,
) (quark.WatchCandidate, error) {
	shareURL := strings.TrimSpace(item.ShareURL)
	diskType := strings.ToLower(strings.TrimSpace(item.DiskType))
	password := strings.TrimSpace(item.Password)
	if item.ResolveRequired {
		cfg, ready := s.xiagebaConfig()
		if !ready {
			return quark.WatchCandidate{}, errors.New("下歌吧未启用，无法取链")
		}
		resolved, err := source.ResolveXiageba(context.Background(), cfg, item.ResultID, item.DiskType, s.http)
		if err != nil {
			return quark.WatchCandidate{}, err
		}
		if diskType != "" && resolved.DiskType != "" && !strings.EqualFold(diskType, resolved.DiskType) {
			return quark.WatchCandidate{}, errors.New("下歌吧返回的网盘类型与搜索候选不一致")
		}
		if diskType == "" {
			diskType = strings.ToLower(resolved.DiskType)
		}
		shareURL = resolved.ShareURL
		if resolved.PasswordFromPayload {
			password = resolved.Password
		} else if password == "" {
			password = resolved.Password
		}
	}
	if diskType == "" {
		diskType = "quark"
	}
	if diskType != "quark" {
		return quark.WatchCandidate{}, fmt.Errorf("暂不支持 %s 网盘", diskType)
	}
	ref, err := quark.ExtractShareURL(shareURL)
	if err != nil {
		return quark.WatchCandidate{}, err
	}
	if password == "" {
		password = ref.Passcode
	}
	if client == nil {
		return quark.WatchCandidate{}, errors.New("未配置夸克 Cookie")
	}
	stoken, err := client.GetStoken(ref.PwdID, password)
	if err != nil {
		return quark.WatchCandidate{}, err
	}
	startFID := "0"
	if len(ref.Paths) > 0 && ref.Paths[len(ref.Paths)-1].FID != "" {
		startFID = ref.Paths[len(ref.Paths)-1].FID
	}
	files, truncated, warnings, err := walkShareFilesFrom(
		client, ref.PwdID, stoken.Stoken, startFID, shareWatchLimits,
	)
	for _, warning := range warnings {
		logf("候选提示：%s", warning)
	}
	if err != nil {
		return quark.WatchCandidate{}, err
	}
	if truncated {
		return quark.WatchCandidate{}, errors.New("分享扫描被截断，拒绝把半棵树当作完整候选")
	}
	identity := firstNonEmpty(strings.TrimSpace(item.ResultID), shareURL, item.TaskName)
	return quark.WatchCandidate{
		ID: item.Source + ":" + identity, Source: item.Source, ResultID: item.ResultID,
		Title: item.TaskName, ShareURL: shareURL, DiskType: diskType, Password: password,
		PwdID: ref.PwdID, Stoken: stoken.Stoken, CreatedAt: item.Datetime,
		Files: files,
	}, nil
}

func (s *Server) renameSavedWatchFile(task *quark.Task, identity string, client *quark.Client, plan quark.WatchSave, fid string, logf func(string, ...any)) {
	canonical := canonicalWatchName(task.Watch, task.TaskName, plan.Unit, plan.File.Name)
	if canonical == plan.File.Name {
		s.updateWatchSaved(task, identity, fid, canonical, true)
		return
	}
	canonicalPath := quark.NormalizePath(task.SavePath) + "/" + canonical
	existing, err := client.GetFids([]string{canonicalPath})
	if err != nil {
		logf("⚠ 目标规范名检查失败，保留原文件名：%s（%v）", canonical, err)
		return
	}
	for _, entry := range existing {
		if quark.NormalizePath(entry.FilePath) == canonicalPath {
			logf("⚠ 规范名已存在，保留原文件名：%s", canonical)
			return
		}
	}
	if err := client.Rename(fid, canonical); err != nil {
		logf("⚠ 改名失败，保留原始记录：%s（%v）", plan.File.Name, err)
		return
	}
	s.updateWatchSaved(task, identity, fid, canonical, true)
	logf("统一命名：%s → %s", plan.File.Name, canonical)
}

func (s *Server) addWatchSaved(task *quark.Task, identity string, record map[string]any) {
	if task == nil || task.ID == "" {
		return
	}
	s.watchIdentityMu.Lock()
	defer s.watchIdentityMu.Unlock()
	if s.watchIdentityCurrentLocked(task, identity) {
		s.watchState.AddSaved(task.ID, record)
	}
}

func (s *Server) updateWatchSaved(task *quark.Task, identity, fid, file string, canonical bool) {
	if task == nil || task.ID == "" {
		return
	}
	s.watchIdentityMu.Lock()
	defer s.watchIdentityMu.Unlock()
	if s.watchIdentityCurrentLocked(task, identity) {
		s.watchState.UpdateSaved(task.ID, fid, file, canonical)
	}
}

func (s *Server) watchIdentityCurrent(task *quark.Task, identity string) bool {
	s.watchIdentityMu.Lock()
	defer s.watchIdentityMu.Unlock()
	return s.watchIdentityCurrentLocked(task, identity)
}

func (s *Server) watchIdentityCurrentLocked(task *quark.Task, identity string) bool {
	if task == nil || task.ID == "" {
		return true
	}
	for _, current := range s.store.Tasks() {
		if current.ID != task.ID {
			continue
		}
		return current.Watch != nil &&
			current.Watch.EffectiveIdentity(current.TaskName) == identity
	}
	return false
}
