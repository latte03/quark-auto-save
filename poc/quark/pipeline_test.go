package quark

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
)

func newPipelineTask(savepath string) *Task {
	var task Task
	raw := fmt.Sprintf(`{"taskname":"测试","shareurl":"https://pan.quark.cn/s/abc","savepath":%q}`, savepath)
	if err := task.UnmarshalJSON([]byte(raw)); err != nil {
		panic(err)
	}
	return &task
}

func newFakeRunner(api *fakeAPI) (*Runner, *bytes.Buffer) {
	var out bytes.Buffer
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	return runner, &out
}

func TestDoSaveTaskBansInvalidShare(t *testing.T) {
	api := &fakeAPI{stokenErr: &APIError{Op: "share token", Status: 400, Code: 1, Message: "分享已失效"}}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree != nil {
		t.Fatalf("tree = %#v, want nil", tree)
	}
	if task.ShareURLBan != "分享已失效" {
		t.Fatalf("ban = %q", task.ShareURLBan)
	}
	if !strings.Contains(out.String(), "❌《测试》：分享已失效") {
		t.Fatalf("missing failure notice:\n%s", out.String())
	}
	if len(runner.Notices) != 1 || runner.Notices[0].Kind != NoticeSaveFailed ||
		runner.Notices[0].TaskName != "测试" || runner.Notices[0].Reason != "分享已失效" {
		t.Fatalf("structured failure notice = %#v", runner.Notices)
	}
}

func TestDoSaveTaskSkipsOnNetworkError(t *testing.T) {
	api := &fakeAPI{stokenErr: &APIError{Op: "http", Status: 500, Code: 1, Message: "request error"}}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	if _, err := runner.DoSaveTask(task); err != nil {
		t.Fatal(err)
	}
	if task.ShareURLBan != "" {
		t.Fatalf("network errors must not ban the share, got %q", task.ShareURLBan)
	}
	if !strings.Contains(out.String(), "跳过任务：网络异常") {
		t.Fatalf("missing skip log:\n%s", out.String())
	}
	if len(runner.Notices) != 1 || runner.Notices[0].Kind != NoticeSaveSkipped ||
		!strings.Contains(runner.Notices[0].Reason, "网络异常") {
		t.Fatalf("structured skip notice = %#v", runner.Notices)
	}
}

func TestDoSaveTaskReportsExistingBanAsSkipped(t *testing.T) {
	runner, out := newFakeRunner(&fakeAPI{})
	task := newPipelineTask("/tv")
	task.ShareURLBan = "分享已失效"
	tree, err := runner.DoSaveTask(task)
	if err != nil || tree != nil {
		t.Fatalf("tree=%v err=%v", tree, err)
	}
	if !strings.Contains(out.String(), "《测试》：分享已失效") {
		t.Fatalf("missing persisted ban log:\n%s", out.String())
	}
	if len(runner.Notices) != 1 || runner.Notices[0].Kind != NoticeSaveSkipped ||
		runner.Notices[0].Reason != "分享已失效" {
		t.Fatalf("structured skipped ban = %#v", runner.Notices)
	}
}

func TestDoSaveTaskEmptyShare(t *testing.T) {
	api := &fakeAPI{share: map[string][]ShareFile{}, dest: map[string][]ShareFile{"/tv": {}}}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	if _, err := runner.DoSaveTask(task); err != nil {
		t.Fatal(err)
	}
	if task.ShareURLBan != "分享为空，文件已被分享者删除" {
		t.Fatalf("ban = %q", task.ShareURLBan)
	}
	if !strings.Contains(out.String(), "分享为空") {
		t.Fatalf("missing empty-share log:\n%s", out.String())
	}
}

func TestDryRunPlansWithoutWriting(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {{FID: "f1", ShareFIDToken: "t1", FileName: "Show.S01E02.mkv", ObjCategory: "video"}}},
		dest:  map[string][]ShareFile{"/tv": {}},
	}
	runner, out := newFakeRunner(api)
	runner.DryRun = true
	task := newPipelineTask("/tv")
	task.Pattern = `.*\.(mp4|mkv)`
	task.Replace = `{TASKNAME}.{SXX}E{E}.{EXT}`
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 1 {
		t.Fatalf("tree = %#v", tree)
	}
	child := tree.Root().Children[0]
	if child.Data.FileNameRe != "测试.S01E02.mkv" || !child.Data.Planned || child.Data.FID != "" {
		t.Fatalf("planned node = %#v", child.Data)
	}
	if api.saves != 0 || len(api.renames) != 0 {
		t.Fatalf("dry-run wrote: saves=%d renames=%v", api.saves, api.renames)
	}
	if !strings.Contains(out.String(), "（演练）将转存 1 项") {
		t.Fatalf("missing dry-run log:\n%s", out.String())
	}
}

