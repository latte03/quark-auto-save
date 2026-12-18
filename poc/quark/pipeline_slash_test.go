package quark

import (
	"strings"
	"testing"
)

// runSlash performs one save whose single share file "raw.mkv" is renamed by
// the rule "^(.*)$" with the given replacement, so replace names the result
// directly: "Season 01/\1" keeps the original name and files it under
// "Season 01". The transferred file lands in the destination as top-0001.
func runSlash(t *testing.T, dest string, destFiles map[string][]ShareFile, replace string, dryRun bool) (*fakeAPI, *strings.Builder, *Tree) {
	t.Helper()
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {{
			FID: "f1", ShareFIDToken: "t1", FileName: "raw.mkv", ObjCategory: "video",
		}}},
		dest:       destFiles,
		savedFiles: []ShareFile{{FID: "top-0001", FileName: "raw.mkv"}},
	}
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = dryRun
	runner.Out = &out
	task := newPipelineTask(dest)
	task.Pattern = `^(.*)$`
	task.Replace = replace
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatalf("DoSaveTask: %v", err)
	}
	return api, &out, tree
}

func TestSplitRenamedName(t *testing.T) {
	cases := []struct {
		in           string
		subdir, base string
		ok           bool
	}{
		{"E01.mkv", "", "E01.mkv", true},
		{"Season 01/E01.mkv", "Season 01", "E01.mkv", true},
		{"Season 01/Extras/E01.mkv", "Season 01/Extras", "E01.mkv", true},
		{"//Season 01//./E01.mkv", "Season 01", "E01.mkv", true},
		{"../E01.mkv", "", "", false},
		{"Season 01/../E01.mkv", "", "", false},
		{`Season 01\E01.mkv`, "", "", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		subdir, base, ok := SplitRenamedName(c.in)
		if subdir != c.subdir || base != c.base || ok != c.ok {
			t.Errorf("SplitRenamedName(%q) = (%q, %q, %v), want (%q, %q, %v)",
				c.in, subdir, base, ok, c.subdir, c.base, c.ok)
		}
	}
}

// A replacement without "/" keeps the plain rename: no directory is touched.
func TestRenameWithoutSlashIsUnchanged(t *testing.T) {
	api, out, tree := runSlash(t, "/tv", map[string][]ShareFile{"/tv": {}}, `E01-\1`, false)
	if len(api.mkdirs) != 0 || api.moves != nil {
		t.Fatalf("plain rename touched directories: mkdirs=%v moves=%v", api.mkdirs, api.moves)
	}
	if len(api.renames) != 1 || api.renames[0] != (planRename{FID: "top-0001", Name: "E01-raw.mkv"}) {
		t.Fatalf("renames = %v", api.renames)
	}
	if !strings.Contains(out.String(), "重命名：raw.mkv → E01-raw.mkv") {
		t.Fatalf("missing rename log:\n%s", out.String())
	}
	if got := tree.Root().Children[0].Data.Path; got != "/tv/E01-raw.mkv" {
		t.Fatalf("path = %q", got)
	}
}

// A replacement with "/" creates the missing sub-directory, moves the file
// there and renames it. The tree node then points at the real location, so
// the local download and the notification tree are right.
func TestRenameWithSlashCreatesSubdirAndMoves(t *testing.T) {
	api, out, tree := runSlash(t, "/tv", map[string][]ShareFile{"/tv": {}}, `Season 01/\1`, false)
	if len(api.mkdirs) != 1 || api.mkdirs[0] != "/tv/Season 01" {
		t.Fatalf("mkdirs = %v, want [/tv/Season 01]", api.mkdirs)
	}
	if len(api.moves["top-0001"]) != 1 || api.moves["top-0001"][0] != "/tv/Season 01" {
		t.Fatalf("moves = %v", api.moves)
	}
	if len(api.renames) != 1 || api.renames[0] != (planRename{FID: "top-0001", Name: "raw.mkv"}) {
		t.Fatalf("renames = %v, want the bare name", api.renames)
	}
	node := tree.Root().Children[0]
	if node.Data.Path != "/tv/Season 01/raw.mkv" {
		t.Fatalf("path = %q", node.Data.Path)
	}
	if !strings.Contains(node.Name, "Season 01/raw.mkv") {
		t.Fatalf("tree label = %q", node.Name)
	}
	for _, want := range []string{"创建子目录：/tv/Season 01", "移动并重命名：raw.mkv → Season 01/raw.mkv"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, out.String())
		}
	}
}

// Multi-level directories are created one segment at a time, and a segment
// that already exists is reused rather than re-created.
func TestRenameWithSlashReusesExistingDirAndCreatesMissingLevels(t *testing.T) {
	api, _, _ := runSlash(t, "/tv", map[string][]ShareFile{"/tv": {}, "/tv/Season 01": {}}, `Season 01/Extras/\1`, false)
	if len(api.mkdirs) != 1 || api.mkdirs[0] != "/tv/Season 01/Extras" {
		t.Fatalf("mkdirs = %v, want only /tv/Season 01/Extras", api.mkdirs)
	}
	if api.moves["top-0001"][0] != "/tv/Season 01/Extras" {
		t.Fatalf("moves = %v", api.moves)
	}
}

