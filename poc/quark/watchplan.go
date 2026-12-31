package quark

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

type WatchFile struct {
	FID       string
	Token     string
	Name      string
	RelPath   string
	ParentFID string
	Size      int64
}

type WatchCandidate struct {
	ID         string
	Source     string
	ResultID   string
	Title      string
	ShareURL   string
	DiskType   string
	Password   string
	PwdID      string
	Stoken     string
	CreatedAt  string
	Files      []WatchFile
	SkipReason string
}

type WatchPlanOptions struct {
	Kind             string
	DefaultSeason    int
	QualityPref      string
	ExpectedEpisodes int
	DurationMinutes  int
	MinFileBytes     int64
	Align            AlignResult
	SkipUnits        map[string]bool
	MaxCandidates    int
	MaxSaves         int
	IncludeWords     []string
	ExcludeWords     []string
	Year             string
}

type WatchSave struct {
	Unit           string
	File           WatchFile
	CandidateID    string
	PwdID          string
	Stoken         string
	ShareURL       string
	CandidateTitle string
	Quality        int
	QualityText    string
}

type WatchCandidateSummary struct {
	ID           string
	Title        string
	ShareURL     string
	CreatedAt    string
	UnitsTotal   int
	UnitsCovered int
	Edition      string
	QualityText  string
	SkipReason   string
	PickedUnits  []string
}

type WatchPlan struct {
	Kind           string
	ExistingUnits  []string
	AvailableUnits []string
	MissingUnits   []string
	Saves          []WatchSave
	Candidates     []WatchCandidateSummary
	Notes          []string
	DroppedByCap   int
}

type watchPlanEntry struct {
	file          WatchFile
	unit          string
	quality       int
	qualityText   string
	candidateID   string
	pwdID         string
	stoken        string
	shareURL      string
	candidateName string
}

type preparedWatchCandidate struct {
	candidate      WatchCandidate
	editions       map[string]map[string]watchPlanEntry
	movie          *watchPlanEntry
	units          map[string]bool
	unitsTotal     int
	skipReason     string
	unalignedCount int
}

type rankedWatchCandidate struct {
	prepared preparedWatchCandidate
	picks    map[string]watchPlanEntry
	edition  string
	quality  string
	score    float64
	cover    int
	meanQ    float64
	unitCap  int
}

func MinFileBytes(kind string, durationMinutes int) int64 {
	if durationMinutes > 0 {
		return int64(durationMinutes) * 60 * 150000 / 8
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "movie":
		return 200 * 1024 * 1024
	default:
		return 20 * 1024 * 1024
	}
}

var watchJunkWords = []string{
	"加群", "进群", "入群", "qq群", "微信", "公众号", "防失联", "最新地址", "发布页",
	"扫码", "二维码", "欢迎加入", "频道号", "群号", "点击", "网址", "必看", "说明",
	"解压密码", "免费领取", "公告", "广告", "推广", "更多资源", "app下载",
}