func TestSkipsExistingFile(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {{FID: "f1", FileName: "Show.S01E02.mkv"}}},
		dest:  map[string][]ShareFile{"/tv": {{FID: "d1", FileName: "Show.S01E02.mkv"}}},
	}
	runner, _ := newFakeRunner(api)
	task := newPipelineTask("/tv")
	task.Pattern = `.*`
	task.Replace = `{TASKNAME}.{EXT}`
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree != nil || api.saves != 0 {
		t.Fatalf("existing file was saved again: tree=%v saves=%d", tree, api.saves)
	}
}

func TestSaveFailureIsReported(t *testing.T) {
	api := &fakeAPI{
		share:   map[string][]ShareFile{"0": {{FID: "f1", ShareFIDToken: "t1", FileName: "a.mkv"}}},
		dest:    map[string][]ShareFile{"/tv": {}},
		saveErr: &APIError{Op: "save", Status: 400, Code: 1, Message: "空间不足"},
	}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree != nil {
		t.Fatalf("tree = %#v, want nil when no top fids came back", tree)
	}
	if !strings.Contains(out.String(), "转存失败：空间不足") {
		t.Fatalf("missing save failure log:\n%s", out.String())
	}
}

func TestUpdateSavepathFID(t *testing.T) {
	api := &fakeAPI{dest: map[string][]ShareFile{}}
	runner := NewRunner(api, nil)
	runner.Out = io.Discard
	task := newPipelineTask("/tv/new")
	if err := runner.UpdateSavepathFID([]*Task{task}); err != nil {
		t.Fatal(err)
	}
	if len(api.mkdirs) != 0 {
		t.Fatalf("dry-run created directories: %v", api.mkdirs)
	}
	runner.CreateDirs = true
	if err := runner.UpdateSavepathFID([]*Task{task}); err != nil {
		t.Fatal(err)
	}
	if len(api.mkdirs) != 1 || api.mkdirs[0] != "/tv/new" {
		t.Fatalf("mkdirs = %v", api.mkdirs)
	}
	if runner.savepathFID["/tv/new"] == "" {
		t.Fatalf("savepath fid not cached: %v", runner.savepathFID)
	}
}

func TestSaveBatchMatchesSavedFidsByName(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "A.mkv"},
			{FID: "f2", ShareFIDToken: "t2", FileName: "B.mkv"},
		}},
		dest:       map[string][]ShareFile{"/tv": {}},
		savedFiles: []ShareFile{{FID: "saved-a", FileName: "A.mkv"}, {FID: "saved-b", FileName: "B.mkv"}},
		shortFids:  1,
	}
	runner, out := newFakeRunner(api)
	tree, err := runner.DoSaveTask(newPipelineTask("/tv"))
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 2 {
		t.Fatalf("tree = %#v", tree)
	}
	got := map[string]string{}
	for _, child := range tree.Root().Children {
		got[child.Data.FileName] = child.Data.FID
	}
	if got["A.mkv"] != "saved-a" || got["B.mkv"] != "saved-b" {
		t.Fatalf("fids = %#v", got)
	}
	if !strings.Contains(out.String(), "数量不符") || !strings.Contains(out.String(), "匹配到 2/2") {
		t.Fatalf("missing reconcile log:\n%s", out.String())
	}
}

func TestSaveBatchSkipsItemMissingFromDestination(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "A.mkv"},
			{FID: "f2", ShareFIDToken: "t2", FileName: "B.mkv"},
		}},
		dest:       map[string][]ShareFile{"/tv": {}},
		savedFiles: []ShareFile{{FID: "saved-a", FileName: "A.mkv"}},
		shortFids:  1,
	}
	runner, out := newFakeRunner(api)
	tree, err := runner.DoSaveTask(newPipelineTask("/tv"))
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 1 {
		t.Fatalf("tree = %#v", tree)
	}
	if fid := tree.Root().Children[0].Data.FID; fid != "saved-a" {
		t.Fatalf("fid = %q", fid)
	}
	if !strings.Contains(out.String(), `找不到 "B.mkv"`) {
		t.Fatalf("missing skip log:\n%s", out.String())
	}
}