// lateConflictAPI adds a same-named file to the sub-directory when the
// transfer happens: it models a conflict that only appears after planning, so
// the move step itself has to notice it.
type lateConflictAPI struct{ *fakeAPI }

func (f *lateConflictAPI) SaveFile(fidList, fidTokenList []string, toPdirFID, pwdID, stoken string) (string, error) {
	f.dest["/tv/Season 01"] = append(cloneFiles(f.dest["/tv/Season 01"]), ShareFile{FID: "late", FileName: "raw.mkv"})
	return f.fakeAPI.SaveFile(fidList, fidTokenList, toPdirFID, pwdID, stoken)
}

// A same-named file that turns up in the sub-directory before the move leaves
// the new file where the transfer put it: it is neither moved nor renamed, and
// the log says why.
func TestRenameWithSlashSkipsWhenTargetExists(t *testing.T) {
	base := &fakeAPI{
		share: map[string][]ShareFile{"0": {{
			FID: "f1", ShareFIDToken: "t1", FileName: "raw.mkv", ObjCategory: "video",
		}}},
		dest: map[string][]ShareFile{
			"/tv":           {},
			"/tv/Season 01": {},
		},
		savedFiles: []ShareFile{{FID: "top-0001", FileName: "raw.mkv"}},
	}
	api := &lateConflictAPI{fakeAPI: base}
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `Season 01/\1`
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if base.saves != 1 {
		t.Fatalf("saves = %d, want 1", base.saves)
	}
	if base.moves != nil || len(base.renames) != 0 {
		t.Fatalf("existing target was overwritten: moves=%v renames=%v", base.moves, base.renames)
	}
	if len(base.mkdirs) != 0 {
		t.Fatalf("sub-directory was re-created: %v", base.mkdirs)
	}
	if !strings.Contains(out.String(), `子目录已有同名文件 "raw.mkv"，跳过`) {
		t.Fatalf("missing skip log:\n%s", out.String())
	}
	// The node must describe where the skipped file really is: untouched in
	// the save directory under its original name.
	node := tree.Root().Children[0]
	if node.Data.Path != "/tv/raw.mkv" || node.Data.FileNameRe != "raw.mkv" || strings.Contains(node.Name, "Season 01") {
		t.Fatalf("skipped node = %+v (%q)", node.Data, node.Name)
	}
}

// A ".." segment would place the file outside the save path, so it is refused.
func TestRenameWithSlashRejectsParentSegment(t *testing.T) {
	api, out, tree := runSlash(t, "/tv", map[string][]ShareFile{"/tv": {}}, `../\1`, false)
	if len(api.renames) != 0 || api.moves != nil || len(api.mkdirs) != 0 {
		t.Fatalf(".. escaped: renames=%v moves=%v mkdirs=%v", api.renames, api.moves, api.mkdirs)
	}
	if !strings.Contains(out.String(), "不能包含 ..") {
		t.Fatalf("missing refusal log:\n%s", out.String())
	}
	if node := tree.Root().Children[0]; node.Data.Path != "/tv/raw.mkv" {
		t.Fatalf("node path = %q, want the untouched original location", node.Data.Path)
	}
}

// A drill run reports what it would do and writes nothing.
func TestRenameWithSlashDryRunWritesNothing(t *testing.T) {
	api, out, _ := runSlash(t, "/tv", map[string][]ShareFile{"/tv": {}}, `Season 01/\1`, true)
	if len(api.mkdirs) != 0 || api.moves != nil || len(api.renames) != 0 {
		t.Fatalf("dry-run wrote: mkdirs=%v moves=%v renames=%v", api.mkdirs, api.moves, api.renames)
	}
	if !strings.Contains(out.String(), "（演练）将确保子目录存在：/tv/Season 01") {
		t.Fatalf("missing dry-run log:\n%s", out.String())
	}
}

// Two files of the same run that the rule maps to one target: only the first
// is moved in; the second is skipped without touching the drive again.
func TestRenameWithSlashSkipsSecondFileMappedToSameTarget(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {
			{FID: "f1", ShareFIDToken: "t1", FileName: "raw1.mkv", ObjCategory: "video"},
			{FID: "f2", ShareFIDToken: "t2", FileName: "raw2.mkv", ObjCategory: "video"},
		}},
		dest: map[string][]ShareFile{"/tv": {}},
		savedFiles: []ShareFile{
			{FID: "top-0001", FileName: "raw1.mkv"},
			{FID: "top-0002", FileName: "raw2.mkv"},
		},
	}
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `Season 01/same.mkv`
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if api.saves != 1 {
		t.Fatalf("saves = %d, want 1 batch", api.saves)
	}
	if len(api.moves["top-0001"]) != 1 || api.moves["top-0002"] != nil {
		t.Fatalf("moves = %v, want only top-0001 moved", api.moves)
	}
	if len(api.renames) != 1 || api.renames[0].FID != "top-0001" {
		t.Fatalf("renames = %v", api.renames)
	}
	if !strings.Contains(out.String(), "本次运行已放入 Season 01/same.mkv，跳过") {
		t.Fatalf("missing in-run duplicate log:\n%s", out.String())
	}
	nodes := tree.Root().Children
	if len(nodes) != 2 {
		t.Fatalf("tree children = %d", len(nodes))
	}
	if nodes[0].Data.Path != "/tv/Season 01/same.mkv" || nodes[1].Data.Path != "/tv/raw2.mkv" {
		t.Fatalf("node paths = %q, %q", nodes[0].Data.Path, nodes[1].Data.Path)
	}
}

