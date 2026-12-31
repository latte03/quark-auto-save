package quark

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type AlignItem struct {
	Path           string
	Unit           string
	Kind           string
	Season         int
	Episode        int
	Date           string
	Part           string
	Group          string
	Origin         string
	Strong         bool
	SeasonExplicit bool
}

type AlignOptions struct {
	DefaultSeason    int
	Pubdate          string
	ExpectedEpisodes int
	CadenceDays      int
	StoredAliases    map[string]string
	StoredMode       string
}

type AliasLearn struct {
	Alias     string
	Canonical string
	Why       string
}

type Anchor struct {
	Date    string
	Episode int
}

type AlignResult struct {
	Mode      string
	Aliases   map[string]string
	Learned   []AliasLearn
	Anchors   []Anchor
	StepDays  int
	Unaligned []string
	Notes     []string
	Structure map[string]string
}

var (
	reAlignEpisodeUnit = regexp.MustCompile(`^S(\d{1,4})E(\d{1,4})(?:-(上|中|下))?$`)
	reAlignDateUnit    = regexp.MustCompile(`^D(\d{8})(?:-(上|中|下))?$`)
)

func AlignItemsFromPaths(paths []string, kind string, defaultSeason int, origin string) []AlignItem {
	out := make([]AlignItem, 0, len(paths))
	for _, value := range paths {
		info := ParseMedia(value, defaultSeason)
		unit := MediaUnit(kind, info)
		if unit == "" {
			continue
		}
		base, part := splitAlignPart(unit)
		item := AlignItem{
			Path: value, Unit: unit, Kind: "episode", Season: info.Season,
			Episode: info.Episode, Date: info.Date, Part: part,
			Group: path.Dir(strings.ReplaceAll(value, `\`, `/`)), Origin: origin,
			Strong:         info.EpisodeSrc == "sxxeyy" || info.EpisodeSrc == "ep" || info.EpisodeSrc == "cn_ji",
			SeasonExplicit: info.EpisodeSrc == "sxxeyy" || info.SeasonMarker,
		}
		if match := reAlignEpisodeUnit.FindStringSubmatch(base); len(match) == 4 {
			item.Season, _ = strconv.Atoi(match[1])
			item.Episode, _ = strconv.Atoi(match[2])
		} else if match := reAlignDateUnit.FindStringSubmatch(base); len(match) == 3 {
			item.Kind, item.Date = "date", match[1]
		}
		if item.Kind == "date" {
			item.Season = info.Season
		}
		out = append(out, item)
	}
	return out
}

func splitAlignPart(unit string) (string, string) {
	for _, part := range []string{"-上", "-中", "-下"} {
		if strings.HasSuffix(unit, part) {
			return strings.TrimSuffix(unit, part), strings.TrimPrefix(part, "-")
		}
	}
	return unit, ""
}

func alignUnitSort(unit string) (int, int, int) {
	base, part := splitAlignPart(unit)
	partOrder := map[string]int{"上": 1, "中": 2, "下": 3}[part]
	if match := reAlignEpisodeUnit.FindStringSubmatch(base); len(match) == 4 {
		season, _ := strconv.Atoi(match[1])
		episode, _ := strconv.Atoi(match[2])
		return 1, season*10000 + episode, partOrder
	}
	if match := reAlignDateUnit.FindStringSubmatch(base); len(match) == 3 {
		date, _ := strconv.Atoi(match[1])
		return 2, date, partOrder
	}
	return 999, 999999999, partOrder
}

func SortUnits(units []string) {
	sort.SliceStable(units, func(i, j int) bool {
		leftKind, leftValue, leftPart := alignUnitSort(units[i])
		rightKind, rightValue, rightPart := alignUnitSort(units[j])
		if leftKind != rightKind {
			return leftKind < rightKind
		}
		if leftValue != rightValue {
			return leftValue < rightValue
		}
		return leftPart < rightPart
	})
}

func (r *AlignResult) addAlias(alias, canonical, why string) {
	if alias == "" || canonical == "" || alias == canonical {
		return
	}
	if previous, ok := r.Aliases[alias]; ok {
		if previous != canonical {
			r.conflict(fmt.Sprintf("别名 %s 同时指向 %s 与 %s", alias, previous, canonical))
		}
		return
	}
	if previous, ok := r.Aliases[canonical]; ok && previous == alias {
		r.conflict(fmt.Sprintf("别名 %s 与 %s 形成循环映射", alias, canonical))
		return
	}
	for existingAlias, existingCanonical := range r.Aliases {
		if existingCanonical == canonical && existingAlias != alias {
			r.conflict(fmt.Sprintf("单元 %s 同时对应 %s 与 %s", canonical, existingAlias, alias))
			return
		}
	}
	r.Aliases[alias] = canonical
	r.Learned = append(r.Learned, AliasLearn{Alias: alias, Canonical: canonical, Why: why})
}

func addAlignPair(result *AlignResult, dateUnit, episodeUnit, why string) {
	if result.Mode == "date" {
		result.addAlias(episodeUnit, dateUnit, why)
		return
	}
	result.addAlias(dateUnit, episodeUnit, why)
}

func (r *AlignResult) conflict(message string) {
	if !alignContains(r.Notes, message) {
		r.Notes = append(r.Notes, message)
	}
}

func alignContains(values []string, value string) bool {
	for _, current := range values {
		if current == value {
			return true
		}
	}
	return false
}

func addUnaligned(result *AlignResult, unit string) {
	if unit == "" || alignContains(result.Unaligned, unit) {
		return
	}
	result.Unaligned = append(result.Unaligned, unit)
}

func normalizeAlignStructure(items []AlignItem, defaultSeason int) ([]AlignItem, []string, map[string]string) {
	notes := []string{}
	mapping := map[string]string{}
	explicitSeasons := map[int]bool{}
	for _, item := range items {
		if item.SeasonExplicit && item.Season > 0 {
			explicitSeasons[item.Season] = true
		}
	}
	seasonHint := 0
	if len(explicitSeasons) == 1 {
		for season := range explicitSeasons {
			if season != defaultSeason {
				seasonHint = season
			}
		}
	}
	bareBases := map[string]bool{}
	for _, item := range items {
		base, part := splitAlignPart(item.Unit)
		if part == "" {
			bareBases[base] = true
		}
	}
	out := make([]AlignItem, 0, len(items))
	for _, item := range items {
		base, part := splitAlignPart(item.Unit)
		unit := item.Unit
		season := item.Season
		switch {
		case seasonHint > 0 && !item.SeasonExplicit && item.Kind == "episode" && season == defaultSeason:
			season = seasonHint
			unit = fmt.Sprintf("S%02dE%02d", season, item.Episode)
			if part != "" {
				unit += "-" + part
			}
			notes = append(notes, fmt.Sprintf("未写季号的文件按已出现的第 %d 季归一", seasonHint))
		case part != "" && bareBases[base]:
			unit = base
			notes = append(notes, fmt.Sprintf("%s 一边是整集、一边标了分集，按整集对齐", base))
		}
		if unit != item.Unit {
			mapping[item.Unit] = unit
		}
		item.Unit, item.Season = unit, season
		_, item.Part = splitAlignPart(unit)
		out = append(out, item)
	}
	sort.Strings(notes)
	return out, uniqueStrings(notes), mapping
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func alignDate(value string) (time.Time, bool) {
	if len(value) != 8 {
		return time.Time{}, false
	}
	parsed, err := time.Parse("20060102", value)
	return parsed, err == nil
}

func alignDays(left, right string) (int, bool) {
	first, firstOK := alignDate(left)
	second, secondOK := alignDate(right)
	if !firstOK || !secondOK {
		return 0, false
	}
	return int(second.Sub(first).Hours() / 24), true
}

func sameAlignAnchor(left, right Anchor) bool {
	return left.Date == right.Date && left.Episode == right.Episode
}

func upsertAnchor(anchors []Anchor, result *AlignResult, date string, episode int) []Anchor {
	if episode < 1 || episode > 2000 {
		result.conflict(fmt.Sprintf("%s 指向无效集号 %d", date, episode))
		return anchors
	}
	for _, anchor := range anchors {
		if anchor.Date == date && anchor.Episode != episode {
			result.conflict(fmt.Sprintf("%s 同时对应第 %d 集与第 %d 集", date, anchor.Episode, episode))
			return anchors
		}
		if anchor.Episode == episode && anchor.Date != date {
			result.conflict(fmt.Sprintf("第 %d 集同时对应 %s 与 %s", episode, anchor.Date, date))
			return anchors
		}
	}
	for _, anchor := range anchors {
		if sameAlignAnchor(anchor, Anchor{Date: date, Episode: episode}) {
			return anchors
		}
	}
	return append(anchors, Anchor{Date: date, Episode: episode})
}

func alignOrderPairs(items []AlignItem, result *AlignResult, anchors []Anchor, scope string) []Anchor {
	dates := map[string]bool{}
	episodes := map[string]bool{}
	for _, item := range items {
		if item.Kind == "date" {
			dates[item.Unit] = true
		} else if item.Kind == "episode" {
			episodes[item.Unit] = true
		}
	}
	if len(dates) == 0 || len(dates) != len(episodes) {
		return anchors
	}
	dateUnits := make([]string, 0, len(dates))
	for unit := range dates {
		dateUnits = append(dateUnits, unit)
	}
	SortUnits(dateUnits)
	episodeUnits := make([]string, 0, len(episodes))
	for unit := range episodes {
		episodeUnits = append(episodeUnits, unit)
	}
	SortUnits(episodeUnits)
	if len(dateUnits) < 1 {
		return anchors
	}
	_, firstEpisode, _ := alignUnitSort(episodeUnits[0])
	firstEpisode %= 10000
	episodeNumbers := make([]int, 0, len(episodeUnits))
	seasons := map[int]bool{}
	for _, unit := range episodeUnits {
		kind, value, _ := alignUnitSort(unit)
		if kind == 1 {
			seasons[value/10000] = true
		}
		number := value % 10000
		episodeNumbers = append(episodeNumbers, number)
	}
	if len(seasons) != 1 {
		return anchors
	}
	for index := 0; index < len(dateUnits); index++ {
		if episodeNumbers[index] != firstEpisode+index {
			return anchors
		}
	}
	for index, dateUnit := range dateUnits {
		base, _ := splitAlignPart(dateUnit)
		episodeBase, part := splitAlignPart(episodeUnits[index])
		if match := reAlignDateUnit.FindStringSubmatch(base); len(match) == 3 {
			episodeKind, value, _ := alignUnitSort(episodeBase)
			if episodeKind == 1 {
				before := len(anchors)
				anchors = upsertAnchor(anchors, result, match[1], value%10000)
				if len(anchors) > before || containsAnchor(anchors, match[1], value%10000) {
					episodeUnit := episodeBase
					if part != "" {
						episodeUnit += "-" + part
					}
					addAlignPair(result, dateUnit, episodeUnit,
						fmt.Sprintf("%s里日期与集号数量一致，按顺序配对", scope))
				}
			}
		}
	}
	return anchors
}

func alignCadenceStart(anchors []Anchor, step int) (time.Time, bool) {
	if step < 1 || len(anchors) == 0 {
		return time.Time{}, false
	}
	var start time.Time
	for _, anchor := range anchors {
		day, ok := alignDate(anchor.Date)
		if !ok || anchor.Episode < 1 {
			return time.Time{}, false
		}
		current := day.AddDate(0, 0, -(anchor.Episode-1)*step)
		if start.IsZero() {
			start = current
		} else if !start.Equal(current) {
			return time.Time{}, false
		}
	}
	return start, true
}

func cadenceFits(items []AlignItem, anchors []Anchor, step, expected int) (time.Time, bool) {
	start, ok := alignCadenceStart(anchors, step)
	if !ok {
		return time.Time{}, false
	}
	dateToEpisode := map[string]int{}
	episodeToDate := map[int]string{}
	for _, anchor := range anchors {
		dateToEpisode[anchor.Date] = anchor.Episode
		episodeToDate[anchor.Episode] = anchor.Date
	}
	limit := expected + 2
	for _, item := range items {
		if item.Date != "" {
			day, dayOK := alignDate(item.Date)
			if !dayOK {
				continue
			}
			diff := int(day.Sub(start).Hours() / 24)
			if diff < 0 || diff%step != 0 {
				return time.Time{}, false
			}
			episode := diff/step + 1
			if expected > 0 && episode > limit {
				return time.Time{}, false
			}
			if previous, exists := dateToEpisode[item.Date]; exists && previous != episode {
				return time.Time{}, false
			}
			if previousDate, exists := episodeToDate[episode]; exists && previousDate != item.Date {
				return time.Time{}, false
			}
		}
		if item.Kind == "episode" && item.Episode > 0 {
			if expected > 0 && item.Episode > limit {
				return time.Time{}, false
			}
			day := start.AddDate(0, 0, (item.Episode-1)*step).Format("20060102")
			if previousDate, exists := episodeToDate[item.Episode]; exists && previousDate != day {
				return time.Time{}, false
			}
			if previousEpisode, exists := dateToEpisode[day]; exists && previousEpisode != item.Episode {
				return time.Time{}, false
			}
		}
	}
	return start, true
}

func alignInferCadence(
	items []AlignItem,
	anchors []Anchor,
	expected, explicit int,
	mode string,
	aliases map[string]string,
) (int, time.Time) {
	if len(anchors) == 0 {
		return 0, time.Time{}
	}
	needsConversion := false
	for _, item := range items {
		if aliases[item.Unit] != "" {
			continue
		}
		needs := mode == "date" && item.Kind == "episode"
		if mode != "date" {
			needs = item.Date != "" && item.Kind == "date"
		}
		if !needs {
			continue
		}
		anchored := false
		for _, anchor := range anchors {
			if item.Date == anchor.Date {
				anchored = true
				break
			}
		}
		if !anchored && item.Date != "" {
			needsConversion = true
			break
		}
		if mode == "date" && item.Kind == "episode" {
			needsConversion = true
			break
		}
	}
	candidates := []int{}
	if explicit > 0 {
		candidates = []int{explicit}
	} else {
		if !needsConversion && len(anchors) < 2 {
			return 0, time.Time{}
		}
		for step := 1; step <= 31; step++ {
			candidates = append(candidates, step)
		}
	}
	type match struct {
		step  int
		start time.Time
	}
	valid := []match{}
	for _, step := range candidates {
		if start, ok := cadenceFits(items, anchors, step, expected); ok {
			valid = append(valid, match{step: step, start: start})
		}
	}
	if len(valid) != 1 {
		return 0, time.Time{}
	}
	return valid[0].step, valid[0].start
}

func Align(items []AlignItem, options AlignOptions) AlignResult {
	defaultSeason := options.DefaultSeason
	if defaultSeason < 1 {
		defaultSeason = 1
	}
	mode := options.StoredMode
	if mode != "episode" && mode != "date" {
		mode = "episode"
	}
	result := AlignResult{
		Mode: mode, Aliases: map[string]string{}, Structure: map[string]string{},
	}
	for alias, canonical := range options.StoredAliases {
		if alias != "" && canonical != "" && alias != canonical {
			result.Aliases[alias] = canonical
		}
	}
	items, notes, structure := normalizeAlignStructure(items, defaultSeason)
	result.Notes = append(result.Notes, notes...)
	for from, to := range structure {
		result.Structure[from] = to
	}

	anchors := []Anchor{}
	for _, item := range items {
		if item.Date == "" || item.Episode < 1 {
			continue
		}
		dateUnit := "D" + item.Date
		if item.Part != "" {
			dateUnit += "-" + item.Part
		}
		season := item.Season
		if season < 1 {
			season = defaultSeason
		}
		episodeUnit := fmt.Sprintf("S%02dE%02d", season, item.Episode)
		if item.Part != "" {
			episodeUnit += "-" + item.Part
		}
		before := len(anchors)
		anchors = upsertAnchor(anchors, &result, item.Date, item.Episode)
		if len(anchors) > before || containsAnchor(anchors, item.Date, item.Episode) {
			addAlignPair(&result, dateUnit, episodeUnit, "同一个文件名里同时有日期和集号")
		}
	}

	grouped := map[string][]AlignItem{}
	groupKeys := []string{}
	for _, item := range items {
		key := item.Origin + "\x00" + item.Group
		if _, exists := grouped[key]; !exists {
			groupKeys = append(groupKeys, key)
		}
		grouped[key] = append(grouped[key], item)
	}
	sort.Strings(groupKeys)
	for _, key := range groupKeys {
		scope := "同一目录"
		if strings.HasSuffix(key, "\x00") || strings.HasSuffix(key, "\x00.") {
			scope = "同一来源"
		}
		anchors = alignOrderPairs(grouped[key], &result, anchors, scope)
	}

	if options.Pubdate != "" {
		if _, ok := alignDate(options.Pubdate); ok &&
			!containsAnchor(anchors, options.Pubdate, 1) {
			conflict := false
			for _, anchor := range anchors {
				if anchor.Date == options.Pubdate || anchor.Episode == 1 {
					conflict = true
					break
				}
			}
			if !conflict {
				anchors = append(anchors, Anchor{Date: options.Pubdate, Episode: 1})
			}
		}
	}
	sort.SliceStable(anchors, func(i, j int) bool {
		if anchors[i].Date != anchors[j].Date {
			return anchors[i].Date < anchors[j].Date
		}
		return anchors[i].Episode < anchors[j].Episode
	})
	result.Anchors = append(result.Anchors, anchors...)
	step, start := alignInferCadence(
		items, anchors, options.ExpectedEpisodes, options.CadenceDays, result.Mode, result.Aliases,
	)
	if options.CadenceDays > 0 && step == 0 {
		result.conflict(fmt.Sprintf("显式节奏 %d 天/集与已有日期或集号冲突", options.CadenceDays))
	}
	result.StepDays = step

	if step > 0 && !start.IsZero() {
		if result.Mode == "date" {
			for _, item := range items {
				if item.Kind != "episode" || item.Episode < 1 {
					continue
				}
				if result.Mode == "date" {
					day := start.AddDate(0, 0, (item.Episode-1)*step).Format("20060102")
					canonical := "D" + day
					if item.Part != "" {
						canonical += "-" + item.Part
					}
					result.addAlias(item.Unit, canonical,
						fmt.Sprintf("按 %d 天/集的播出节奏换算成日期", step))
				}
			}
		} else {
			for _, item := range items {
				if item.Kind != "date" || item.Date == "" {
					continue
				}
				day, _ := alignDate(item.Date)
				episode := int(day.Sub(start).Hours()/24)/step + 1
				if episode < 1 || (options.ExpectedEpisodes > 0 && episode > options.ExpectedEpisodes+2) {
					continue
				}
				canonical := fmt.Sprintf("S%02dE%02d", defaultSeason, episode)
				if item.Season > 0 {
					canonical = fmt.Sprintf("S%02dE%02d", item.Season, episode)
				}
				if item.Part != "" {
					canonical += "-" + item.Part
				}
				result.addAlias(item.Unit, canonical,
					fmt.Sprintf("按 %d 天/集的播出节奏换算为集号", step))
			}
		}
	}

	for _, item := range items {
		if item.Kind != result.Mode && item.Unit != "" {
			resolved := ResolveUnit(item.Unit, result)
			canonicalKind := "episode"
			if strings.HasPrefix(resolved, "D") {
				canonicalKind = "date"
			}
			if canonicalKind != result.Mode {
				addUnaligned(&result, item.Unit)
			}
		}
	}
	sort.SliceStable(result.Unaligned, func(i, j int) bool {
		leftKind, leftValue, leftPart := alignUnitSort(result.Unaligned[i])
		rightKind, rightValue, rightPart := alignUnitSort(result.Unaligned[j])
		if leftKind != rightKind {
			return leftKind < rightKind
		}
		if leftValue != rightValue {
			return leftValue < rightValue
		}
		return leftPart < rightPart
	})
	return result
}

func containsAnchor(anchors []Anchor, date string, episode int) bool {
	for _, anchor := range anchors {
		if anchor.Date == date && anchor.Episode == episode {
			return true
		}
	}
	return false
}

func ResolveUnit(unit string, result AlignResult) string {
	value := unit
	if mapped, ok := result.Structure[value]; ok {
		value = mapped
	}
	seen := map[string]bool{value: true}
	for {
		next, ok := result.Aliases[value]
		if !ok || next == "" || seen[next] {
			break
		}
		value = next
		seen[value] = true
	}
	return value
}
