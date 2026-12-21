package quark

import (
	"errors"
	"strings"
	"testing"
)

// renameSpyAPI counts directory listings and can inject per-file failures.
type renameSpyAPI struct {
	*fakeAPI
	saveFinished   bool
	lsAll          map[string]int
	lsAfterSave    map[string]int
	moveFailures   map[string]int
	renameFailures map[string]int
}

func newRenameSpy(api *fakeAPI) *renameSpyAPI {
	return &renameSpyAPI{
		fakeAPI:        api,
		lsAll:          map[string]int{},
		lsAfterSave:    map[string]int{},
		moveFailures:   map[string]int{},
		renameFailures: map[string]int{},
	}
}

func (a *renameSpyAPI) SaveFile(fidList, fidTokenList []string, toPdirFID, pwdID, stoken string) (string, error) {
	id, err := a.fakeAPI.SaveFile(fidList, fidTokenList, toPdirFID, pwdID, stoken)
	a.saveFinished = true
	return id, err
}

func (a *renameSpyAPI) LsDir(pdirFID string) ([]ShareFile, error) {
	path := strings.TrimPrefix(pdirFID, "dest:")
	a.lsAll[path]++
	if a.saveFinished {
		a.lsAfterSave[path]++
	}
	return a.fakeAPI.LsDir(pdirFID)
}

func (a *renameSpyAPI) MoveFiles(fids []string, toPdirFID string) error {
	for _, fid := range fids {
		if a.moveFailures[fid] > 0 {
			a.moveFailures[fid]--
			return errors.New("move failed")
		}
	}
	return a.fakeAPI.MoveFiles(fids, toPdirFID)
}

func (a *renameSpyAPI) Rename(fid, fileName string) error {
	if a.renameFailures[fid] > 0 {
		a.renameFailures[fid]--
		return errors.New("rename failed")
	}
	return a.fakeAPI.Rename(fid, fileName)
}

func renameTestTree(tree *Tree, entries ...NodeData) {
	tree.SetRoot(&TreeNode{ID: "0", Name: "/tv", Data: NodeData{IsDir: true}})
	root := tree.Root()
	for _, entry := range entries {
		tree.Add(root, entry.FileName, entry.FID, entry)
	}
}

// Several new files moved into one sub-directory share its initial listing:
// EnsureSubdir still resolves each target, but LsDir is called only once.
func TestDoRenameListsSubdirOnceForManyFiles(t *testing.T) {
	base := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "raw01.mkv", ObjCategory: "video"},
			{FID: "f2", ShareFIDToken: "t2", FileName: "raw02.mkv", ObjCategory: "video"},
			{FID: "f3", ShareFIDToken: "t3", FileName: "raw03.mkv", ObjCategory: "video"},
		}},
		dest: map[string][]ShareFile{"/tv": {}},
		savedFiles: []ShareFile{
			{FID: "top-0001", FileName: "raw01.mkv"},
			{FID: "top-0002", FileName: "raw02.mkv"},
			{FID: "top-0003", FileName: "raw03.mkv"},
		},
	}
	api := newRenameSpy(base)
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `Season 01/\1`

	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatalf("DoSaveTask: %v", err)
	}
	if got := api.lsAll["/tv/Season 01"]; got != 1 {
		t.Fatalf("LsDir(/tv/Season 01) calls = %d, want 1 (after save %d)", got, api.lsAfterSave["/tv/Season 01"])
	}
	if got := api.lsAfterSave["/tv/Season 01"]; got != 1 {
		t.Fatalf("post-save LsDir calls = %d, want 1", got)
	}
	if len(api.moves) != 3 || len(api.renames) != 3 {
		t.Fatalf("moves=%v renames=%v, want 3 each", api.moves, api.renames)
	}
	for i, want := range []string{"/tv/Season 01/raw01.mkv", "/tv/Season 01/raw02.mkv", "/tv/Season 01/raw03.mkv"} {
		if got := tree.Root().Children[i].Data.Path; got != want {
			t.Fatalf("node %d path = %q, want %q", i, got, want)
		}
	}
}

