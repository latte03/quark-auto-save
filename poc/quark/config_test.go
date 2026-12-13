package quark

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleConfig = `{
  "cookie": "a=1\nb=2",
  "push_config": {"CONSOLE": true},
  "plugins": {"alist": {"enable": true}},
  "magic_regex": {"$TV": {"pattern": "(\\d+)", "replace": "E\\1"}},
  "tasklist": [
    {
      "taskname": "剧集",
      "shareurl": "https://pan.quark.cn/s/abc",
      "savepath": "/tv",
      "pattern": "$TV",
      "replace": "",
      "enddate": "2099-01-30",
      "runweek": [1, 3],
      "x_unknown": {"keep": [1, 2]}
    }
  ],
  "source": {"cloudsaver": {"enable": false}}
}`

func TestLoadConfigPreservesUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(sampleConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Cookies(); len(got) != 2 || got[0] != "a=1" || got[1] != "b=2" {
		t.Fatalf("cookies = %#v", got)
	}
	if len(cfg.Tasks) != 1 {
		t.Fatalf("tasks = %d", len(cfg.Tasks))
	}
	task := cfg.Tasks[0]
	if task.TaskName != "剧集" || task.SavePath != "/tv" || task.EndDate != "2099-01-30" {
		t.Fatalf("task = %#v", task)
	}
	if !task.runWeekSet || len(task.RunWeek) != 2 || task.RunWeek[1] != 3 {
		t.Fatalf("runweek = %#v", task.RunWeek)
	}
	// The legacy "pattern is the rule name" form is migrated to a stable id.
	if task.Pattern != "" || task.MagicID == "" {
		t.Fatalf("pattern/magic_id = %q/%q", task.Pattern, task.MagicID)
	}
	if rule, ok := cfg.RuleByID(task.MagicID); !ok || rule.Name != "$TV" {
		t.Fatalf("rule for task = %+v", rule)
	}

	task.ShareURLBan = "分享已失效"
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(saved)
	for _, want := range []string{`"source"`, `"x_unknown"`, `"shareurl_ban": "分享已失效"`, `"runweek"`} {
		if !strings.Contains(text, want) {
			t.Errorf("saved config lost %s:\n%s", want, text)
		}
	}
	if strings.Index(text, `"cookie"`) > strings.Index(text, `"tasklist"`) {
		t.Errorf("top-level key order changed:\n%s", text)
	}

	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Tasks[0].ShareURLBan != "分享已失效" || len(reloaded.Tasks[0].RunWeek) != 2 {
		t.Fatalf("round-trip task = %#v", reloaded.Tasks[0])
	}
}

func TestTaskIsScheduled(t *testing.T) {
	monday := time.Date(2026, 10, 26, 9, 0, 0, 0, time.Local) // Monday
	weekday := func(t *testing.T, raw string) *Task {
		t.Helper()
		var task Task
		if err := task.UnmarshalJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		return &task
	}
	cases := []struct {
		name string
		task *Task
		when time.Time
		want bool
	}{
		{"no schedule", weekday(t, `{}`), monday, true},
		{"enddate today", weekday(t, `{"enddate":"2026-10-26"}`), monday, true},
		{"enddate past", weekday(t, `{"enddate":"2026-10-25"}`), monday, false},
		{"runweek monday", weekday(t, `{"runweek":[1,3]}`), monday, true},
		{"runweek miss", weekday(t, `{"runweek":[2,4]}`), monday, false},
		{"empty runweek", weekday(t, `{"runweek":[]}`), monday, false},
		{"sunday is 7", weekday(t, `{"runweek":[7]}`), monday.AddDate(0, 0, 6), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.task.IsScheduled(c.when)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("IsScheduled = %v, want %v", got, c.want)
			}
		})
	}
	if _, err := weekday(t, `{"enddate":"nope"}`).IsScheduled(monday); err == nil {
		t.Fatal("expected an error for a malformed enddate")
	}
}

func TestExtractSharePath(t *testing.T) {
	raw := "https://pan.quark.cn/s/d07a34a9c695#/list/share/7e25ddd87cf64443b637125478733295-Show*101Name/71df3902f42d4270a58c0eb12aa2b014-%E7%BB%BC%E8%89%BA"
	ref, err := ExtractShareURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ref.PwdID != "d07a34a9c695" || ref.PdirFID != "71df3902f42d4270a58c0eb12aa2b014" {
		t.Fatalf("ref = %#v", ref)
	}
	if len(ref.Paths) != 2 || ref.Paths[0].Name != "Show-Name" || ref.Paths[1].Name != "综艺" {
		t.Fatalf("paths = %#v", ref.Paths)
	}
	root, err := ExtractShareURL("https://pan.quark.cn/s/abc")
	if err != nil || root.PdirFID != "0" || len(root.Paths) != 0 {
		t.Fatalf("root ref = %#v, err = %v", root, err)
	}
}