// {I}/{II} numbering has to continue from the numbers already inside the
// sub-directory. Otherwise the next run starts at 01 again and collides.
func TestRenameWithSlashNumberingContinuesFromSubdir(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {{
			FID: "f1", ShareFIDToken: "t1", FileName: "新的一集.mkv", ObjCategory: "video", UpdatedAt: 9000,
		}}},
		dest: map[string][]ShareFile{
			"/tv": {},
			"/tv/Season 01": {
				{FID: "old1", FileName: "01.mkv"},
				{FID: "old2", FileName: "02.mkv"},
			},
		},
		savedFiles: []ShareFile{{FID: "top-0001", FileName: "新的一集.mkv"}},
	}
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `Season 01/{II}.mkv`
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if api.moves["top-0001"][0] != "/tv/Season 01" {
		t.Fatalf("moves = %v", api.moves)
	}
	if len(api.renames) != 1 || api.renames[0].Name != "03.mkv" {
		t.Fatalf("renames = %v, want 03.mkv (after existing 01, 02)", api.renames)
	}
	if node := tree.Root().Children[0]; node.Data.Path != "/tv/Season 01/03.mkv" {
		t.Fatalf("node path = %q", node.Data.Path)
	}
}

// On a later run the renamed file already sits in the sub-directory. That has
// to count as "already saved": nothing is transferred again, so no duplicate
// is left behind in the save directory.
func TestRenameWithSlashTargetExistsSkipsTransferOnLaterRun(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{"0": {{
			FID: "f1", ShareFIDToken: "t1", FileName: "raw.mkv", ObjCategory: "video",
		}}},
		dest: map[string][]ShareFile{
			"/tv":           {},
			"/tv/Season 01": {{FID: "old", FileName: "raw.mkv"}},
		},
		savedFiles: []ShareFile{{FID: "top-0001", FileName: "raw.mkv"}},
	}
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `Season 01/\1`
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if api.saves != 0 {
		t.Fatalf("already-renamed file was transferred again: saves=%d", api.saves)
	}
	if tree != nil {
		t.Fatalf("nothing new was expected, got tree %+v", tree)
	}
	if api.moves != nil || len(api.renames) != 0 || len(api.mkdirs) != 0 {
		t.Fatalf("skip wrote: moves=%v renames=%v mkdirs=%v", api.moves, api.renames, api.mkdirs)
	}
	if !strings.Contains(out.String(), "跳过：目标已存在 /tv/Season 01/raw.mkv") {
		t.Fatalf("missing existing-target log:\n%s", out.String())
	}
}

// With resave on, a same-named file in the sub-directory is replaced: deleted
// and purged from the recycle bin first, then the new file is moved in.
func TestRenameWithSlashResaveReplacesExistingTarget(t *testing.T) {
	api := &resaveAPI{fakeAPI: &fakeAPI{
		share: map[string][]ShareFile{"0": {{
			FID: "f1", ShareFIDToken: "t1", FileName: "raw.mkv", ObjCategory: "video",
		}}},
		dest: map[string][]ShareFile{
			"/tv":           {},
			"/tv/Season 01": {{FID: "old", FileName: "raw.mkv"}},
		},
		savedFiles: []ShareFile{{FID: "top-0001", FileName: "raw.mkv"}},
	}, recycle: []RecycleItem{{RecordID: "record-old", FID: "old"}}}
	var out strings.Builder
	runner := NewRunner(api, nil)
	runner.DryRun = false
	runner.Out = &out
	task := newPipelineTask("/tv")
	task.Pattern = `^(.*)$`
	task.Replace = `Season 01/\1`
	task.Resave = true
	tree, err := runner.DoSaveTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if len(api.deletes) != 1 || api.deletes[0] != "old" {
		t.Fatalf("deletes = %v, want [old]", api.deletes)
	}
	if len(api.purged) != 1 || api.purged[0] != "record-old" {
		t.Fatalf("recycle purge = %v, want [record-old]", api.purged)
	}
	if api.saves != 1 {
		t.Fatalf("saves = %d, want 1", api.saves)
	}
	if api.moves["top-0001"][0] != "/tv/Season 01" {
		t.Fatalf("moves = %v", api.moves)
	}
	if tree == nil || tree.Size() != 1 || tree.Root().Children[0].Data.Path != "/tv/Season 01/raw.mkv" {
		t.Fatalf("tree = %+v", tree)
	}
	if len(runner.Replacements) != 1 || runner.Replacements[0] != "raw.mkv" {
		t.Fatalf("replacements = %v", runner.Replacements)
	}
}