// A failed move must leave the target names untouched, so a later file may
// still take the same target name in this pass.
func TestDoRenameMoveFailureDoesNotOccupyName(t *testing.T) {
	api := newRenameSpy(&fakeAPI{
		dest: map[string][]ShareFile{
			"/tv": {
				{FID: "top-1", FileName: "raw1.mkv"},
				{FID: "top-2", FileName: "raw2.mkv"},
				{FID: "top-3", FileName: "raw3.mkv"},
			},
			"/tv/Season 01": {},
		},
	})
	api.moveFailures["top-1"] = 1
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	tree := NewTree()
	renameTestTree(tree,
		NodeData{FID: "top-1", FileName: "raw1.mkv", FileNameRe: "Season 01/E01.mkv"},
		NodeData{FID: "top-2", FileName: "raw2.mkv", FileNameRe: "Season 01/E01.mkv"},
		NodeData{FID: "top-3", FileName: "raw3.mkv", FileNameRe: "Season 01/E01.mkv"},
	)

	runner.doRename(tree)

	if api.moves["top-1"] != nil {
		t.Fatalf("failed move recorded as moved: %v", api.moves)
	}
	if len(api.moves["top-2"]) != 1 || len(api.renames) != 1 || api.renames[0].FID != "top-2" {
		t.Fatalf("second file did not take the free target: moves=%v renames=%v", api.moves, api.renames)
	}
	if api.moves["top-3"] != nil {
		t.Fatalf("already placed target was moved again: %v", api.moves)
	}
	if got := api.lsAll["/tv/Season 01"]; got != 1 {
		t.Fatalf("LsDir calls = %d, want 1", got)
	}
	children := tree.Root().Children
	if got := children[0].Data.Path; got != "/tv/raw1.mkv" {
		t.Fatalf("move-failed node path = %q", got)
	}
	if got := children[1].Data.Path; got != "/tv/Season 01/E01.mkv" {
		t.Fatalf("successful node path = %q", got)
	}
	if got := children[2].Data.Path; got != "/tv/raw3.mkv" {
		t.Fatalf("placed-skipped node path = %q", got)
	}
	if log := out.String(); !strings.Contains(log, "移动失败，跳过改名") || !strings.Contains(log, "本次运行已放入 Season 01/E01.mkv，跳过") {
		t.Fatalf("missing expected logs:\n%s", log)
	}
}

// If MoveFiles succeeds but Rename fails, the file remains in the subdir under
// its original name. A later file targeting that old name must see the
// conflict instead of moving over it; the failed final name stays free.
func TestDoRenameTracksOldNameAfterRenameFailure(t *testing.T) {
	api := newRenameSpy(&fakeAPI{
		dest: map[string][]ShareFile{
			"/tv": {
				{FID: "top-1", FileName: "raw1.mkv"},
				{FID: "top-2", FileName: "raw2.mkv"},
				{FID: "top-3", FileName: "raw3.mkv"},
			},
			"/tv/Season 01": {},
		},
	})
	api.renameFailures["top-1"] = 1
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	tree := NewTree()
	renameTestTree(tree,
		NodeData{FID: "top-1", FileName: "raw1.mkv", FileNameRe: "Season 01/new.mkv"},
		NodeData{FID: "top-2", FileName: "raw2.mkv", FileNameRe: "Season 01/raw1.mkv"},
		NodeData{FID: "top-3", FileName: "raw3.mkv", FileNameRe: "Season 01/new.mkv"},
	)

	runner.doRename(tree)

	if len(api.moves["top-1"]) != 1 || api.moves["top-2"] != nil || len(api.moves["top-3"]) != 1 {
		t.Fatalf("moves = %v, want top-1 and top-3 only", api.moves)
	}
	if len(api.renames) != 1 || api.renames[0] != (planRename{FID: "top-3", Name: "new.mkv"}) {
		t.Fatalf("renames = %v, want only top-3 -> new.mkv", api.renames)
	}
	children := tree.Root().Children
	wantPaths := []string{"/tv/Season 01/raw1.mkv", "/tv/raw2.mkv", "/tv/Season 01/new.mkv"}
	for i, want := range wantPaths {
		if got := children[i].Data.Path; got != want {
			t.Fatalf("node %d path = %q, want %q", i, got, want)
		}
	}
	log := out.String()
	for _, want := range []string{"失败，rename failed", `子目录已有同名文件 "raw1.mkv"，跳过（保留原文件，不覆盖）`} {
		if !strings.Contains(log, want) {
			t.Fatalf("log missing %q:\n%s", want, log)
		}
	}
	if got := api.lsAll["/tv/Season 01"]; got != 1 {
		t.Fatalf("LsDir calls = %d, want 1", got)
	}
}

// A successful rename frees the moved-from name (unless an existing entry had
// it), adds the final name, and keeps placed/duplicate handling unchanged.
func TestDoRenameSuccessUpdatesOccupiedNames(t *testing.T) {
	api := newRenameSpy(&fakeAPI{
		dest: map[string][]ShareFile{
			"/tv": {
				{FID: "top-1", FileName: "raw1.mkv"},
				{FID: "top-2", FileName: "raw2.mkv"},
				{FID: "top-3", FileName: "raw3.mkv"},
			},
			"/tv/Season 01": {},
		},
	})
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	tree := NewTree()
	renameTestTree(tree,
		NodeData{FID: "top-1", FileName: "raw1.mkv", FileNameRe: "Season 01/E01.mkv"},
		NodeData{FID: "top-2", FileName: "raw2.mkv", FileNameRe: "Season 01/raw1.mkv"},
		NodeData{FID: "top-3", FileName: "raw3.mkv", FileNameRe: "Season 01/E01.mkv"},
	)

	runner.doRename(tree)

	if len(api.moves) != 2 || len(api.moves["top-1"]) != 1 || len(api.moves["top-2"]) != 1 || api.moves["top-3"] != nil {
		t.Fatalf("moves = %v, want top-1 and top-2 only", api.moves)
	}
	wantRenames := []planRename{{FID: "top-1", Name: "E01.mkv"}, {FID: "top-2", Name: "raw1.mkv"}}
	if len(api.renames) != len(wantRenames) || api.renames[0] != wantRenames[0] || api.renames[1] != wantRenames[1] {
		t.Fatalf("renames = %v, want %v", api.renames, wantRenames)
	}
	children := tree.Root().Children
	wantPaths := []string{"/tv/Season 01/E01.mkv", "/tv/Season 01/raw1.mkv", "/tv/raw3.mkv"}
	for i, want := range wantPaths {
		if got := children[i].Data.Path; got != want {
			t.Fatalf("node %d path = %q, want %q", i, got, want)
		}
	}
	if log := out.String(); !strings.Contains(log, "本次运行已放入 Season 01/E01.mkv，跳过") {
		t.Fatalf("missing placed duplicate log:\n%s", log)
	}
	if got := api.lsAll["/tv/Season 01"]; got != 1 {
		t.Fatalf("LsDir calls = %d, want 1", got)
	}
}