func TestUpdateSavepathFIDIgnoresEndDateForOnceTasks(t *testing.T) {
	api := &fakeAPI{dest: map[string][]ShareFile{}}
	runner := NewRunner(api, nil)
	runner.CreateDirs = true
	runner.Out = io.Discard

	var once Task
	if err := once.UnmarshalJSON([]byte(`{"taskname":"once","shareurl":"https://pan.quark.cn/s/abc","savepath":"/tv/once","mode":"once","enddate":"2020-01-01"}`)); err != nil {
		t.Fatal(err)
	}
	var scheduled Task
	if err := scheduled.UnmarshalJSON([]byte(`{"taskname":"daily","shareurl":"https://pan.quark.cn/s/abc","savepath":"/tv/daily","enddate":"2020-01-01"}`)); err != nil {
		t.Fatal(err)
	}
	if err := runner.UpdateSavepathFID([]*Task{&once, &scheduled}); err != nil {
		t.Fatal(err)
	}
	if len(api.mkdirs) != 1 || api.mkdirs[0] != "/tv/once" {
		t.Fatalf("mkdirs = %v", api.mkdirs)
	}
}

// TestPipelineFiltersEpisodesAfterRename pins P2-1: the judgment runs on the
// renamed file name, so an episode is selected by the number the pattern put
// there, and the dropped leaf never reaches the transfer plan.
func TestPipelineFiltersEpisodesAfterRename(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "Show.S01E01.mkv"},
			{FID: "f2", ShareFIDToken: "t2", FileName: "Show.S01E02.mkv"},
			{FID: "f3", ShareFIDToken: "t3", FileName: "Show.S01E03.mkv"},
		}},
		dest: map[string][]ShareFile{"/tv": {}},
	}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	task.Pattern = `.*\.mkv`
	task.Replace = `测试.S01E{E}.mkv`
	task.Episodes = "2-3"
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 2 {
		t.Fatalf("tree = %#v", tree)
	}
	var kept []string
	for _, child := range tree.Root().Children {
		kept = append(kept, child.Data.FileNameRe)
	}
	if strings.Join(kept, ",") != "测试.S01E02.mkv,测试.S01E03.mkv" {
		t.Fatalf("kept = %v", kept)
	}
	if len(api.renames) != 2 {
		t.Fatalf("only the kept leaves may be renamed: %v", api.renames)
	}
	for _, rename := range api.renames {
		if rename.Name == "测试.S01E01.mkv" {
			t.Fatalf("dropped episode was renamed: %v", api.renames)
		}
	}
	if !strings.Contains(out.String(), "按 episodes 过滤：保留 2，剔除 1") {
		t.Fatalf("missing filter summary:\n%s", out.String())
	}
}

// TestPipelineEpisodesDropsUnnumberedFiles covers the strict side of the
// whitelist: a file whose name carries no episode number is not proven to be in
// range, so it stays out of the plan as well.
func TestPipelineEpisodesDropsUnnumberedFiles(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "Show.S01E02.mkv"},
			{FID: "f2", ShareFIDToken: "t2", FileName: "readme.txt"},
		}},
		dest: map[string][]ShareFile{"/tv": {}},
	}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	task.Pattern = `.*`
	task.Episodes = "2"
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 1 {
		t.Fatalf("tree = %#v", tree)
	}
	if name := tree.Root().Children[0].Data.FileNameRe; name != "Show.S01E02.mkv" {
		t.Fatalf("kept = %q", name)
	}
	if !strings.Contains(out.String(), "按 episodes 过滤：保留 1，剔除 1") {
		t.Fatalf("missing filter summary:\n%s", out.String())
	}
}