func TestTaskDownloadOnlyRoundTrip(t *testing.T) {
	var task Task
	data := []byte(`{"taskname":"仅下载","savepath":"/tv/已有","download_only":true,"local_download":{"enable":true,"dir":"/vol1/1000/media"}}`)
	if err := json.Unmarshal(data, &task); err != nil {
		t.Fatal(err)
	}
	if !task.DownloadOnly {
		t.Fatal("download_only should parse to true")
	}
	encoded, err := json.Marshal(&task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"download_only":true`) {
		t.Fatalf("encoded task lost download_only: %s", encoded)
	}

	var plain Task
	if err := json.Unmarshal([]byte(`{"taskname":"普通任务"}`), &plain); err != nil {
		t.Fatal(err)
	}
	plainEncoded, err := json.Marshal(&plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainEncoded), "download_only") {
		t.Fatalf("false download_only should not persist: %s", plainEncoded)
	}
}

// TestTaskVerifyRefreshDefaults pins the P0-4 contract: a config that never
// mentions verify/refresh keeps behaving like before and is not rewritten with
// the default values.
func TestTaskVerifyRefreshDefaults(t *testing.T) {
	var old Task
	if err := json.Unmarshal([]byte(`{"taskname":"旧任务","savepath":"/tv"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.VerifyMode() != VerifyName || old.RefreshMode() != RefreshMissing {
		t.Fatalf("defaults = %q/%q, want name/missing", old.VerifyMode(), old.RefreshMode())
	}
	if old.ComparesSize() {
		t.Fatal("default task must not compare sizes")
	}
	encoded, err := json.Marshal(&old)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "verify") || strings.Contains(string(encoded), "refresh") {
		t.Fatalf("defaults must not be written into the task JSON: %s", encoded)
	}
}

// TestTaskVerifyRefreshRoundTrip keeps explicit values and drops unknown ones
// back to the defaults without touching the stored value.
func TestTaskVerifyRefreshRoundTrip(t *testing.T) {
	var task Task
	if err := json.Unmarshal([]byte(`{"taskname":"新任务","verify":"size","refresh":"update"}`), &task); err != nil {
		t.Fatal(err)
	}
	if task.VerifyMode() != VerifySize || task.RefreshMode() != RefreshUpdate || !task.ComparesSize() {
		t.Fatalf("modes = %q/%q compares=%v", task.VerifyMode(), task.RefreshMode(), task.ComparesSize())
	}
	encoded, err := json.Marshal(&task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"verify":"size"`) || !strings.Contains(string(encoded), `"refresh":"update"`) {
		t.Fatalf("explicit modes lost: %s", encoded)
	}

	// An unknown value falls back to the default but is kept as written, so a
	// typo never turns into a silent re-download or a dropped setting.
	var unknown Task
	if err := json.Unmarshal([]byte(`{"verify":"sha256","refresh":"always"}`), &unknown); err != nil {
		t.Fatal(err)
	}
	if unknown.VerifyMode() != VerifyName || unknown.RefreshMode() != RefreshMissing || unknown.ComparesSize() {
		t.Fatalf("unknown modes = %q/%q", unknown.VerifyMode(), unknown.RefreshMode())
	}
	if encoded, err := json.Marshal(&unknown); err != nil || !strings.Contains(string(encoded), `"verify":"sha256"`) {
		t.Fatalf("unknown value should be preserved: %s (%v)", encoded, err)
	}

	// ComparesSize is on as soon as either mode asks for a size.
	cases := []struct {
		verify, refresh string
		want            bool
	}{
		{"", "", false},
		{VerifyName, RefreshMissing, false},
		{VerifySize, RefreshMissing, true},
		{VerifyName, RefreshUpdate, true},
		{VerifySize, RefreshUpdate, true},
	}
	for _, c := range cases {
		task := &Task{Verify: c.verify, Refresh: c.refresh}
		if got := task.ComparesSize(); got != c.want {
			t.Errorf("ComparesSize(verify=%q, refresh=%q) = %v, want %v", c.verify, c.refresh, got, c.want)
		}
	}
}

// TestSaveKeepsVerifyRefreshAbsent covers the byte-level guarantee: loading and
// saving an old config must not introduce the new keys.
func TestSaveKeepsVerifyRefreshAbsent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"tasklist":[{"taskname":"旧任务","savepath":"/tv"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	task := cfg.Tasks[0]
	task.ShareURLBan = "分享已失效"
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(saved); strings.Contains(text, `"verify"`) || strings.Contains(text, `"refresh"`) {
		t.Fatalf("save introduced verify/refresh:\n%s", text)
	}

	// An explicit value that is already in the file survives the round-trip.
	if err := os.WriteFile(path, []byte(`{"tasklist":[{"taskname":"新任务","savepath":"/tv","verify":"size","refresh":"update"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Tasks[0]; got.Verify != VerifySize || got.Refresh != RefreshUpdate {
		t.Fatalf("round-trip modes = %q/%q", got.Verify, got.Refresh)
	}
}

// TestParseEpisodesShapes pins the episodes grammar: single numbers, inclusive
// ranges, and the friendly full-width comma. An empty field means "no filter".
func TestParseEpisodesShapes(t *testing.T) {
	empty, err := ParseEpisodes("")
	if err != nil || !empty.Empty() {
		t.Fatalf(`ParseEpisodes("") = %#v, %v`, empty, err)
	}
	if blank, err := ParseEpisodes("   "); err != nil || !blank.Empty() {
		t.Fatalf("blank spec = %#v, %v", blank, err)
	}

	filter, err := ParseEpisodes("11, 17 ,18,24-51")
	if err != nil {
		t.Fatal(err)
	}
	if filter.Empty() {
		t.Fatal("filter should not be empty")
	}
	for _, episode := range []int{11, 17, 18, 24, 37, 51} {
		if !filter.Contains(episode) {
			t.Errorf("filter should contain %d", episode)
		}
	}
	// 12/16 are inside no range; 23 sits between 18 and 24; 52 is above 51.
	for _, episode := range []int{0, 10, 12, 16, 19, 23, 52, 9999} {
		if filter.Contains(episode) {
			t.Errorf("filter must not contain %d", episode)
		}
	}

	// A full-width comma is what a Chinese keyboard produces; treat it as a
	// separator instead of failing on it.
	fullWidth, err := ParseEpisodes("3，5")
	if err != nil || !fullWidth.Contains(3) || !fullWidth.Contains(5) {
		t.Fatalf("full-width comma = %#v, %v", fullWidth, err)
	}
}

// TestParseEpisodesRejectsBadSegments is the save-time contract: every bad
// segment is refused with its position and text, never silently skipped.
func TestParseEpisodesRejectsBadSegments(t *testing.T) {
	cases := []struct {
		spec     string
		wantText []string
	}{
		{"abc", []string{"第 1 段", `"abc"`, "不是集号"}},
		{"11,abc", []string{"第 2 段", `"abc"`}},
		{"30-10", []string{"第 1 段", `"30-10"`, "起点大于终点"}},
		{"11,30-10", []string{"第 2 段"}},
		{"0", []string{"第 1 段", "超出范围"}},
		{"10000", []string{"第 1 段", "超出范围"}},
		{"11,,17", []string{"第 2 段", "为空"}},
		{"11,", []string{"第 2 段", "为空"}},
		{"11-", []string{"第 1 段", "缺少集号"}},
		{"1-2-3", []string{"第 1 段", "不是集号"}},
		{"-5", []string{"第 1 段", "缺少集号"}},
	}
	for _, c := range cases {
		t.Run(c.spec, func(t *testing.T) {
			if _, err := ParseEpisodes(c.spec); err == nil {
				t.Fatalf("ParseEpisodes(%q) accepted a bad spec", c.spec)
			} else {
				for _, want := range c.wantText {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("error %q does not mention %q", err.Error(), want)
					}
				}
			}
		})
	}
}

// TestTaskEpisodesRoundTrip keeps the field byte-stable: an old task does not
// grow an "episodes" key on save, an explicit value survives.
func TestTaskEpisodesRoundTrip(t *testing.T) {
	var old Task
	if err := json.Unmarshal([]byte(`{"taskname":"旧任务","savepath":"/tv"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Episodes != "" {
		t.Fatalf("episodes = %q", old.Episodes)
	}
	if encoded, err := json.Marshal(&old); err != nil || strings.Contains(string(encoded), "episodes") {
		t.Fatalf("empty episodes should not be written: %s (%v)", encoded, err)
	}

	var task Task
	if err := json.Unmarshal([]byte(`{"taskname":"新任务","episodes":"11,17,18,24-51"}`), &task); err != nil {
		t.Fatal(err)
	}
	if task.Episodes != "11,17,18,24-51" {
		t.Fatalf("episodes = %q", task.Episodes)
	}
	filter, err := task.EpisodesOf()
	if err != nil || !filter.Contains(30) || filter.Contains(19) {
		t.Fatalf("EpisodesOf = %#v, %v", filter, err)
	}
	encoded, err := json.Marshal(&task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"episodes":"11,17,18,24-51"`) {
		t.Fatalf("explicit episodes lost: %s", encoded)
	}
}

// TestClearScheduleDropsInheritedScheduling covers the upgrade template copy: a
// copied task must be runnable now whatever its source task's enddate says.
func TestClearScheduleDropsInheritedScheduling(t *testing.T) {
	var task Task
	if err := json.Unmarshal([]byte(`{"taskname":"追更","savepath":"/tv","enddate":"2020-01-01","runweek":[1],"runtime":["08:00"]}`), &task); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.Local)
	if scheduled, err := task.IsScheduled(now); err != nil || scheduled {
		t.Fatalf("模板任务本应因 enddate 过期而不在周期内：%v/%v", scheduled, err)
	}
	task.ClearSchedule()
	if scheduled, err := task.IsScheduled(now); err != nil || !scheduled {
		t.Fatalf("ClearSchedule 后应立即可运行：%v/%v", scheduled, err)
	}
	encoded, err := json.Marshal(&task)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"enddate", "runweek", "runtime"} {
		if strings.Contains(string(encoded), `"`+key+`"`) {
			t.Fatalf("ClearSchedule left %q in the JSON: %s", key, encoded)
		}
	}
}

// TestTaskResaveDefaultsOff keeps the replacement switch opt-in: a task that
// never mentions resave must not grow the key, and an explicit true survives.
func TestTaskResaveDefaultsOff(t *testing.T) {
	var old Task
	if err := json.Unmarshal([]byte(`{"taskname":"旧任务","savepath":"/tv"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Resave {
		t.Fatal("resave must default to off")
	}
	if encoded, err := json.Marshal(&old); err != nil || strings.Contains(string(encoded), "resave") {
		t.Fatalf("off resave should not be written: %s (%v)", encoded, err)
	}

	var task Task
	if err := json.Unmarshal([]byte(`{"taskname":"升级","savepath":"/tv","resave":true}`), &task); err != nil {
		t.Fatal(err)
	}
	if !task.Resave {
		t.Fatal("resave:true lost")
	}
	encoded, err := json.Marshal(&task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"resave":true`) {
		t.Fatalf("resave:true not persisted: %s", encoded)
	}
}

// TestTaskPriorityDefaultsAndRoundTrip pins the P1-1 write contract: a task that
// never chose a priority keeps its config bytes, a chosen one round-trips, and an
// unknown value written by another version reads as normal instead of blocking
// the load.
func TestTaskPriorityDefaultsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"tasklist":[{"taskname":"旧任务","savepath":"/tv"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	// 改点别的把文件重写一遍：没有选过优先级的任务不应多出 priority 键。
	cfg.Tasks[0].ShareURLBan = "分享已失效"
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), `"priority"`) {
		t.Fatalf("save introduced priority:\n%s", saved)
	}

	// 选过的优先级要能原样往返。
	if err := os.WriteFile(path, []byte(`{"tasklist":[{"taskname":"升级","savepath":"/tv","priority":"high"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Tasks[0].Priority; got != "high" {
		t.Fatalf("加载的 priority = %q，want high", got)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Tasks[0].Priority; got != "high" {
		t.Fatalf("往返后的 priority = %q，want high", got)
	}

	// 未来版本写的未知值：加载不能失败，按 normal 解释。
	if err := os.WriteFile(path, []byte(`{"tasklist":[{"taskname":"未来版本","savepath":"/tv","priority":"urgent"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("未知 priority 阻塞了加载: %v", err)
	}
	if got := PriorityRank(cfg.Tasks[0].Priority); got != 2 {
		t.Fatalf("未知 priority 的权重 = %d，want normal(2)", got)
	}

	cases := []struct {
		input string
		want  string
		known bool
	}{
		{"", PriorityNormal, true},
		{"high", PriorityHigh, true},
		{" HIGH ", PriorityHigh, true},
		{"normal", PriorityNormal, true},
		{"low", PriorityLow, true},
		{"urgent", PriorityNormal, false},
	}
	for _, tc := range cases {
		got, known := NormalizePriority(tc.input)
		if got != tc.want || known != tc.known {
			t.Fatalf("NormalizePriority(%q) = %q,%v，want %q,%v", tc.input, got, known, tc.want, tc.known)
		}
	}
	if PriorityRank(PriorityHigh) <= PriorityRank(PriorityNormal) || PriorityRank(PriorityNormal) <= PriorityRank(PriorityLow) {
		t.Fatal("优先级权重顺序必须是 high > normal > low")
	}
}
