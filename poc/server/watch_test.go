package server

import (
	"testing"

	"qas-poc/quark"
	"qas-poc/source"
)

func TestWatchValidationAndStableIDShape(t *testing.T) {
	base := &quark.Task{
		TaskName: "天赋", SavePath: "/追更/天赋", Watch: &quark.WatchSpec{},
	}
	if err := validateTask(base); err != nil {
		t.Fatalf("watch task without share URL: %v", err)
	}
	base.DownloadOnly = true
	base.LocalDownload = &quark.TaskDownload{Enable: true}
	if err := validateTask(base); err == nil {
		t.Fatal("download_only + watch accepted")
	}
	base.DownloadOnly = false
	base.Episodes = "1-2"
	if err := validateTask(base); err == nil {
		t.Fatal("watch + episodes accepted")
	}
	base.Episodes = ""
	base.Watch.SkipUnits = "1-x"
	if err := validateTask(base); err == nil {
		t.Fatal("bad skip_units accepted")
	}
	base.Watch.SkipUnits = "1-3,S02E04-06"
	if err := validateTask(base); err != nil {
		t.Fatalf("valid skip_units rejected: %v", err)
	}
	base.Watch.Year = "26"
	if err := validateTask(base); err == nil {
		t.Fatal("malformed year accepted")
	}
	if !validWatchTaskID("0123456789abcdef0123456789abcdef") ||
		validWatchTaskID("0123456789ABCDEF0123456789abcdef") {
		t.Fatal("stable ID shape check is wrong")
	}
}

func TestWatchFilterAndPlan(t *testing.T) {
	watch := &quark.WatchSpec{
		Title: "天赋", Year: "2026", Season: 1,
		Keywords: "完全无关的搜索词", ExcludeWords: "花絮",
	}
	if !watchResultAllowed(source.Result{TaskName: "天赋 2026 更新至08集"}, watch, "任务名") {
		t.Fatal("matching subject rejected")
	}
	if watchResultAllowed(source.Result{TaskName: "完全无关的搜索词 2026"}, watch, "任务名") {
		t.Fatal("search-only keyword was accepted as subject evidence")
	}
	if watchResultAllowed(source.Result{TaskName: "天赋 2025 正片"}, watch, "任务名") {
		t.Fatal("wrong year accepted")
	}
	if watchResultAllowed(source.Result{TaskName: "天赋 2026 花絮"}, watch, "任务名") {
		t.Fatal("excluded word accepted")
	}
	spaced := &quark.WatchSpec{
		Title: "天赋", Year: "2026", IncludeWords: "正片, 蓝光",
	}
	if !watchResultAllowed(source.Result{TaskName: "天赋 2026 蓝光"}, spaced, "任务名") {
		t.Fatal("trimmed include word was not matched")
	}
	excludeSpaced := &quark.WatchSpec{
		Title: "天赋", Year: "2026", ExcludeWords: "花絮, 蓝光",
	}
	if watchResultAllowed(source.Result{TaskName: "天赋 2026 蓝光"}, excludeSpaced, "任务名") {
		t.Fatal("trimmed exclude word was not matched")
	}
	if watchResultAllowed(source.Result{TaskName: "天赋 2026 更新至08集", State: "bad"}, watch, "任务名") {
		t.Fatal("bad source state was not rejected before candidate budgeting")
	}

	skip, _ := parseWatchSkipUnits("2")
	plan := quark.BuildWatchPlan([]quark.WatchCandidate{{
		ID: "candidate", Files: []quark.WatchFile{
			{Name: "01.mkv", RelPath: "01.mkv", Size: 30 << 20},
			{Name: "02.mkv", RelPath: "02.mkv", Size: 30 << 20},
			{Name: "03.mkv", RelPath: "03.mkv", Size: 30 << 20},
		},
	}}, []string{"旧/天赋 S01E01.mkv"}, quark.WatchPlanOptions{
		Kind: "tv", DefaultSeason: 1, MaxCandidates: 4, SkipUnits: skip.unitKeys,
	})
	if len(plan.ExistingUnits) != 1 || plan.ExistingUnits[0] != "S01E01" ||
		len(plan.AvailableUnits) != 2 || len(plan.MissingUnits) != 1 ||
		len(plan.Saves) != 1 || plan.Saves[0].File.Name != "03.mkv" {
		t.Fatalf("plan = %+v", plan)
	}
	if got := canonicalWatchName(watch, "任务名", "S01E03", "03.mp4"); got != "天赋 (2026) S01E03.mp4" {
		t.Fatalf("canonical = %q", got)
	}
	dated := quark.Align([]quark.AlignItem{
		{Unit: "D20261226", Kind: "date", Date: "20261226"},
	}, quark.AlignOptions{
		DefaultSeason: 1, Pubdate: "20261225", CadenceDays: 1,
	})
	if got := quark.ResolveUnit("D20261226", dated); got != "S01E02" {
		t.Fatalf("dated alignment = %s", got)
	}
}

