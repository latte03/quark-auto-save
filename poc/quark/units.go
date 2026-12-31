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

var videoExtensions = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".wmv": true,
	".flv": true, ".ts": true, ".m2ts": true, ".mts": true, ".rmvb": true,
	".rm": true, ".webm": true, ".m4v": true, ".mpg": true, ".mpeg": true,
	".vob": true, ".iso": true, ".f4v": true,
}

var archiveExtensions = map[string]bool{
	".zip": true, ".rar": true, ".7z": true, ".tar": true, ".gz": true, ".tgz": true,
}

type MediaInfo struct {
	Season       int
	Episode      int
	Date         string
	Part         string
	Quality      int
	QualityText  string
	IsVideo      bool
	IsArchive    bool
	EpisodeSrc   string
	SeasonMarker bool
}

func ExtOf(name string) string {
	return strings.ToLower(path.Ext(strings.ReplaceAll(name, `\`, `/`)))
}

func IsVideoName(name string) bool {
	return videoExtensions[ExtOf(name)]
}

func IsArchiveName(name string) bool {
	return archiveExtensions[ExtOf(name)]
}

var (
	reMediaSxxExx  = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])S(\d{1,2})[\s._-]*E[PX]?[\s._-]*(\d{1,4})(?:[^0-9]|$)`)
	reMediaEP      = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])(?:EP|E)[\s._-]*(\d{1,4})(?:[^0-9]|$)`)
	reMediaCN      = regexp.MustCompile(`第\s*([0-9]{1,4}|[零〇一二两三四五六七八九十百]{1,5})\s*([集话話期回])`)
	reMediaLead    = regexp.MustCompile(`^[\s\[【(（]*0*(\d{1,3})(?:[^0-9]|$)`)
	reMediaBracket = regexp.MustCompile(`[\[【(（]\s*0*(\d{1,3})\s*[\]】)）]`)
	reMediaNumber  = regexp.MustCompile(`(?:^|[.\-_ ])0*(\d{1,3})(?:$|[.\-_ ])`)

	reMediaQuality = regexp.MustCompile(`(?i)4k|8k|2160p?|1080[pi]?|720p?|480p|uhd|fhd|hdr(?:10\+?)?|dolby|dv|remux|blu-?ray|bdrip|web-?dl|webrip|hdtv|x\.?26[45]|h\.?26[45]|hevc|avc|aac|dts|ac3|10bit|60fps|60帧`)
	reMediaDate    = regexp.MustCompile(`(?i)(?:^|[^0-9])D?((?:19|20)\d{2})[.\-_]?(\d{2})[.\-_]?(\d{2})(?:$|[^0-9])`)
	reMediaPart    = regexp.MustCompile(`[（(]\s*(上|下|中)\s*[)）]|期\s*(上|下|中)|(上|下|中)集|[-_]\s*(上|下|中)\s*(?:$|[.\s])`)
	reSeasonS      = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])S(\d{1,2})(?:$|[^0-9])`)
	reSeasonWord   = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])SEASON[\s._-]*(\d{1,2})(?:$|[^0-9])`)
	reSeasonCN     = regexp.MustCompile(`第\s*([0-9]{1,2}|[一二两三四五六七八九十]{1,3})\s*季`)
)

func chineseNumber(text string) (int, bool) {
	digits := map[rune]int{'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	text = strings.TrimSpace(text)
	if value, err := strconv.Atoi(text); err == nil {
		return value, true
	}
	if text == "" {
		return 0, false
	}
	total, current := 0, 0
	onlyDigits := true
	for _, char := range text {
		if value, ok := digits[char]; ok {
			current = value
			continue
		}
		onlyDigits = false
		switch char {
		case '十':
			if current == 0 {
				current = 1
			}
			total += current * 10
			current = 0
		case '百':
			if current == 0 {
				current = 1
			}
			total += current * 100
			current = 0
		default:
			return 0, false
		}
	}
	if onlyDigits {
		value := 0
		for _, char := range text {
			value = value*10 + digits[char]
		}
		return value, true
	}
	return total + current, true
}

func validMediaEpisode(value int) bool { return value >= 1 && value <= 2000 }

func mediaEpisodeFromName(name string) (int, string) {
	stem := strings.TrimSuffix(name, path.Ext(name))
	upper := strings.ToUpper(stem)
	if match := reMediaSxxExx.FindStringSubmatch(upper); len(match) == 3 {
		value, _ := strconv.Atoi(match[2])
		if validMediaEpisode(value) {
			return value, "sxxeyy"
		}
	}
	if match := reMediaEP.FindStringSubmatch(upper); len(match) == 2 {
		value, _ := strconv.Atoi(match[1])
		if validMediaEpisode(value) {
			return value, "ep"
		}
	}
	if match := reMediaCN.FindStringSubmatch(stem); len(match) == 3 {
		value, ok := chineseNumber(match[1])
		if ok && validMediaEpisode(value) {
			if match[2] == "期" {
				return value, "cn_qi"
			}
			return value, "cn_ji"
		}
	}
	for _, match := range reMediaBracket.FindAllStringSubmatchIndex(stem, -1) {
		value, _ := strconv.Atoi(stem[match[2]:match[3]])
		if !validMediaEpisode(value) {
			continue
		}
		if match[1] >= len(stem) {
			return value, "bracket_suffix"
		}
		return value, "bracket"
	}
	if match := reMediaLead.FindStringSubmatch(stem); len(match) == 2 {
		value, _ := strconv.Atoi(match[1])
		rest := strings.ToUpper(strings.TrimSpace(stem[len(match[0])-1:]))
		badAfter := []string{"FPS", "FRAME", "P", "K", "KBPS", "MBPS", "BIT", "HZ", "GB", "MB", "KB"}
		bad := false
		for _, prefix := range badAfter {
			if strings.HasPrefix(rest, prefix) {
				bad = true
				break
			}
		}
		if !bad && !badBareMediaNumber(value) && validMediaEpisode(value) {
			return value, "lead"
		}
	}
	cleaned := reMediaQuality.ReplaceAllString(stem, " ")
	cleaned = reMediaDate.ReplaceAllString(cleaned, " ")
	if match := reMediaNumber.FindStringSubmatch(cleaned); len(match) == 2 {
		value, _ := strconv.Atoi(match[1])
		if !badBareMediaNumber(value) && validMediaEpisode(value) {
			return value, "lead"
		}
	}
	return 0, ""
}

func badBareMediaNumber(value int) bool {
	if value >= 1900 && value <= 2099 {
		return true
	}
	switch value {
	case 264, 265, 480, 720, 1080, 2160:
		return true
	default:
		return false
	}
}

func mediaSeasonFromText(text string) int {
	for _, expression := range []*regexp.Regexp{reSeasonS, reSeasonWord, reSeasonCN} {
		match := expression.FindStringSubmatch(text)
		if len(match) != 2 {
			continue
		}
		value, ok := chineseNumber(match[1])
		if ok && value >= 1 && value <= 50 {
			return value
		}
	}
	return 0
}

func mediaDateFromName(name string) string {
	stem := strings.TrimSuffix(name, path.Ext(name))
	for _, match := range reMediaDate.FindAllStringSubmatch(stem, -1) {
		if len(match) != 4 {
			continue
		}
		value := match[1] + match[2] + match[3]
		if _, err := time.Parse("20060102", value); err == nil {
			return value
		}
	}
	return ""
}

func mediaPartFromName(name string) string {
	match := reMediaPart.FindStringSubmatch(name)
	for _, value := range match {
		if value == "上" || value == "中" || value == "下" {
			return value
		}
	}
	return ""
}

var mediaQualityLabels = []struct {
	prefix string
	score  int
	labels []string
}{
	{"4K", 40, []string{"4K", "2160P", "2160", "UHD"}},
	{"1080P", 30, []string{"1080P", "FHD", "1080"}},
	{"720P", 20, []string{"720P"}},
}

func qualityScore(text string) int {
	upper := strings.ToUpper(text)
	score := 0
	for _, quality := range mediaQualityLabels {
		matched := false
		for _, label := range quality.labels {
			if strings.Contains(upper, label) {
				matched = true
				break
			}
		}
		if matched {
			score = quality.score
			break
		}
	}
	for _, bonus := range []struct {
		words []string
		score int
	}{
		{[]string{"HDR", "杜比视界", "DOLBY"}, 6},
		{[]string{"60FPS", "60帧"}, 5},
		{[]string{"高码率", "高码"}, 4},
		{[]string{"REMUX", "原盘", "蓝光"}, 5},
		{[]string{"中字", "中文字幕", "双字"}, 3},
		{[]string{"国语", "国配"}, 2},
		{[]string{"臻彩"}, 2},
	} {
		for _, word := range bonus.words {
			if strings.Contains(upper, word) {
				score += bonus.score
				break
			}
		}
	}
	return score
}

func qualityLabel(text string) string {
	upper := strings.ToUpper(text)
	labels := make([]string, 0, 6)
	for _, quality := range mediaQualityLabels {
		for _, label := range quality.labels {
			if strings.Contains(upper, label) {
				labels = append(labels, quality.prefix)
				break
			}
		}
		if len(labels) > 0 {
			break
		}
	}
	for _, item := range []struct {
		words []string
		label string
	}{
		{[]string{"HDR"}, "HDR"},
		{[]string{"DV", "杜比视界", "DOLBY"}, "DV"},
		{[]string{"60FPS", "60帧"}, "60fps"},
		{[]string{"高码率", "高码"}, "高码率"},
		{[]string{"REMUX", "原盘"}, "原盘"},
	} {
		for _, word := range item.words {
			if strings.Contains(upper, word) {
				labels = append(labels, item.label)
				break
			}
		}
	}
	return strings.Join(labels, "·")
}

func PreferenceBonus(text, preference string) int {
	upper := strings.ToUpper(text)
	switch strings.ToLower(strings.TrimSpace(preference)) {
	case "4k":
		if strings.Contains(upper, "4K") || strings.Contains(upper, "2160") || strings.Contains(upper, "UHD") {
			return 15
		}
	case "1080p":
		if strings.Contains(upper, "1080") || strings.Contains(upper, "FHD") {
			return 15
		}
		if strings.Contains(upper, "4K") || strings.Contains(upper, "2160") || strings.Contains(upper, "UHD") {
			return -10
		}
	}
	return 0
}

func ParseMedia(relPath string, defaultSeason int) MediaInfo {
	if defaultSeason < 1 {
		defaultSeason = 1
	}
	normalized := strings.ReplaceAll(relPath, `\`, `/`)
	name := path.Base(normalized)
	parent := path.Dir(normalized)
	info := MediaInfo{
		IsVideo: IsVideoName(name), IsArchive: IsArchiveName(name),
		Date: mediaDateFromName(name), Part: mediaPartFromName(name),
		Quality: qualityScore(normalized), QualityText: qualityLabel(normalized),
	}
	season := 0
	if match := reMediaSxxExx.FindStringSubmatch(strings.ToUpper(name)); len(match) == 3 {
		value, _ := strconv.Atoi(match[1])
		if value >= 1 && value <= 50 {
			season = value
		}
		episode, _ := strconv.Atoi(match[2])
		if validMediaEpisode(episode) {
			info.Episode, info.EpisodeSrc = episode, "sxxeyy"
		}
	}
	if info.Episode == 0 {
		info.Episode, info.EpisodeSrc = mediaEpisodeFromName(name)
	}
	if season == 0 {
		season = mediaSeasonFromText(normalized)
	}
	if info.Episode == 0 && parent != "." && parent != "" {
		info.Episode, info.EpisodeSrc = mediaEpisodeFromName(path.Base(parent))
		if info.Episode == 0 {
			if match := reMediaSxxExx.FindStringSubmatch(strings.ToUpper(parent)); len(match) == 3 {
				episode, _ := strconv.Atoi(match[2])
				value, _ := strconv.Atoi(match[1])
				if validMediaEpisode(episode) && value >= 1 && value <= 50 {
					info.Episode, info.EpisodeSrc, season = episode, "sxxeyy", value
				}
			}
		}
	}
	if info.Episode > 0 && season == 0 {
		season = defaultSeason
	}
	if info.Episode == 0 {
		season = 0
	}
	info.Season = season
	info.SeasonMarker = reSeasonS.MatchString(normalized) ||
		reSeasonWord.MatchString(normalized) || reSeasonCN.MatchString(normalized)
	return info
}

func MediaUnit(kind string, info MediaInfo) string {
	if strings.EqualFold(strings.TrimSpace(kind), "movie") {
		return "MOVIE"
	}
	suffix := ""
	if info.Part != "" {
		suffix = "-" + info.Part
	}
	weak := info.EpisodeSrc == "cn_qi" || info.EpisodeSrc == "bracket_suffix" || info.EpisodeSrc == "lead"
	if info.Date != "" && (info.Episode == 0 || weak) {
		return "D" + info.Date + suffix
	}
	if info.Episode > 0 {
		return fmt.Sprintf("S%02dE%02d", info.Season, info.Episode) + suffix
	}
	if info.Date != "" {
		return "D" + info.Date + suffix
	}
	return ""
}

func PrettyUnit(unit string) string {
	if unit == "MOVIE" {
		return "正片"
	}
	if match := regexp.MustCompile(`^S(\d+)E(\d+)(?:-(上|中|下))?$`).FindStringSubmatch(unit); len(match) == 4 {
		season, _ := strconv.Atoi(match[1])
		episode, _ := strconv.Atoi(match[2])
		value := fmt.Sprintf("S%02dE%02d", season, episode)
		if season == 1 {
			value = fmt.Sprintf("第%d集", episode)
		}
		if match[3] != "" {
			value += "（" + match[3] + "）"
		}
		return value
	}
	if match := regexp.MustCompile(`^D(\d{4})(\d{2})(\d{2})(?:-(上|中|下))?$`).FindStringSubmatch(unit); len(match) == 5 {
		month, _ := strconv.Atoi(match[2])
		day, _ := strconv.Atoi(match[3])
		value := fmt.Sprintf("%d月%d日", month, day)
		if match[4] != "" {
			value += "（" + match[4] + "）"
		}
		return value
	}
	return unit
}

func ParseSkipUnits(spec string, defaultSeason int) ([]string, error) {
	if defaultSeason < 1 {
		defaultSeason = 1
	}
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	text := strings.NewReplacer("，", ",", "；", ",", "、", ",", "～", "~", "—", "-", "–", "-", "至", "-", "到", "-").Replace(spec)
	units := map[string]bool{}
	for position, raw := range strings.Split(text, ",") {
		field := strings.TrimSpace(raw)
		if field == "" {
			return nil, fmt.Errorf("第 %d 段为空", position+1)
		}
		field = regexp.MustCompile(`\s*-\s*`).ReplaceAllString(field, "-")
		field = regexp.MustCompile(`\s*~\s*`).ReplaceAllString(field, "~")
		for _, token := range strings.Fields(field) {
			added, err := parseWatchSkipToken(strings.ToUpper(token), defaultSeason)
			if err != nil {
				return nil, fmt.Errorf("第 %d 段 %q %v", position+1, raw, err)
			}
			for _, unit := range added {
				units[unit] = true
			}
		}
	}
	out := make([]string, 0, len(units))
	for unit := range units {
		out = append(out, unit)
	}
	sort.Slice(out, func(i, j int) bool {
		leftSeason, leftEpisode := skipUnitNumbers(out[i])
		rightSeason, rightEpisode := skipUnitNumbers(out[j])
		if leftSeason != rightSeason {
			return leftSeason < rightSeason
		}
		return leftEpisode < rightEpisode
	})
	return out, nil
}

func parseWatchSkipToken(token string, defaultSeason int) ([]string, error) {
	if match := regexp.MustCompile(`^S(\d{1,2})E(\d{1,4})(?:[-~](?:S(\d{1,2}))?E?(\d{1,4}))?$`).FindStringSubmatch(token); len(match) == 5 {
		season, _ := strconv.Atoi(match[1])
		low, _ := strconv.Atoi(match[2])
		high := low
		if match[4] != "" {
			high, _ = strconv.Atoi(match[4])
		}
		if match[3] != "" {
			endSeason, _ := strconv.Atoi(match[3])
			if endSeason != season {
				return nil, fmt.Errorf("不支持跨季区间")
			}
		}
		return expandSkipRange(season, low, high)
	}
	if match := regexp.MustCompile(`^(?:EP|E)(\d{1,4})(?:[-~](?:EP|E)?(\d{1,4}))?$`).FindStringSubmatch(token); len(match) == 3 {
		low, _ := strconv.Atoi(match[1])
		high := low
		if match[2] != "" {
			high, _ = strconv.Atoi(match[2])
		}
		return expandSkipRange(defaultSeason, low, high)
	}
	if match := regexp.MustCompile(`^第?(\d{1,4})(?:[-~](\d{1,4}))?[集话]?$`).FindStringSubmatch(token); len(match) == 3 {
		low, _ := strconv.Atoi(match[1])
		high := low
		if match[2] != "" {
			high, _ = strconv.Atoi(match[2])
		}
		return expandSkipRange(defaultSeason, low, high)
	}
	return nil, fmt.Errorf("无法识别")
}

func expandSkipRange(season, low, high int) ([]string, error) {
	if season < 1 || season > 50 {
		return nil, fmt.Errorf("季号必须在 1–50")
	}
	if low < 1 || high < 1 || low > 2000 || high > 2000 {
		return nil, fmt.Errorf("集号必须在 1–2000")
	}
	if high < low {
		return nil, fmt.Errorf("区间起点大于终点")
	}
	if high-low+1 > 500 {
		return nil, fmt.Errorf("单段跨度不能超过 500 集")
	}
	out := make([]string, 0, high-low+1)
	for episode := low; episode <= high; episode++ {
		out = append(out, fmt.Sprintf("S%02dE%02d", season, episode))
	}
	return out, nil
}

func skipUnitNumbers(unit string) (int, int) {
	var season, episode int
	_, _ = fmt.Sscanf(unit, "S%dE%d", &season, &episode)
	return season, episode
}

var reTitleProgress = []*regexp.Regexp{
	regexp.MustCompile(`更新(?:至|到)?\s*(?:第)?\s*0*(\d{1,4})\s*[集话]`),
	regexp.MustCompile(`(?i)更新\s*(?:至|到)?\s*EP?\s*0*(\d{1,4})`),
	regexp.MustCompile(`更(?:新)?至\s*0*(\d{1,4})`),
	regexp.MustCompile(`全\s*0*(\d{1,4})\s*[集话]`),
	regexp.MustCompile(`0*(\d{1,4})\s*集全`),
	regexp.MustCompile(`(?i)S\d{1,2}E0*\d{1,4}\s*[-~至到]\s*E?0*(\d{1,4})`),
}

func ParseTitleProgress(title string) int {
	best := 0
	for _, expression := range reTitleProgress {
		for _, match := range expression.FindAllStringSubmatch(title, -1) {
			if len(match) < 2 {
				continue
			}
			value, err := strconv.Atoi(match[len(match)-1])
			if err == nil && validMediaEpisode(value) && value > best {
				best = value
			}
		}
	}
	return best
}

var reTitleNoise = regexp.MustCompile(`(?i)` +
	`4K|2160P?|1080[PI]?|720P?|480P|UHD|FHD|HDR10\+?|HDR|DV|REMUX|BLU-?RAY|BD|WEB-?DL|WEBRIP|HDTV|` +
	`X\.?26[45]|H\.?26[45]|HEVC|AVC|AAC|DTS|AC3|10BIT|60FPS|60帧|NF|NETFLIX|AMZN|DSNP|TVING|` +
	`S\d{1,2}E\d{1,4}(?:\s*[-~至到]\s*E?\d{1,4})?|S\d{1,2}|SEASON\s*\d{1,2}|(?:19|20)\d{2}|` +
	`第\s*[0-9一二两三四五六七八九十]{1,3}\s*季|` +
	`(?:更新|连载|全|共|至|已|更)\s*(?:至|到)?\s*\d{1,4}\s*[集话話]?|` +
	`\d{1,4}\s*[集话話]\s*全|\d{1,4}\s*[集话話]|` +
	`中文字幕|多国字幕|多国语字幕|中字|双字|双语|国语|国配|粤语|韩语|日语|英语|台语|泰语|` +
	`内封|外挂|简繁|字幕|杜比|环绕|立体声|臻彩|高亮|主演|导演|剪辑版|未删减|加长版|修复版|` +
	`典藏版|完整版|收藏版|抢先看|独家|首发|夸克|网盘|资源|分享|高清|超清|蓝光|原盘|修复|` +
	`重制|完结|未完结|连载中|更新中|全集|合集|新番|连载|更新|已|韩剧|美剧|日剧|国剧|国产剧|` +
	`港剧|台剧|泰剧|电视剧|剧集|电影|动漫|动画|番剧|综艺|纪录片|短剧`)

var reTitleCoreKeep = regexp.MustCompile(`[0-9A-Z\p{Han}\p{Hangul}]+`)

func TitleCore(text string) string {
	cleaned := reTitleNoise.ReplaceAllString(strings.ToUpper(text), " ")
	return strings.Join(reTitleCoreKeep.FindAllString(cleaned, -1), "")
}

func TitleMatchesSubject(title string, names []string) bool {
	core := TitleCore(title)
	if core == "" {
		return false
	}
	subjects := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		value := TitleCore(name)
		if value != "" && !seen[value] {
			seen[value] = true
			subjects = append(subjects, value)
		}
	}
	sort.Slice(subjects, func(i, j int) bool { return len(subjects[i]) > len(subjects[j]) })
	remaining := core
	matched := false
	for _, subject := range subjects {
		if strings.Contains(remaining, subject) {
			remaining = strings.ReplaceAll(remaining, subject, "")
			matched = true
		}
	}
	return matched && remaining == ""
}

func safeFileComponent(value string) string {
	value = strings.Map(func(char rune) rune {
		switch char {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', 0:
			return -1
		default:
			if char < 32 {
				return -1
			}
			return char
		}
	}, strings.TrimSpace(value))
	value = strings.Trim(value, ". ")
	return value
}

func CanonicalFileName(title, year, unit, originalName string) string {
	title = safeFileComponent(title)
	if title == "" || unit == "" {
		return originalName
	}
	extension := ExtOf(originalName)
	prefix := title
	if year = safeFileComponent(year); year != "" {
		prefix += " (" + year + ")"
	}
	if unit == "MOVIE" {
		return prefix + extension
	}
	part := ""
	base := unit
	for _, value := range []string{"-上", "-中", "-下"} {
		if strings.HasSuffix(base, value) {
			part, base = value, strings.TrimSuffix(base, value)
			break
		}
	}
	canonical := ""
	if match := regexp.MustCompile(`^S(\d{1,4})E(\d{1,4})$`).FindStringSubmatch(base); len(match) == 3 {
		season, _ := strconv.Atoi(match[1])
		episode, _ := strconv.Atoi(match[2])
		canonical = fmt.Sprintf("S%02dE%02d", season, episode)
	}
	if match := regexp.MustCompile(`^D(\d{4})(\d{2})(\d{2})$`).FindStringSubmatch(base); len(match) == 4 {
		canonical = match[1] + "." + match[2] + "." + match[3]
	}
	if canonical == "" {
		return originalName
	}
	return prefix + " " + canonical + part + extension
}