// TestPipelineEpisodesEmptyKeepsEverythingAndStaysQuiet is the no-regression
// half: without the field nothing is filtered and no filter line is printed.
func TestPipelineEpisodesEmptyKeepsEverythingAndStaysQuiet(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "Show.S01E02.mkv"},
			{FID: "f2", ShareFIDToken: "t2", FileName: "readme.txt"},
		}},
		dest: map[string][]ShareFile{"/tv": {}},
	}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	task.Pattern = `.*`
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 2 {
		t.Fatalf("tree = %#v", tree)
	}
	if strings.Contains(out.String(), "按 episodes 过滤") {
		t.Fatalf("empty episodes must not log a filter line:\n%s", out.String())
	}
}

// TestPipelineBadEpisodesWarnsInsteadOfDroppingEverything covers a hand-edited
// config: the save API rejects it, but an already scheduled run must not transfer
// nothing because of it.
func TestPipelineBadEpisodesWarnsInsteadOfDroppingEverything(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "Show.S01E02.mkv"},
		}},
		dest: map[string][]ShareFile{"/tv": {}},
	}
	runner, out := newFakeRunner(api)
	task := newPipelineTask("/tv")
	task.Pattern = `.*`
	task.Episodes = "abc"
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 1 {
		t.Fatalf("tree = %#v", tree)
	}
	if !strings.Contains(out.String(), "⚠ episodes 解析失败，本次不做集号过滤") {
		t.Fatalf("missing warning:\n%s", out.String())
	}
}

// ---------- resave (P2-1 upgrade) ----------

// resaveAPI overrides fakeAPI's delete/recycle calls so a test can prove the old
// destination file is removed before the leaf is transferred again.
type resaveAPI struct {
	*fakeAPI
	deletes []string
	recycle []RecycleItem
	purged  []string
}

func (f *resaveAPI) Delete(fids []string) (string, error) {
	f.deletes = append(f.deletes, fids...)
	for _, fid := range fids {
		f.fakeAPI.removeDestFID(fid)
	}
	return "task-0", nil
}

func (f *resaveAPI) RecycleList() ([]RecycleItem, error) { return f.recycle, nil }

func (f *resaveAPI) RecycleRemove(recordIDs []string) error {
	f.purged = append(f.purged, recordIDs...)
	return nil
}

// newResaveFixture is one episode that is already in the destination under its
// final name: 新源.S01E02.mkv would become 剧集.S01E02.mkv, which exists as old-2.
func newResaveFixture() *resaveAPI {
	return &resaveAPI{fakeAPI: &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "sf-2", ShareFIDToken: "t2", FileName: "新源.S01E02.mkv"},
		}},
		dest: map[string][]ShareFile{"/tv": {
			{FID: "old-2", FileName: "剧集.S01E02.mkv"},
		}},
		savedFiles: []ShareFile{{FID: "saved-2", FileName: "剧集.S01E02.mkv"}},
	}, recycle: []RecycleItem{{RecordID: "record-2", FID: "old-2"}}}
}

func newResaveRunner(api API) (*Runner, *bytes.Buffer) {
	out := &bytes.Buffer{}
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = out
	return runner, out
}

func newResaveTask(resave bool) *Task {
	task := newPipelineTask("/tv")
	task.Pattern = `新源.*`
	task.Replace = `剧集.S01E{E}.mkv`
	task.Episodes = "2"
	task.Resave = resave
	return task
}

// TestResaveOffStillSkipsExistingFile pins the default: without resave a task
// that finds its final name in the destination transfers nothing and deletes
// nothing.
func TestResaveOffStillSkipsExistingFile(t *testing.T) {
	api := newResaveFixture()
	runner, out := newResaveRunner(api)
	tree, err := runner.DoSaveTask(newResaveTask(false))
	if err != nil {
		t.Fatal(err)
	}
	if tree != nil || api.saves != 0 {
		t.Fatalf("existing file was handled: tree=%v saves=%d", tree, api.saves)
	}
	if len(api.deletes) != 0 {
		t.Fatalf("resave off deleted something: %v", api.deletes)
	}
	if len(runner.Replacements) != 0 || strings.Contains(out.String(), "重存") {
		t.Fatalf("resave off must not log replacements: %v\n%s", runner.Replacements, out.String())
	}
}