// With ignore_extension, the index must return the real destination name so
// resave can find the original fid instead of failing with a stripped stem.
func TestResaveIgnoreExtensionUsesOriginalListingName(t *testing.T) {
	api := &resaveAPI{
		fakeAPI: &fakeAPI{
			share: map[string][]ShareFile{"0": {{
				FID: "sf-1", ShareFIDToken: "t1", FileName: "Show.S01E02.mkv", ObjCategory: "video",
			}}},
			dest: map[string][]ShareFile{"/tv": {
				{FID: "old-1", FileName: "Show.S01E02.MKV"},
			}},
			savedFiles: []ShareFile{{FID: "saved-1", FileName: "Show.S01E02.mkv"}},
		},
		recycle: []RecycleItem{{RecordID: "record-1", FID: "old-1"}},
	}
	runner, out := newResaveRunner(api)
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `\1`
	task.IgnoreExtension = true
	task.Resave = true

	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatalf("DoSaveTask: %v", err)
	}
	if len(api.deletes) != 1 || api.deletes[0] != "old-1" {
		t.Fatalf("deletes = %v, want [old-1]", api.deletes)
	}
	if len(runner.Replacements) != 1 || runner.Replacements[0] != "Show.S01E02.MKV" {
		t.Fatalf("replacements = %v, want [Show.S01E02.MKV]", runner.Replacements)
	}
	if api.saves != 1 || tree == nil || tree.Size() != 1 {
		t.Fatalf("saves=%d tree=%v", api.saves, tree)
	}
	if got := tree.Root().Children[0].Data.FileNameRe; got != "Show.S01E02.mkv" {
		t.Fatalf("saved name = %q", got)
	}
	_ = out
}

// A resave during planning removes the old name from r.subdirFiles. The name
// index used for the next incoming file must be rebuilt from that updated
// listing, otherwise it would try to resave the already-deleted fid again.
func TestSubdirIndexStaysConsistentAfterResave(t *testing.T) {
	api := &resaveAPI{
		fakeAPI: &fakeAPI{
			share: map[string][]ShareFile{"0": {
				{FID: "f1", ShareFIDToken: "t1", FileName: "raw1.mkv", ObjCategory: "video"},
				{FID: "f2", ShareFIDToken: "t2", FileName: "raw2.mkv", ObjCategory: "video"},
			}},
			dest: map[string][]ShareFile{
				"/tv":           {},
				"/tv/Season 01": {{FID: "old-fixed", FileName: "fixed.mkv"}},
			},
			savedFiles: []ShareFile{
				{FID: "top-0001", FileName: "raw1.mkv"},
				{FID: "top-0002", FileName: "raw2.mkv"},
			},
		},
		recycle: []RecycleItem{{RecordID: "record-fixed", FID: "old-fixed"}},
	}
	runner, _ := newResaveRunner(api)
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `Season 01/fixed.mkv`
	task.Resave = true

	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatalf("DoSaveTask: %v", err)
	}
	if len(api.deletes) != 1 || api.deletes[0] != "old-fixed" {
		t.Fatalf("deletes = %v, want old-fixed once", api.deletes)
	}
	if len(runner.Replacements) != 1 || runner.Replacements[0] != "fixed.mkv" {
		t.Fatalf("replacements = %v", runner.Replacements)
	}
	if len(runner.subdirFiles["/tv/Season 01"]) != 0 {
		t.Fatalf("cached subdir entries after resave = %v, want empty", runner.subdirFiles["/tv/Season 01"])
	}
	if api.saves != 1 || tree == nil || tree.Size() != 2 {
		t.Fatalf("saves=%d tree=%v", api.saves, tree)
	}
	children := tree.Root().Children
	if got := children[0].Data.Path; got != "/tv/Season 01/fixed.mkv" {
		t.Fatalf("first node path = %q", got)
	}
	if got := children[1].Data.Path; got != "/tv/raw2.mkv" {
		t.Fatalf("second node path = %q", got)
	}
}
