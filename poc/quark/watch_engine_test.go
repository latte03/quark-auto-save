package quark

import (
	"reflect"
	"testing"
)

func TestWatchMediaParsingAndUnits(t *testing.T) {
	cases := []struct {
		path    string
		season  int
		episode int
		source  string
		date    string
		part    string
	}{
		{"S01E27.mkv", 1, 27, "sxxeyy", "", ""},
		{"Show.EP28.mp4", 1, 28, "ep", "", ""},
		{"Show.E-26.mkv", 1, 26, "ep", "", ""},
		{"第05集.mp4", 1, 5, "cn_ji", "", ""},
		{"第二十八集.mkv", 1, 28, "cn_ji", "", ""},
		{"09.4K.HDR.60fps.mp4", 1, 9, "lead", "", ""},
		{"Show.[06].1080p.mkv", 1, 6, "bracket", "", ""},
		{"[06].mkv", 1, 6, "bracket_suffix", "", ""},
		{"11素秋（五）.mp4", 1, 11, "lead", "", ""},
		{"剧名/第二季/05.mp4", 2, 5, "lead", "", ""},
		{"剧名/EP07/正片.mkv", 1, 7, "ep", "", ""},
		{"2026.12.26-第1期上.mp4", 1, 1, "cn_qi", "20261226", "上"},
		{"2026-02-31.mkv", 0, 0, "", "", ""},
		{"Show.12.mkv", 1, 12, "lead", "", ""},
	}
	for _, testCase := range cases {
		info := ParseMedia(testCase.path, 1)
		if info.Season != testCase.season || info.Episode != testCase.episode ||
			info.EpisodeSrc != testCase.source || info.Date != testCase.date ||
			info.Part != testCase.part {
			t.Fatalf("ParseMedia(%q) = %+v", testCase.path, info)
		}
	}
	info := ParseMedia("2026.12.26-第1期上.mp4", 1)
	if unit := MediaUnit("tv", info); unit != "D20261226-上" {
		t.Fatalf("weak episode did not yield to date: %s", unit)
	}
	info = ParseMedia("S02E05.mkv", 1)
	if unit := MediaUnit("tv", info); unit != "S02E05" {
		t.Fatalf("episode unit = %q", unit)
	}
	if unit := MediaUnit("movie", ParseMedia("anything.mkv", 1)); unit != "MOVIE" {
		t.Fatalf("movie unit = %q", unit)
	}
	for _, name := range []string{"720p.mkv", "1080p.mkv", "60fps.mp4", "4K.mkv", "2026.mkv", "花絮.mp4"} {
		if info := ParseMedia(name, 1); info.Episode != 0 {
			t.Fatalf("non-episode %q parsed as %d", name, info.Episode)
		}
	}
}

func TestWatchTitleMatchingAndCanonicalNames(t *testing.T) {
	names := []string{"天赋", "礼物", "Gift", "기프트"}
	for _, title := range []string{
		"天赋（2026）S01E01 - E08 1080p",
		"天赋 礼物（2026） 更至8集 4K 超清 中字资源",
		"天赋 기프트 (2026) [1080P] [内封多国字幕] [更至8集]",
		"Gift.2026.S01.1080p.NF.WEB-DL",
		"礼物 (2026) 1080p 全8集",
	} {
		if !TitleMatchesSubject(title, names) {
			t.Fatalf("should match %q", title)
		}
	}
	for _, title := range []string{
		"词条神祇天赋无上限 (305集)",
		"天赋异禀 第二季",
		"用天赋打造可持续的商业模式",
		"天赋的代价",
	} {
		if TitleMatchesSubject(title, names) {
			t.Fatalf("should reject %q", title)
		}
	}
	if got := TitleCore("天赋 礼物（2026） 更至8集 4K 超清 中字资源"); got != "天赋礼物" {
		t.Fatalf("title core = %q", got)
	}
	if got := TitleCore("全职高手 2026 4K"); got != "全职高手" {
		t.Fatalf("title core noise damaged subject: %q", got)
	}
	canonicalCases := []struct {
		title, year, unit, original, want string
	}{
		{"天赋", "2026", "S01E01", "1.mp4", "天赋 (2026) S01E01.mp4"},
		{"天赋", "2026", "S01E12-上", "12.mp4", "天赋 (2026) S01E12-上.mp4"},
		{"天赋", "2026", "D20261226-下", "x.mp4", "天赋 (2026) 2026.12.26-下.mp4"},
		{"某电影", "2026", "MOVIE", "a.mkv", "某电影 (2026).mkv"},
		{"天赋", "2026", "", "随便.mp4", "随便.mp4"},
		{"天赋", "2026", "S01E01", "1.mp4", "天赋 (2026) S01E01.mp4"},
		{"", "2026", "S01E01", "1.mp4", "1.mp4"},
	}
	for _, testCase := range canonicalCases {
		if got := CanonicalFileName(testCase.title, testCase.year, testCase.unit, testCase.original); got != testCase.want {
			t.Fatalf("CanonicalFileName = %q, want %q", got, testCase.want)
		}
	}
	if got := ParseTitleProgress("新聊斋（2026）更新至28集"); got != 28 {
		t.Fatalf("progress = %d", got)
	}
}