func isJunkWatchPath(value string) bool {
	lower := strings.ToLower(value)
	for _, word := range watchJunkWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

var reWatchYearText = regexp.MustCompile(`(?:19|20)\d{2}`)

func watchCandidateTextAllowed(title string, options WatchPlanOptions) (bool, string) {
	lower := strings.ToLower(strings.TrimSpace(title))
	if options.Year != "" {
		years := reWatchYearText.FindAllString(title, -1)
		if len(years) > 0 {
			matched := false
			for _, year := range years {
				if year == options.Year {
					matched = true
					break
				}
			}
			if !matched {
				return false, "标题年份与任务年份不一致"
			}
		}
	}
	if len(options.IncludeWords) > 0 {
		matched := false
		for _, word := range options.IncludeWords {
			if word = strings.ToLower(strings.TrimSpace(word)); word != "" && strings.Contains(lower, word) {
				matched = true
				break
			}
		}
		if !matched {
			return false, "未命中包含词"
		}
	}
	for _, word := range options.ExcludeWords {
		if word = strings.ToLower(strings.TrimSpace(word)); word != "" && strings.Contains(lower, word) {
			return false, "命中排除词：" + word
		}
	}
	return true, ""
}

func watchEntryBetter(left, right watchPlanEntry) bool {
	if left.quality != right.quality {
		return left.quality > right.quality
	}
	return left.file.Size > right.file.Size
}

func watchEditionQuality(edition map[string]watchPlanEntry) float64 {
	if len(edition) == 0 {
		return 0
	}
	total := 0
	for _, entry := range edition {
		total += entry.quality
	}
	return float64(total) / float64(len(edition))
}

func watchEditionLabel(value string) string {
	parts := strings.Split(strings.ReplaceAll(value, `\`, "/"), "/")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" && part != "." {
			cleaned = append(cleaned, part)
		}
	}
	if len(cleaned) == 0 {
		return "分享根目录"
	}
	return strings.Join(cleaned, " / ")
}

func primaryWatchQualityLabel(edition map[string]watchPlanEntry) string {
	counts := map[string]int{}
	for _, entry := range edition {
		if entry.qualityText != "" {
			counts[entry.qualityText]++
		}
	}
	best, bestCount := "", 0
	for label, count := range counts {
		if count > bestCount || (count == bestCount && label < best) {
			best, bestCount = label, count
		}
	}
	return best
}

func watchUnitUnaligned(unit string, align AlignResult) bool {
	if alignContains(align.Unaligned, unit) {
		return true
	}
	base, _ := splitAlignPart(unit)
	return alignContains(align.Unaligned, base)
}

func prepareWatchCandidate(candidate WatchCandidate, options WatchPlanOptions, defaultSeason int) preparedWatchCandidate {
	prepared := preparedWatchCandidate{
		candidate:  candidate,
		editions:   map[string]map[string]watchPlanEntry{},
		units:      map[string]bool{},
		skipReason: candidate.SkipReason,
	}
	if prepared.skipReason != "" {
		return prepared
	}
	if allowed, reason := watchCandidateTextAllowed(candidate.Title, options); !allowed {
		prepared.skipReason = reason
		return prepared
	}
	minBytes := options.MinFileBytes
	if minBytes <= 0 {
		minBytes = MinFileBytes(options.Kind, options.DurationMinutes)
	}
	kind := strings.ToLower(strings.TrimSpace(options.Kind))
	if kind == "anime" {
		kind = "tv"
	}
	distinctEpisodes := map[string]bool{}
	tooSmall, usable := 0, 0
	entries := []watchPlanEntry{}
	for _, file := range candidate.Files {
		if file.Name == "" || isJunkWatchPath(file.RelPath) || isJunkWatchPath(file.Name) {
			continue
		}
		info := ParseMedia(file.RelPath, defaultSeason)
		if !info.IsVideo {
			continue
		}
		if minBytes > 0 && file.Size > 0 && file.Size < minBytes {
			tooSmall++
			continue
		}
		usable++
		if kind == "movie" && info.Episode > 0 {
			season := info.Season
			if season < 1 {
				season = defaultSeason
			}
			distinctEpisodes[strings.ToLower(MediaUnit("tv", MediaInfo{Season: season, Episode: info.Episode}))] = true
		}
		rawUnit := MediaUnit(kind, info)
		if rawUnit == "" {
			continue
		}
		if watchUnitUnaligned(rawUnit, options.Align) {
			prepared.unalignedCount++
			continue
		}
		unit := ResolveUnit(rawUnit, options.Align)
		entries = append(entries, watchPlanEntry{
			file: file, unit: unit,
			quality:     info.Quality + PreferenceBonus(file.RelPath, options.QualityPref),
			qualityText: info.QualityText, candidateID: candidate.ID,
			pwdID: candidate.PwdID, stoken: candidate.Stoken, shareURL: candidate.ShareURL,
			candidateName: candidate.Title,
		})
		prepared.units[unit] = true
	}
	if kind == "movie" {
		if len(distinctEpisodes) >= 3 {
			prepared.skipReason = "看起来是剧集资源，已跳过"
			prepared.units = map[string]bool{}
			return prepared
		}
		if len(entries) == 0 {
			if tooSmall > 0 && usable == 0 {
				prepared.skipReason = "文件都小于体积门槛（疑似短剧或引流片段）"
			} else {
				prepared.skipReason = "没有可用正片"
			}
			return prepared
		}
		best := entries[0]
		for _, entry := range entries[1:] {
			if watchEntryBetter(entry, best) {
				best = entry
			}
		}
		prepared.movie = &best
		prepared.units = map[string]bool{"MOVIE": true}
		prepared.unitsTotal = 1
		return prepared
	}
	if len(prepared.units) == 0 {
		if tooSmall > 0 && usable == 0 {
			prepared.skipReason = "文件都小于体积门槛（疑似短剧或引流片段）"
		} else if usable == 0 {
			prepared.skipReason = "没有可用视频文件"
		} else {
			prepared.skipReason = "只找到无集号的文件"
		}
		return prepared
	}
	prepared.unitsTotal = len(prepared.units)
	if options.ExpectedEpisodes > 0 && len(prepared.units) > options.ExpectedEpisodes*2+20 {
		prepared.skipReason = "集数远超任务标注"
		prepared.units = map[string]bool{}
		return prepared
	}
	for _, entry := range entries {
		if options.SkipUnits[entry.unit] {
			continue
		}
		group := path.Dir(strings.ReplaceAll(entry.file.RelPath, `\`, "/"))
		if group == "." {
			group = ""
		}
		if prepared.editions[group] == nil {
			prepared.editions[group] = map[string]watchPlanEntry{}
		}
		current, exists := prepared.editions[group][entry.unit]
		if !exists || watchEntryBetter(entry, current) {
			prepared.editions[group][entry.unit] = entry
		}
	}
	for unit := range options.SkipUnits {
		delete(prepared.units, unit)
	}
	if len(prepared.editions) == 0 {
		prepared.skipReason = "可提供单元均已按已看跳过"
	}
	return prepared
}

func watchMissingSet(units map[string]bool, existing map[string]bool) map[string]bool {
	missing := map[string]bool{}
	for unit := range units {
		if !existing[unit] {
			missing[unit] = true
		}
	}
	return missing
}

func rankPreparedWatchCandidate(prepared preparedWatchCandidate, missing map[string]bool) rankedWatchCandidate {
	ranked := rankedWatchCandidate{prepared: prepared, picks: map[string]watchPlanEntry{}}
	if prepared.skipReason != "" {
		return ranked
	}
	if prepared.movie != nil {
		if missing["MOVIE"] {
			ranked.picks["MOVIE"] = *prepared.movie
			ranked.edition = watchEditionLabel(path.Dir(prepared.movie.file.RelPath))
			ranked.quality = prepared.movie.qualityText
		}
		return ranked
	}
	if len(prepared.editions) == 0 {
		return ranked
	}
	type choice struct {
		path    string
		edition map[string]watchPlanEntry
		cover   int
		meanQ   float64
		units   int
	}
	choices := make([]choice, 0, len(prepared.editions))
	for editionPath, edition := range prepared.editions {
		cover := 0
		for unit := range edition {
			if missing[unit] {
				cover++
			}
		}
		choices = append(choices, choice{
			path: editionPath, edition: edition, cover: cover,
			meanQ: watchEditionQuality(edition), units: len(edition),
		})
	}
	sort.SliceStable(choices, func(i, j int) bool {
		if choices[i].cover != choices[j].cover {
			return choices[i].cover > choices[j].cover
		}
		if choices[i].meanQ != choices[j].meanQ {
			return choices[i].meanQ > choices[j].meanQ
		}
		if choices[i].units != choices[j].units {
			return choices[i].units > choices[j].units
		}
		return choices[i].path < choices[j].path
	})
	primary := choices[0]
	for unit, entry := range primary.edition {
		if missing[unit] {
			ranked.picks[unit] = entry
		}
	}
	others := append([]choice(nil), choices[1:]...)
	sort.SliceStable(others, func(i, j int) bool {
		if others[i].meanQ != others[j].meanQ {
			return others[i].meanQ > others[j].meanQ
		}
		if others[i].units != others[j].units {
			return others[i].units > others[j].units
		}
		return others[i].path < others[j].path
	})
	for _, candidate := range others {
		for unit, entry := range candidate.edition {
			if missing[unit] {
				if _, exists := ranked.picks[unit]; !exists {
					ranked.picks[unit] = entry
				}
			}
		}
	}
	ranked.edition = watchEditionLabel(primary.path)
	ranked.quality = primaryWatchQualityLabel(primary.edition)
	return ranked
}

func finishWatchRanking(ranked *rankedWatchCandidate, totalUnits int) {
	ranked.cover = len(ranked.picks)
	if ranked.cover > 0 {
		totalQuality := 0
		for _, entry := range ranked.picks {
			totalQuality += entry.quality
		}
		ranked.meanQ = float64(totalQuality) / float64(ranked.cover)
	}
	ranked.unitCap = totalUnits
	if ranked.unitCap > 30 {
		ranked.unitCap = 30
	}
	ranked.score = float64(ranked.cover)*10 + ranked.meanQ*2 + float64(ranked.unitCap)*0.5
}

func watchLessRanked(left, right rankedWatchCandidate) bool {
	if left.score != right.score {
		return left.score > right.score
	}
	if left.cover != right.cover {
		return left.cover > right.cover
	}
	if left.meanQ != right.meanQ {
		return left.meanQ > right.meanQ
	}
	if left.unitCap != right.unitCap {
		return left.unitCap > right.unitCap
	}
	if left.prepared.candidate.CreatedAt != right.prepared.candidate.CreatedAt {
		return left.prepared.candidate.CreatedAt > right.prepared.candidate.CreatedAt
	}
	if left.prepared.candidate.Source != right.prepared.candidate.Source {
		return left.prepared.candidate.Source < right.prepared.candidate.Source
	}
	return left.prepared.candidate.ResultID < right.prepared.candidate.ResultID
}

func BuildWatchPlan(candidates []WatchCandidate, existingPaths []string, options WatchPlanOptions) WatchPlan {
	kind := strings.ToLower(strings.TrimSpace(options.Kind))
	if kind == "movie" {
		kind = "movie"
	} else {
		kind = "tv"
	}
	defaultSeason := options.DefaultSeason
	if defaultSeason < 1 {
		defaultSeason = 1
	}
	plan := WatchPlan{Kind: kind}
	existing := map[string]bool{}
	for _, value := range existingPaths {
		info := ParseMedia(value, defaultSeason)
		if !info.IsVideo {
			continue
		}
		unit := MediaUnit(kind, info)
		if unit == "" {
			continue
		}
		unit = ResolveUnit(unit, options.Align)
		existing[unit] = true
	}
	if kind == "movie" && len(existing) > 0 {
		existing["MOVIE"] = true
	}
	for unit := range existing {
		plan.ExistingUnits = append(plan.ExistingUnits, unit)
	}
	SortUnits(plan.ExistingUnits)

	prepared := make([]preparedWatchCandidate, 0, len(candidates))
	available := map[string]bool{}
	unalignedCount := 0
	for _, candidate := range candidates {
		preparedCandidate := prepareWatchCandidate(candidate, options, defaultSeason)
		prepared = append(prepared, preparedCandidate)
		unalignedCount += preparedCandidate.unalignedCount
		for unit := range preparedCandidate.units {
			if !options.SkipUnits[unit] {
				available[unit] = true
			}
		}
	}
	if len(options.SkipUnits) > 0 {
		plan.Notes = append(plan.Notes, "已按「已看」跳过相应单元，不再转存与下载")
	}
	if unalignedCount > 0 {
		plan.Notes = append(plan.Notes,
			"有单元对不上号，为避免重复转存已跳过；确认对应关系后可重新预览")
	}
	for unit := range available {
		plan.AvailableUnits = append(plan.AvailableUnits, unit)
	}
	SortUnits(plan.AvailableUnits)
	plan.MissingUnits = append([]string(nil), plan.AvailableUnits...)
	missingSet := watchMissingSet(available, existing)
	filteredMissing := plan.MissingUnits[:0]
	for _, unit := range plan.MissingUnits {
		if !existing[unit] && missingSet[unit] {
			filteredMissing = append(filteredMissing, unit)
		}
	}
	plan.MissingUnits = filteredMissing

	ranked := make([]rankedWatchCandidate, 0, len(prepared))
	for _, candidate := range prepared {
		if candidate.skipReason != "" {
			plan.Candidates = append(plan.Candidates, WatchCandidateSummary{
				ID: candidate.candidate.ID, Title: candidate.candidate.Title,
				ShareURL: candidate.candidate.ShareURL, CreatedAt: candidate.candidate.CreatedAt,
				UnitsTotal: candidate.unitsTotal, SkipReason: candidate.skipReason,
			})
			continue
		}
		item := rankPreparedWatchCandidate(candidate, missingSet)
		finishWatchRanking(&item, candidate.unitsTotal)
		ranked = append(ranked, item)
	}
	sort.SliceStable(ranked, func(i, j int) bool { return watchLessRanked(ranked[i], ranked[j]) })

	maxCandidates := options.MaxCandidates
	if maxCandidates <= 0 {
		maxCandidates = 4
	}
	planned := map[string]watchPlanEntry{}
	usedCandidates := 0
	for _, item := range ranked {
		fresh := map[string]watchPlanEntry{}
		for unit, entry := range item.picks {
			if _, alreadyPlanned := planned[unit]; !existing[unit] && !alreadyPlanned {
				fresh[unit] = entry
			}
		}
		summary := WatchCandidateSummary{
			ID: item.prepared.candidate.ID, Title: item.prepared.candidate.Title,
			ShareURL: item.prepared.candidate.ShareURL, CreatedAt: item.prepared.candidate.CreatedAt,
			UnitsTotal: item.prepared.unitsTotal, UnitsCovered: len(fresh),
			Edition: item.edition, QualityText: item.quality,
		}
		switch {
		case len(fresh) == 0:
			summary.UnitsCovered = 0
			summary.SkipReason = "缺失集已由更优候选覆盖"
		case usedCandidates >= maxCandidates:
			summary.UnitsCovered = 0
			summary.SkipReason = "超出候选数上限，本次未采用"
		default:
			usedCandidates++
			for unit, entry := range fresh {
				planned[unit] = entry
				summary.PickedUnits = append(summary.PickedUnits, unit)
			}
			SortUnits(summary.PickedUnits)
		}
		plan.Candidates = append(plan.Candidates, summary)
	}
	units := make([]string, 0, len(planned))
	for unit := range planned {
		units = append(units, unit)
	}
	SortUnits(units)
	for _, unit := range units {
		entry := planned[unit]
		plan.Saves = append(plan.Saves, WatchSave{
			Unit: unit, File: entry.file, CandidateID: entry.candidateID,
			PwdID: entry.pwdID, Stoken: entry.stoken, ShareURL: entry.shareURL,
			CandidateTitle: entry.candidateName, Quality: entry.quality,
			QualityText: entry.qualityText,
		})
	}
	if options.MaxSaves > 0 && len(plan.Saves) > options.MaxSaves {
		plan.DroppedByCap = len(plan.Saves) - options.MaxSaves
		plan.Saves = plan.Saves[:options.MaxSaves]
		plan.Notes = append(plan.Notes,
			"本次缺失超出单次上限，剩余单元下次继续")
	}
	if len(plan.AvailableUnits) == 0 {
		plan.Notes = append(plan.Notes, "候选分享里没有解析出可用单元")
	}
	if kind == "movie" && existing["MOVIE"] {
		plan.Notes = append(plan.Notes, "目标目录已有视频文件，电影不重复转存")
	}
	return plan
}