// TestResaveReplacesExistingFile is the upgrade path: delete the old copy once,
// purge its recycle record, then transfer and rename the episode as usual.
func TestResaveReplacesExistingFile(t *testing.T) {
	api := newResaveFixture()
	runner, out := newResaveRunner(api)
	tree, err := runner.DoSaveTask(newResaveTask(true))
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 1 {
		t.Fatalf("tree = %#v", tree)
	}
	if name := tree.Root().Children[0].Data.FileNameRe; name != "剧集.S01E02.mkv" {
		t.Fatalf("saved leaf = %q", name)
	}
	if len(api.deletes) != 1 || api.deletes[0] != "old-2" {
		t.Fatalf("deletes = %v, want [old-2]", api.deletes)
	}
	if api.saves != 1 {
		t.Fatalf("saves = %d, want 1", api.saves)
	}
	if len(api.purged) != 1 || api.purged[0] != "record-2" {
		t.Fatalf("recycle purge = %v, want [record-2]", api.purged)
	}
	if len(api.renames) != 1 || api.renames[0].Name != "剧集.S01E02.mkv" {
		t.Fatalf("renames = %v", api.renames)
	}
	if len(runner.Replacements) != 1 || runner.Replacements[0] != "剧集.S01E02.mkv" {
		t.Fatalf("replacements = %v", runner.Replacements)
	}
	if !strings.Contains(out.String(), "重存：删除 剧集.S01E02.mkv（旧 old-2）") {
		t.Fatalf("missing resave log:\n%s", out.String())
	}
	if len(runner.Notices) != 1 || runner.Notices[0].Kind != NoticeSaveSuccess ||
		runner.Notices[0].Count != 1 || len(runner.Notices[0].Items) != 1 {
		t.Fatalf("structured success notice = %#v", runner.Notices)
	}
}

// TestResaveDryRunOnlyPlans covers the drill: no delete request, but the plan
// still shows the replacement so a caller can see what a real run would do.
func TestResaveDryRunOnlyPlans(t *testing.T) {
	api := newResaveFixture()
	runner, out := newResaveRunner(api)
	runner.DryRun = true
	tree, err := runner.DoSaveTask(newResaveTask(true))
	if err != nil {
		t.Fatal(err)
	}
	if tree == nil || tree.Size() != 1 || !tree.Root().Children[0].Data.Planned {
		t.Fatalf("tree = %#v", tree)
	}
	if len(api.deletes) != 0 || api.saves != 0 {
		t.Fatalf("dry run wrote: deletes=%v saves=%d", api.deletes, api.saves)
	}
	if len(runner.Replacements) != 1 {
		t.Fatalf("replacements = %v", runner.Replacements)
	}
	if !strings.Contains(out.String(), "（演练）将删除并重存 剧集.S01E02.mkv") {
		t.Fatalf("missing drill resave log:\n%s", out.String())
	}
}

// TestResaveWithoutOldFidFailsLoudly: a destination entry without a fid cannot be
// replaced, and the task must stop instead of saving over it blindly.
func TestResaveWithoutOldFidFailsLoudly(t *testing.T) {
	api := newResaveFixture()
	api.dest["/tv"] = []ShareFile{{FileName: "剧集.S01E02.mkv"}}
	runner, _ := newResaveRunner(api)
	tree, err := runner.DoSaveTask(newResaveTask(true))
	if err == nil {
		t.Fatalf("resave without a fid must fail, tree = %#v", tree)
	}
	if !strings.Contains(err.Error(), "找不到") {
		t.Fatalf("error = %v", err)
	}
	if api.saves != 0 || len(api.deletes) != 0 {
		t.Fatalf("nothing may be written: saves=%d deletes=%v", api.saves, api.deletes)
	}
}

// failingResaveAPI makes the delete request fail: half a replacement is worse
// than none, so the task must stop before transferring anything.
type failingResaveAPI struct{ *resaveAPI }

func (f *failingResaveAPI) Delete([]string) (string, error) {
	return "", &APIError{Op: "delete", Status: 400, Code: 1, Message: "空间不足"}
}

func TestResaveDeleteFailureStopsTask(t *testing.T) {
	base := newResaveFixture()
	runner, _ := newResaveRunner(&failingResaveAPI{resaveAPI: base})
	tree, err := runner.DoSaveTask(newResaveTask(true))
	if err == nil {
		t.Fatalf("a failed delete must fail the task, tree = %#v", tree)
	}
	if !strings.Contains(err.Error(), "删除已存在的文件") {
		t.Fatalf("error = %v", err)
	}
	if base.saves != 0 {
		t.Fatalf("nothing may be transferred after a failed delete: saves=%d", base.saves)
	}
}
