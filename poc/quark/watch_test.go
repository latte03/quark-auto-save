package quark

import (
	"encoding/json"
	"testing"
)

func TestTaskWatchAndIDRoundTripWithoutChangingClassicKeys(t *testing.T) {
	input := `{"taskname":"旧任务","shareurl":"https://pan.quark.cn/s/abc"}`
	var classic Task
	if err := json.Unmarshal([]byte(input), &classic); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(&classic)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, exists := decoded["id"]; exists {
		t.Fatal("classic task gained an id")
	}
	if _, exists := decoded["watch"]; exists {
		t.Fatal("classic task gained watch")
	}

	var empty Task
	if err := json.Unmarshal([]byte(`{"taskname":"x","shareurl":"https://pan.quark.cn/s/a","watch":{}}`), &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Watch != nil {
		t.Fatal("empty watch object must normalize to nil")
	}

	auto := false
	watchTask := Task{
		ID:       "0123456789abcdef0123456789abcdef",
		TaskName: "天赋", ShareURL: "https://pan.quark.cn/s/a",
		Watch: &WatchSpec{Title: "天赋", Season: 2, AutoSave: &auto},
	}
	raw, err = json.Marshal(&watchTask)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip Task
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.ID != watchTask.ID || roundTrip.Watch == nil || roundTrip.Watch.Season != 2 {
		t.Fatalf("round trip = %s", raw)
	}
}

func TestWatchDefaultsAndIdentity(t *testing.T) {
	watch := &WatchSpec{Aliases: "天赋 别名,天赋 别名", Keywords: "另一个词"}
	if watch.EffectiveKind() != "tv" || watch.EffectiveSeason() != 1 ||
		watch.EffectiveTitle("任务") != "任务" || watch.EffectiveQuality() != "auto" ||
		watch.MaxCandidateCount() != 4 || watch.MaxSaveCount() != 30 ||
		watch.AutoSaveEnabled() {
		t.Fatalf("unexpected defaults: %+v", watch)
	}
	if terms := watch.SearchTerms("任务"); len(terms) != 1 || terms[0] != "另一个词" {
		t.Fatalf("search terms = %+v", terms)
	}
	before := watch.EffectiveIdentity("任务")
	watch.Keywords = "改了搜索词"
	if after := watch.EffectiveIdentity("任务"); after != before {
		t.Fatal("search-only keyword changed identity")
	}
	watch.Year = "2026"
	if after := watch.EffectiveIdentity("任务"); after == before {
		t.Fatal("year did not change identity")
	}

	ordered := &WatchSpec{Aliases: "别名乙, 别名甲", Title: "任务"}
	reordered := &WatchSpec{Aliases: "别名甲,别名乙", Title: "任务"}
	if ordered.EffectiveIdentity("任务") != reordered.EffectiveIdentity("任务") {
		t.Fatal("alias order changed the identity hash")
	}
	var nilWatch *WatchSpec
	if nilWatch.EffectiveIdentity("任务") == "" {
		t.Fatal("nil watch identity is empty")
	}
}