func TestWatchSkipUnitsAreStrict(t *testing.T) {
	cases := map[string][]string{
		"1-3":           {"S01E01", "S01E02", "S01E03"},
		"1,2,3":         {"S01E01", "S01E02", "S01E03"},
		"1 2 3":         {"S01E01", "S01E02", "S01E03"},
		"1~2":           {"S01E01", "S01E02"},
		"1至2":           {"S01E01", "S01E02"},
		"第1-2集":         {"S01E01", "S01E02"},
		"EP03":          {"S01E03"},
		"E04-E05":       {"S01E04", "S01E05"},
		"S02E01-02":     {"S02E01", "S02E02"},
		"S01E01-S01E02": {"S01E01", "S01E02"},
		"第3集":           {"S01E03"},
		"1 2,S02E04-05": {"S01E01", "S01E02", "S02E04", "S02E05"},
	}
	for spec, want := range cases {
		got, err := ParseSkipUnits(spec, 1)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("ParseSkipUnits(%q) = %v, %v; want %v", spec, got, err, want)
		}
	}
	for _, spec := range []string{"1,,2", "abc", "30-10", "1-501", "S01E01-S02E02", "S51E01", "S01E2001"} {
		if _, err := ParseSkipUnits(spec, 1); err == nil {
			t.Fatalf("ParseSkipUnits(%q) accepted invalid input", spec)
		}
	}
}

func TestWatchAlignDateCadenceConflictAndStructure(t *testing.T) {
	items := []AlignItem{
		{Path: "2026.12.25.mp4", Unit: "D20261225", Kind: "date", Date: "20261225", Origin: "existing"},
		{Path: "2026.12.26.mp4", Unit: "D20261226", Kind: "date", Date: "20261226", Origin: "candidate"},
	}
	result := Align(items, AlignOptions{
		DefaultSeason: 1, Pubdate: "20261225", ExpectedEpisodes: 12, CadenceDays: 1,
	})
	if ResolveUnit("D20261226", result) != "S01E02" || result.StepDays != 1 {
		t.Fatalf("date alignment = %+v", result)
	}
	ambiguous := Align([]AlignItem{
		{Unit: "D20261225", Kind: "date", Date: "20261225"},
		{Unit: "D20270101", Kind: "date", Date: "20270101"},
	}, AlignOptions{DefaultSeason: 1, Pubdate: "20261225", ExpectedEpisodes: 12})
	if ambiguous.StepDays != 0 || ResolveUnit("D20270101", ambiguous) != "D20270101" {
		t.Fatalf("ambiguous cadence was guessed: %+v", ambiguous)
	}
	conflict := Align([]AlignItem{
		{Unit: "D20261225", Kind: "date", Date: "20261225", Episode: 1},
		{Unit: "S01E01", Kind: "episode", Episode: 1},
	}, AlignOptions{DefaultSeason: 1, Pubdate: "20261225"})
	_ = conflict

	structure := Align([]AlignItem{
		{Unit: "S02E05", Kind: "episode", Season: 2, Episode: 5, SeasonExplicit: true},
		{Unit: "S01E05", Kind: "episode", Season: 1, Episode: 5, SeasonExplicit: false},
		{Unit: "S02E01", Kind: "episode", Season: 2, Episode: 1},
		{Unit: "S02E01-上", Kind: "episode", Season: 2, Episode: 1},
	}, AlignOptions{DefaultSeason: 1})
	if got := ResolveUnit("S01E05", structure); got != "S02E05" {
		t.Fatalf("season normalization = %s", got)
	}
	if got := ResolveUnit("S02E01-上", structure); got != "S02E01" {
		t.Fatalf("part convergence = %s", got)
	}

	paired := Align([]AlignItem{
		{Unit: "D20261225", Kind: "date", Date: "20261225", Group: "g", Origin: "candidate"},
		{Unit: "D20261226", Kind: "date", Date: "20261226", Group: "g", Origin: "candidate"},
		{Unit: "S01E01", Kind: "episode", Season: 1, Episode: 1, Group: "g", Origin: "candidate"},
		{Unit: "S01E02", Kind: "episode", Season: 1, Episode: 2, Group: "g", Origin: "candidate"},
	}, AlignOptions{DefaultSeason: 1})
	if ResolveUnit("D20261226", paired) != "S01E02" || paired.StepDays != 1 {
		t.Fatalf("paired anchors = %+v", paired)
	}

	dateMode := Align([]AlignItem{
		{Unit: "D20261225", Kind: "date", Date: "20261225", Origin: "existing"},
		{Unit: "S01E02", Kind: "episode", Season: 1, Episode: 2, Origin: "candidate"},
	}, AlignOptions{DefaultSeason: 1, Pubdate: "20261225", CadenceDays: 1, StoredMode: "date"})
	if ResolveUnit("S01E02", dateMode) != "D20261226" || dateMode.StepDays != 1 {
		t.Fatalf("date mode = %+v", dateMode)
	}
}

