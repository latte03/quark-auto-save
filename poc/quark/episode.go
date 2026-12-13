package quark

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Episode shapes follow the {E} rules in magic.go, without the regexp2
// lookbehinds: SxxExx, EPNN, 第N集, then separator-limited numbers. ParseEpisode
// is the one normalizer both the share summary (server) and the episodes
// filter (pipeline) use, so "11" means the same thing everywhere.
var (
	reEpisodeSxxExx  = regexp.MustCompile(`(?i)[Ss]\d{1,2}[.\- ]?[Ee][Pp]?[.\- ]?(\d{1,3})`)
	reEpisodeEP      = regexp.MustCompile(`(?i)(?:^|[^A-Za-z])[Ee][Pp]?[.\-_ ]?(\d{1,3})`)
	reEpisodeChinese = regexp.MustCompile(`第[.\- ]*(\d{1,3})[.\- ]*[集期话部篇]`)
	reEpisodeMarker  = regexp.MustCompile(`(?:^|[^\d])(\d{1,3})[.\- ]*[集期话部篇]`)
	reEpisodeNumber  = regexp.MustCompile(`(?:^|[.\-_ ])(\d{1,3})(?:$|[.\-_ ])`)
	// Codec and quality tokens are stripped before the loose number rules run,
	// otherwise 264/1080 turn into episodes.
	reEpisodeCodec   = regexp.MustCompile(`(?i)(?:x|h)\.?26[45]`)
	reEpisodeQuality = regexp.MustCompile(`(?i)4k|8k|uhd|blu[.\- ]?ray|web[.\- ]?dl|hd[tv]|remux|hdr|\d{3,4}[pi]`)
)

// ParseEpisode returns the episode number of a file name. It is a heuristic on
// purpose: the summary counts what it can prove, and files without a number are
// simply not episodes.
func ParseEpisode(name string) (int, bool) {
	base := strings.TrimSuffix(name, path.Ext(name))
	cleaned := reEpisodeCodec.ReplaceAllString(base, " ")
	cleaned = reEpisodeQuality.ReplaceAllString(cleaned, " ")
	for _, pattern := range []*regexp.Regexp{
		reEpisodeSxxExx,
		reEpisodeEP,
		reEpisodeChinese,
		reEpisodeMarker,
		reEpisodeNumber,
	} {
		match := pattern.FindStringSubmatch(cleaned)
		if len(match) != 2 {
			continue
		}
		value, err := strconv.Atoi(match[1])
		if err == nil && value > 0 && value < 1000 {
			return value, true
		}
	}
	return 0, false
}

// Episode numbers accepted in the "episodes" field. The upper bound keeps a
// typo from turning into a ten-thousand-entry request.
const (
	episodeMin = 1
	episodeMax = 9999
)

type episodeRange struct {
	low  int
	high int
}

// EpisodeFilter is a parsed "episodes" selector such as "11,17,18,24-51".
// The zero value means "no filter", which is the pre-P2-1 behaviour.
type EpisodeFilter struct {
	ranges []episodeRange
}

// ParseEpisodes turns the task's episodes field into a selector. Every segment
// is checked and a bad one is reported with its position and text: silently
// dropping "30-10" or "abc" would transfer the wrong episodes.
func ParseEpisodes(spec string) (EpisodeFilter, error) {
	text := strings.ReplaceAll(spec, "，", ",")
	if strings.TrimSpace(text) == "" {
		return EpisodeFilter{}, nil
	}
	var filter EpisodeFilter
	for index, raw := range strings.Split(text, ",") {
		position := index + 1
		segment := strings.TrimSpace(raw)
		if segment == "" {
			return EpisodeFilter{}, fmt.Errorf("episodes 第 %d 段为空：%q 中多余的逗号", position, spec)
		}
		lowText, highText, isRange := segment, "", false
		if cut := strings.Index(segment, "-"); cut >= 0 {
			lowText, highText, isRange = segment[:cut], segment[cut+1:], true
		}
		low, err := parseEpisodeNumber(lowText)
		if err != nil {
			return EpisodeFilter{}, fmt.Errorf("episodes 第 %d 段 %q %v", position, segment, err)
		}
		high := low
		if isRange {
			if high, err = parseEpisodeNumber(highText); err != nil {
				return EpisodeFilter{}, fmt.Errorf("episodes 第 %d 段 %q %v", position, segment, err)
			}
			if high < low {
				return EpisodeFilter{}, fmt.Errorf("episodes 第 %d 段 %q 区间起点大于终点（%d > %d）", position, segment, low, high)
			}
		}
		filter.ranges = append(filter.ranges, episodeRange{low: low, high: high})
	}
	return filter, nil
}

// parseEpisodeNumber accepts one plain segment piece: digits only, 1..9999.
// Anything else is spelled out, including the empty half of "11-".
func parseEpisodeNumber(text string) (int, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, fmt.Errorf("缺少集号：应为 %d-%d 的数字或 \"24-51\" 区间", episodeMin, episodeMax)
	}
	for _, char := range trimmed {
		if char < '0' || char > '9' {
			return 0, fmt.Errorf("不是集号：应为 %d-%d 的数字或 \"24-51\" 区间", episodeMin, episodeMax)
		}
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value < episodeMin || value > episodeMax {
		return 0, fmt.Errorf("超出范围：集号应为 %d-%d", episodeMin, episodeMax)
	}
	return value, nil
}

// Empty reports whether the filter selects everything.
func (f EpisodeFilter) Empty() bool { return len(f.ranges) == 0 }

// Contains reports whether the episode is selected by the filter.
func (f EpisodeFilter) Contains(episode int) bool {
	for _, item := range f.ranges {
		if episode >= item.low && episode <= item.high {
			return true
		}
	}
	return false
}

// EpisodesOf returns the task's parsed selector. A config that carries a bad
// value (hand-edited, or written before this validation existed) still loads;
// the caller decides how loud to be about it.
func (t *Task) EpisodesOf() (EpisodeFilter, error) {
	return ParseEpisodes(t.Episodes)
}