func TestWatchResultSortUsesProgressBeforeRecency(t *testing.T) {
	results := []source.Result{
		{TaskName: "天赋 更新至02集", Datetime: "2026-12-31T12:00:00Z", Source: "s", ResultID: "new"},
		{TaskName: "天赋 更新至28集", Datetime: "2026-12-01T12:00:00Z", Source: "s", ResultID: "old"},
	}
	sortWatchResults(results)
	if results[0].ResultID != "old" {
		t.Fatalf("progress sort = %+v", results)
	}
}

func TestWatchStatePersistsSummaryAndSavedRecords(t *testing.T) {
	path := t.TempDir() + "/watch_state.json"
	store := newWatchStateStore(path)
	id := "0123456789abcdef0123456789abcdef"
	store.SaveLast(id, "sha256:x", watchSummary{Status: "preview", Missing: []string{"S01E02"}})
	store.AddSaved(id, map[string]any{"fid": "fid", "file": "old.mkv", "canonical": false})
	store.UpdateSaved(id, "fid", "new.mkv", true)

	reloaded := newWatchStateStore(path)
	summary := reloaded.Summary(id)
	if summary.Status != "preview" || len(summary.Missing) != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	summary.Missing[0] = "tampered"
	if got := reloaded.Summary(id).Missing[0]; got != "S01E02" {
		t.Fatalf("Summary did not return a deep copy: %q", got)
	}
}

func TestWatchStateLastDoesNotOverwriteMismatchedIdentity(t *testing.T) {
	path := t.TempDir() + "/watch_state.json"
	store := newWatchStateStore(path)
	id := "0123456789abcdef0123456789abcdef"
	store.SaveSuccess(id, "sha256:old", watchSummary{Status: "ok"},
		map[string]string{"D20261225": "S01E01"}, "episode")

	store.SaveLast(id, "sha256:new", watchSummary{Status: "failed", Notes: []string{"外部改配置后预览失败"}})
	reloaded := newWatchStateStore(path)
	state := reloaded.data.Tasks[id]
	if state == nil || state.Last == nil || state.Last.Status != "failed" {
		t.Fatalf("last summary was not updated: %+v", state)
	}
	if state.IdentityHash != "sha256:old" || state.Aliases["D20261225"] != "S01E01" {
		t.Fatalf("last update overwrote old mappings: %+v", state)
	}
}

func TestWatchStateSuccessIsAtomicAndIdentityScoped(t *testing.T) {
	path := t.TempDir() + "/watch_state.json"
	store := newWatchStateStore(path)
	id := "0123456789abcdef0123456789abcdef"
	store.SaveSuccess(id, "sha256:old", watchSummary{Status: "ok"}, map[string]string{
		"D20261225": "S01E01",
		"shared":    "old",
	}, "episode")
	store.SaveSuccess(id, "sha256:new", watchSummary{Status: "ok"}, map[string]string{
		"shared":    "new",
		"D20261226": "S01E02",
	}, "episode")

	reloaded := newWatchStateStore(path)
	state := reloaded.data.Tasks[id]
	if state == nil || state.IdentityHash != "sha256:new" || state.Last == nil {
		t.Fatalf("state = %+v", state)
	}
	if len(state.Aliases) != 2 || state.Aliases["shared"] != "new" ||
		state.Aliases["D20261226"] != "S01E02" {
		t.Fatalf("aliases after identity change = %v", state.Aliases)
	}

	store.SaveSuccess(id, "sha256:new", watchSummary{Status: "ok"}, map[string]string{
		"shared":    "conflict",
		"D20261227": "S01E03",
	}, "episode")
	if store.data.Tasks[id].Aliases["shared"] != "new" ||
		store.data.Tasks[id].Aliases["D20261227"] != "S01E03" {
		t.Fatalf("same-identity aliases = %v", store.data.Tasks[id].Aliases)
	}
}

func TestWatchDownloadFilterUsesAlignedUnitBeforeSkip(t *testing.T) {
	align := quark.AlignResult{Aliases: map[string]string{"D20261226": "S01E01"}}
	skip := map[string]bool{"S01E01": true}
	if watchDownloadAllowed("2026.12.26.mp4", "tv", 1, align, skip) {
		t.Fatal("date file aligned to skipped episode was allowed")
	}
	if !watchDownloadAllowed("2026.12.27.mp4", "tv", 1, align, skip) {
		t.Fatal("unaligned date file should keep old behavior")
	}
	if !watchDownloadAllowed("S01E02.mkv", "tv", 1, align, skip) {
		t.Fatal("unskipped episode was rejected")
	}
}

func TestWatchScheduledRunsRequireAutoSave(t *testing.T) {
	auto := true
	if watchTaskWrite(true, false, &quark.WatchSpec{}) != true ||
		watchTaskWrite(true, true, &quark.WatchSpec{}) != false ||
		watchTaskWrite(true, true, &quark.WatchSpec{AutoSave: &auto}) != true ||
		watchTaskWrite(false, false, &quark.WatchSpec{AutoSave: &auto}) != false {
		t.Fatal("watch write-mode decision is wrong")
	}
}