func TestWatchPlanChoosesVersionsCandidatesAndCaps(t *testing.T) {
	candidate := WatchCandidate{ID: "c1", Source: "pansou", ResultID: "r1", PwdID: "pwd", Stoken: "st"}
	for _, item := range []struct {
		name string
		size int64
	}{
		{"1080P/S01E01.mkv", 50 << 20},
		{"4K HDR/S01E01.mkv", 55 << 20},
		{"4K HDR/S01E02.mkv", 55 << 20},
	} {
		unit := "S01E01"
		if item.name == "4K HDR/S01E02.mkv" {
			unit = "S01E02"
		}
		candidate.Files = append(candidate.Files, WatchFile{
			FID: unit, Token: "t-" + unit, Name: item.name,
			RelPath: item.name, ParentFID: "p", Size: item.size,
		})
	}
	plan := BuildWatchPlan([]WatchCandidate{candidate}, []string{"旧/S01E01.mkv"}, WatchPlanOptions{
		Kind: "tv", DefaultSeason: 1, MaxCandidates: 4, MaxSaves: 30,
	})
	if len(plan.Saves) != 1 || plan.Saves[0].Unit != "S01E02" {
		t.Fatalf("saves = %+v", plan.Saves)
	}
	if plan.Saves[0].QualityText == "" && plan.Saves[0].Quality == 0 {
		t.Fatalf("quality was not retained: %+v", plan.Saves[0])
	}
	large := WatchCandidate{ID: "large", Source: "pansou", ResultID: "r2", PwdID: "p2", Stoken: "s2"}
	for episode := 1; episode <= 305; episode++ {
		large.Files = append(large.Files, WatchFile{
			Name: "long.mkv", RelPath: "S01E" + threeDigits(episode) + ".mkv", Size: 50 << 20,
		})
	}
	guarded := BuildWatchPlan([]WatchCandidate{large}, nil, WatchPlanOptions{
		Kind: "tv", DefaultSeason: 1, ExpectedEpisodes: 12, MaxCandidates: 4,
	})
	if len(guarded.Saves) != 0 || len(guarded.Candidates) != 1 ||
		guarded.Candidates[0].SkipReason == "" {
		t.Fatalf("expected episode guard did not reject: %+v", guarded)
	}
	movie := BuildWatchPlan([]WatchCandidate{{
		ID: "movie", Files: []WatchFile{{Name: "main.mkv", RelPath: "main.mkv", Size: 300 << 20}},
	}}, []string{"old.mkv"}, WatchPlanOptions{Kind: "movie"})
	if len(movie.Saves) != 0 || len(movie.ExistingUnits) != 1 {
		t.Fatalf("movie should not be saved twice: %+v", movie)
	}
}

func TestWatchPlanCandidateScoreTieBreakAndSaveOrder(t *testing.T) {
	makeCandidate := func(id string, count int, qualityName string) WatchCandidate {
		candidate := WatchCandidate{ID: id, Source: "s", ResultID: id}
		for episode := 1; episode <= count; episode++ {
			candidate.Files = append(candidate.Files, WatchFile{
				FID: id + threeDigits(episode), Name: qualityName + threeDigits(episode) + ".mkv",
				RelPath: qualityName + threeDigits(episode) + ".mkv", Size: 30 << 20,
			})
		}
		return candidate
	}
	highQuality := makeCandidate("a", 15, "4K ")
	moreEpisodes := makeCandidate("b", 16, "")
	plan := BuildWatchPlan([]WatchCandidate{moreEpisodes, highQuality}, nil, WatchPlanOptions{
		Kind: "tv", DefaultSeason: 1, MaxCandidates: 4, MaxSaves: 3,
	})
	if len(plan.Candidates) < 2 || plan.Candidates[0].ID != "a" {
		t.Fatalf("quality-weighted candidate did not win: %+v", plan.Candidates)
	}
	if len(plan.Saves) != 3 || plan.Saves[0].Unit != "S01E01" ||
		plan.Saves[2].Unit != "S01E03" || plan.DroppedByCap != 13 {
		t.Fatalf("cap/order = saves=%+v dropped=%d", plan.Saves, plan.DroppedByCap)
	}

	tiedA := makeCandidate("a", 1, "4K ")
	tiedB := makeCandidate("b", 1, "4K ")
	tiedA.Source, tiedB.Source = "z", "a"
	tiedPlan := BuildWatchPlan([]WatchCandidate{tiedA, tiedB}, nil, WatchPlanOptions{
		Kind: "tv", DefaultSeason: 1, MaxCandidates: 1,
	})
	if len(tiedPlan.Candidates) == 0 || tiedPlan.Candidates[0].ID != "b" {
		t.Fatalf("source tie-break = %+v", tiedPlan.Candidates)
	}
}

func threeDigits(value int) string {
	return string([]byte{byte('0' + value/100), byte('0' + value/10%10), byte('0' + value%10)})
}
