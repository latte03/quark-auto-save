package quark

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// API is the slice of the Quark client the save pipeline needs.
type API interface {
	GetStoken(pwdID, passcode string) (Stoken, error)
	GetDetail(pwdID, stoken, pdirFID string, fetchShare, fetchFullPath int) (Detail, error)
	GetFids(paths []string) ([]PathFID, error)
	Mkdir(dirPath string) (string, error)
	SaveFile(fidList, fidTokenList []string, toPdirFID, pwdID, stoken string) (string, error)
	QueryTask(taskID string) ([]string, error)
	LsDir(pdirFID string) ([]ShareFile, error)
	MoveFiles(fids []string, toPdirFID string) error
	Rename(fid, fileName string) error
	Delete(fids []string) (string, error)
	RecycleList() ([]RecycleItem, error)
	RecycleRemove(recordIDs []string) error
}

type NodeData struct {
	IsDir       bool
	Size        int64
	FileName    string
	FileNameRe  string
	FID         string
	Path        string
	ObjCategory string
	Planned     bool
	// Consumed marks an entry a plugin already turned into other files, such
	// as an archive that was unpacked and then cleaned up: its FID no longer
	// exists in the drive, so nothing may try to download it.
	Consumed bool
}

type TreeNode struct {
	ID       string
	Name     string
	Data     NodeData
	Children []*TreeNode
}

type Tree struct {
	root *TreeNode
}

func NewTree() *Tree { return &Tree{root: &TreeNode{}} }

func (t *Tree) Root() *TreeNode { return t.root }

func (t *Tree) SetRoot(node *TreeNode) { t.root = node }

func (t *Tree) Size() int {
	var walk func(*TreeNode) int
	walk = func(node *TreeNode) int {
		n := len(node.Children)
		for _, child := range node.Children {
			n += walk(child)
		}
		return n
	}
	return walk(t.root)
}

func (t *Tree) Add(parent *TreeNode, name, id string, data NodeData) *TreeNode {
	node := &TreeNode{ID: id, Name: name, Data: data}
	parent.Children = append(parent.Children, node)
	return node
}

func (t *Tree) Print(w io.Writer) {
	fmt.Fprintln(w, t.root.Name)
	printChildren(w, t.root, "")
}

// Walk visits the root first, then children depth-first.
func (t *Tree) Walk(fn func(node *TreeNode, isRoot bool)) {
	var walk func(*TreeNode, bool)
	walk = func(node *TreeNode, isRoot bool) {
		fn(node, isRoot)
		for _, child := range node.Children {
			walk(child, false)
		}
	}
	walk(t.root, true)
}

func (t *Tree) AllNodes() []*TreeNode {
	var nodes []*TreeNode
	t.Walk(func(node *TreeNode, isRoot bool) {
		nodes = append(nodes, node)
	})
	return nodes
}

func printChildren(w io.Writer, node *TreeNode, prefix string) {
	for i, child := range node.Children {
		last := i == len(node.Children)-1
		branch := "├── "
		next := prefix + "│   "
		if last {
			branch = "└── "
			next = prefix + "    "
		}
		fmt.Fprintln(w, prefix+branch+child.Name)
		printChildren(w, child, next)
	}
}

type Runner struct {
	api         API
	rules       []Rule
	DryRun      bool
	CreateDirs  bool
	Out         io.Writer
	Now         func() time.Time
	SaveBatch   int
	savepathFID map[string]string
	// Notices are structured task outcomes. The console routes them into
	// immediate incidents or the success digest; one-shot CLI mode can still
	// render them as a single message through NotificationMessages.
	Notices []Notice
	// episodes is the task's current selector (empty = no filter), and the two
	// counters feed the single "按 episodes 过滤" line per task.
	episodes       EpisodeFilter
	episodeKept    int
	episodeDropped int
	// Replacements lists the destination files this task deleted (or, in a
	// drill, would delete) because of Resave, in pipeline order. The upgrade
	// endpoint reports them so a dry-run caller sees which episodes get
	// replaced.
	Replacements []string
	// droppedTopDirs 是分享顶层那些没匹配上 pattern 的子目录。任务 0 文件时
	// 用它提示"文件在子目录里"，省得用户以为分享是空的。
	droppedTopDirs []SharePath
	// matchedLeaves 是本任务在分享顶层匹配到的文件条目数（不含目录），用来
	// 区分"顶层只有子目录"和"文件都转存过了所以没有新增"。
	matchedLeaves int
	// subdirFiles caches this run's listings of the sub-directories named by
	// "subdir/name" targets, so the existence check and a resave see the same
	// entries before doRename moves the newly saved file into them.
	subdirFiles map[string][]ShareFile
}

const (
	NoticeSaveSuccess = "save_success"
	NoticeSaveFailed  = "save_failed"
	NoticeSaveSkipped = "save_skipped"
)

// Notice describes one outcome without relying on its human-readable wording.
type Notice struct {
	Kind     string
	TaskName string
	Reason   string
	Content  string
	Count    int
	Items    []string
}

func NewRunner(api API, rules []Rule) *Runner {
	return &Runner{
		api:         api,
		rules:       rules,
		DryRun:      true,
		Out:         os.Stdout,
		Now:         time.Now,
		SaveBatch:   100,
		savepathFID: map[string]string{"/": "0"},
		subdirFiles: map[string][]ShareFile{},
	}
}

// SavepathFID exposes the destination cache to plugins; callers may mutate it.
func (r *Runner) SavepathFID() map[string]string { return r.savepathFID }

func (r *Runner) logf(format string, args ...any) {
	fmt.Fprintf(r.Out, format+"\n", args...)
}

func (r *Runner) recordNotice(notice Notice) {
	r.Notices = append(r.Notices, notice)
	if notice.Content != "" {
		fmt.Fprintln(r.Out, "📢", notice.Content)
	}
}

// NotificationMessages renders notices for the one-shot CLI, which has no
// persistent digest window and sends one aggregate message per invocation.
func (r *Runner) NotificationMessages() []string {
	out := make([]string, 0, len(r.Notices))
	for _, notice := range r.Notices {
		if strings.TrimSpace(notice.Content) != "" {
			out = append(out, notice.Content)
		}
	}
	return out
}

// UpdateSavepathFID resolves (and, unless in dry-run, creates) every
// destination directory once so tasks do not repeat the lookups.
func (r *Runner) UpdateSavepathFID(tasks []*Task) error {
	now := r.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var paths []string
	seen := map[string]bool{}
	for _, task := range tasks {
		// One-shot tasks are run by hand, so a leftover end date must not
		// keep their destination directory from being created.
		if task.EndDate != "" && !task.IsOnce() {
			end, err := time.ParseInLocation("2006-01-02", task.EndDate, now.Location())
			if err != nil || today.After(end) {
				continue
			}
		}
		path := normalizePath(task.SavePath)
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	fids, err := r.api.GetFids(paths)
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for _, item := range fids {
		r.savepathFID[item.FilePath] = item.FID
		existing[item.FilePath] = true
	}
	for _, path := range paths {
		if path == "/" || existing[path] {
			continue
		}
		if !r.CreateDirs {
			r.logf("（演练）将创建目录 %s", path)
			continue
		}
		fid, err := r.api.Mkdir(path)
		if err != nil {
			r.logf("创建文件夹：%s 失败, %v", path, err)
			continue
		}
		r.savepathFID[path] = fid
		r.logf("创建文件夹：%s", path)
	}
	return nil
}

// DoSaveTask mirrors Quark.do_save_task: validate the share, diff the
// destination, transfer missing files and rename them.
func (r *Runner) DoSaveTask(task *Task) (*Tree, error) {
	r.episodes, r.episodeKept, r.episodeDropped = EpisodeFilter{}, 0, 0
	r.Replacements = nil
	r.droppedTopDirs = nil
	r.matchedLeaves = 0
	r.subdirFiles = map[string][]ShareFile{}
	if task.ShareURLBan != "" {
		r.logf("《%s》：%s", task.TaskName, task.ShareURLBan)
		r.recordNotice(Notice{
			Kind: NoticeSaveSkipped, TaskName: task.TaskName, Reason: task.ShareURLBan,
		})
		return nil, nil
	}
	if filter, err := task.EpisodesOf(); err != nil {
		// A hand-edited config can carry a bad value; the save API rejects it,
		// but a scheduled run must still do something sensible. Transferring
		// everything (and saying so) beats silently dropping the task.
		r.logf("⚠ episodes 解析失败，本次不做集号过滤：%v", err)
	} else {
		r.episodes = filter
	}
	ref, err := ExtractShareURL(task.ShareURL)
	if err != nil {
		return nil, err
	}
	stoken, err := r.api.GetStoken(ref.PwdID, ref.Passcode)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == 500 {
			r.logf("跳过任务：网络异常 %s", apiErr.Message)
			r.recordNotice(Notice{
				Kind: NoticeSaveSkipped, TaskName: task.TaskName,
				Reason: "网络异常：" + apiErr.Message,
			})
			return nil, nil
		}
		message := errorMessage(err)
		display := fmt.Sprintf("❌《%s》：%s", task.TaskName, message)
		r.recordNotice(Notice{
			Kind: NoticeSaveFailed, TaskName: task.TaskName,
			Reason: message, Content: display,
		})
		task.ShareURLBan = message
		return nil, nil
	}
	tree, err := r.dirCheckAndSave(task, ref.PwdID, stoken.Stoken, ref.PdirFID, "")
	if err != nil {
		return nil, err
	}
	if !r.episodes.Empty() {
		r.logf("按 episodes 过滤：保留 %d，剔除 %d", r.episodeKept, r.episodeDropped)
	}
	if tree.Size() > 0 {
		r.doRename(tree)
		r.logf("")
		var buf strings.Builder
		tree.Print(&buf)
		items := make([]string, 0)
		tree.Walk(func(node *TreeNode, isRoot bool) {
			if !isRoot && len(items) < 20 {
				items = append(items, node.Name)
			}
		})
		r.recordNotice(Notice{
			Kind: NoticeSaveSuccess, TaskName: task.TaskName,
			Count: tree.Size(), Items: items,
			Content: fmt.Sprintf("✅《%s》添加追更：\n%s",
				task.TaskName, strings.TrimRight(buf.String(), "\n")),
		})
		return tree, nil
	}
	if hint := r.subdirHint(task); hint != "" {
		r.logf("%s", hint)
	}
	r.logf("任务结束：没有新的转存任务")
	return nil, nil
}

// subdirHint 在"顶层只有子目录、一个文件都没匹配到"时给一条可执行的提示。
//
// 分享把每一季/每一版放进子目录很常见（`第 1 季 - xxx/`），而 pattern 只匹配
// 文件名，于是整条任务静默 0 文件。这里把子目录名和 fid 直接写进日志：分享链接
// 带上 `#/list/share/<fid>-<名字>`、或把任务 startfid 指过去就能转存。
//
// 已经配了 update_subdir 的任务另说：那说明用户本来就想按子目录追更，0 文件的
// 原因多半是那条正则没匹配上，提示改成检查正则。
func (r *Runner) subdirHint(task *Task) string {
	if len(r.droppedTopDirs) == 0 || r.matchedLeaves > 0 {
		return ""
	}
	names := make([]string, 0, 3)
	for _, dir := range r.droppedTopDirs {
		if len(names) == 3 {
			break
		}
		names = append(names, dir.Name)
	}
	more := ""
	if len(r.droppedTopDirs) > len(names) {
		more = fmt.Sprintf(" 等 %d 个", len(r.droppedTopDirs))
	}
	listed := strings.Join(names, "、") + more
	if strings.TrimSpace(task.UpdateSubdir) != "" {
		return fmt.Sprintf(
			"提示：分享顶层的子目录（%s）没有被 update_subdir=%q 匹配上，本次 0 个文件可转存；"+
				"检查这条正则，或改用分享链接带子目录（%s）",
			listed, task.UpdateSubdir, shareSubdirURL(task, r.droppedTopDirs[0]))
	}
	first := r.droppedTopDirs[0]
	return fmt.Sprintf(
		"提示：分享顶层只有子目录（%s），本次 0 个文件可转存；文件在子目录里，"+
			"请把分享链接带上子目录（%s）或把任务 startfid 指到 %s，再跑一次",
		listed, shareSubdirURL(task, first), first.FID)
}

// shareSubdirURL 把任务自己的分享 id 和子目录 fid/名字拼成一条可直接粘贴的
// 链接：`https://pan.quark.cn/s/<id>#/list/share/<fid>-<名字>`。
//
// 分享 id 从任务现有的 shareurl 里取（DoSaveTask 进来时已经解析过一次，这里
// 再解析一遍是为了不把中间状态挂在 Runner 上）；万一解析不出来（理论上不会，
// 前面早报错了）就退回占位符，至少还能看懂该填什么。
func shareSubdirURL(task *Task, dir SharePath) string {
	prefix := "https://pan.quark.cn/s/<id>"
	if ref, err := ExtractShareURL(task.ShareURL); err == nil && ref.PwdID != "" {
		prefix = "https://pan.quark.cn/s/" + ref.PwdID
	}
	return fmt.Sprintf("%s#/list/share/%s-%s", prefix, dir.FID, dir.Name)
}

func (r *Runner) dirCheckAndSave(task *Task, pwdID, stoken, pdirFID, subdirPath string) (*Tree, error) {
	tree := NewTree()
	detail, err := r.api.GetDetail(pwdID, stoken, pdirFID, 0, 0)
	if err != nil {
		return nil, err
	}
	shareFiles := detail.List
	if len(shareFiles) == 0 {
		if subdirPath == "" {
			task.ShareURLBan = "分享为空，文件已被分享者删除"
			r.recordNotice(Notice{
				Kind: NoticeSaveFailed, TaskName: task.TaskName,
				Reason:  task.ShareURLBan,
				Content: fmt.Sprintf("❌《%s》：%s", task.TaskName, task.ShareURLBan),
			})
		}
		return tree, nil
	}
	if len(shareFiles) == 1 && shareFiles[0].Dir && subdirPath == "" {
		r.logf("🧠 该分享是一个文件夹，读取文件夹内列表")
		nested, err := r.api.GetDetail(pwdID, stoken, shareFiles[0].FID, 0, 0)
		if err != nil {
			return nil, err
		}
		shareFiles = nested.List
	}

	savepath := normalizePath(task.SavePath + subdirPath)
	toPdirFID, known := r.savepathFID[savepath]
	if !known {
		fids, err := r.api.GetFids([]string{savepath})
		if err != nil {
			return nil, err
		}
		if len(fids) == 0 {
			if !r.DryRun {
				r.logf("❌ 目录 %s fid获取失败，跳过转存", savepath)
				return tree, nil
			}
			r.logf("（演练）目录 %s 不存在，按空目录计算", savepath)
		} else {
			toPdirFID = fids[0].FID
			r.savepathFID[savepath] = toPdirFID
		}
	}
	var dirFiles []ShareFile
	if toPdirFID != "" {
		dirFiles, err = r.api.LsDir(toPdirFID)
		if err != nil {
			return nil, err
		}
	}
	dirNames := make([]string, len(dirFiles))
	for i, file := range dirFiles {
		dirNames[i] = file.FileName
	}
	dirIndex := NewNameIndex(dirNames)
	// Numbering checks may revisit the same destination subdirectory for many
	// files in this listing; keep its name index with the cached entries.
	subdirIndexes := map[string]*NameIndex{}

	tree.SetRoot(&TreeNode{ID: pdirFID, Name: savepath, Data: NodeData{IsDir: true}})
	root := tree.Root()

	magic := NewMagic(r.rules)
	magic.SetTaskName(task.TaskName)
	magic.SetClock(r.Now)
	pattern, replace := magic.ResolveTask(task.MagicID, task.Pattern, task.Replace)

	var needSave []*ShareFile
	// replaceExisting drops one destination entry when resave is on, and keeps the
	// locally cached listing in sync so the next Exists call no longer sees it.
	replaceExisting := func(existing string) (string, error) {
		removed, err := r.resaveFile(dirFiles, existing)
		if err != nil {
			return "", err
		}
		dirFiles, dirNames = dropDirEntry(dirFiles, dirNames, removed)
		dirIndex = NewNameIndex(dirNames)
		return "", nil
	}
	for _, item := range shareFiles {
		shareFile := item
		searchPattern := pattern
		if shareFile.Dir && task.UpdateSubdir != "" {
			searchPattern = task.UpdateSubdir
		}
		matched, err := magic.Match(searchPattern, shareFile.FileName)
		if err != nil {
			return nil, fmt.Errorf("pattern %q: %w", searchPattern, err)
		}
		if !matched && shareFile.Dir && subdirPath == "" {
			// 顶层没匹配上的目录：转存时会整棵跳过，记下来给"0 文件"提示用。
			r.droppedTopDirs = append(r.droppedTopDirs, SharePath{FID: shareFile.FID, Name: shareFile.FileName})
		}
		if matched && !shareFile.Dir {
			r.matchedLeaves++
		}
		if matched {
			existing := magic.ExistsIndex(dirIndex, shareFile.FileName, task.IgnoreExtension && !shareFile.Dir)
			if existing != "" && task.Resave && !shareFile.Dir {
				// The original name is already there: replace it, then plan the
				// leaf as if the destination were empty.
				if existing, err = replaceExisting(existing); err != nil {
					return nil, err
				}
			}
			if existing == "" {
				if shareFile.Dir || subdirPath != "" {
					shareFile.FileNameRe = shareFile.FileName
					needSave = append(needSave, &shareFile)
				} else {
					nameRe, err := magic.Sub(pattern, replace, shareFile.FileName)
					if err != nil {
						return nil, err
					}
					// The final name is what the destination actually holds, and
					// it is the check that blocks an upgrade of an episode that
					// is already there under its renamed form.
					kept := magic.ExistsIndex(dirIndex, nameRe, task.IgnoreExtension)
					subFull := ""
					if kept == "" && !reIPlus.MatchString(nameRe) {
						if subdir, base, ok := SplitRenamedName(nameRe); ok && subdir != "" {
							// The file moves into a sub-directory after the
							// transfer, so that is where the final name lives.
							// Without this check every run would transfer the
							// file again and then skip the move as a conflict.
							subFull = normalizePath(savepath + "/" + subdir)
							entries, err := r.listedSubdir(subFull)
							if err != nil {
								return nil, err
							}
							names := make([]string, len(entries))
							for i, entry := range entries {
								names[i] = entry.FileName
							}
							subIndex := subdirIndexes[subFull]
							if subIndex == nil {
								subIndex = NewNameIndex(names)
								subdirIndexes[subFull] = subIndex
							}
							kept = magic.ExistsIndex(subIndex, base, task.IgnoreExtension)
							if kept != "" && task.Resave && !shareFile.Dir {
								removed, err := r.resaveFile(entries, kept)
								if err != nil {
									return nil, err
								}
								entries, names = dropDirEntry(entries, names, removed)
								r.subdirFiles[subFull] = entries
								subdirIndexes[subFull] = NewNameIndex(names)
								kept = ""
							}
							if kept != "" {
								r.logf("跳过：目标已存在 %s/%s", subFull, kept)
							}
						}
					}
					if kept != "" && task.Resave && !shareFile.Dir {
						if kept, err = replaceExisting(kept); err != nil {
							return nil, err
						}
					}
					if kept == "" {
						shareFile.FileNameRe = nameRe
						needSave = append(needSave, &shareFile)
					}
				}
			} else if shareFile.Dir && task.UpdateSubdir != "" {
				if yes, err := magic.Match(task.UpdateSubdir, shareFile.FileName); err != nil {
					return nil, err
				} else if yes {
					if task.UpdateSubdirResaveMode {
						r.logf("重存子目录：%s/%s", savepath, shareFile.FileName)
						if err := r.resaveSubdir(dirFiles, existing); err != nil {
							return nil, err
						}
						shareFile.FileNameRe = shareFile.FileName
						needSave = append(needSave, &shareFile)
					} else {
						r.logf("检查子目录：%s/%s", savepath, shareFile.FileName)
						subTree, err := r.dirCheckAndSave(task, pwdID, stoken, shareFile.FID, subdirPath+"/"+shareFile.FileName)
						if err != nil {
							return nil, err
						}
						if subTree.Size() > 0 {
							tree.Add(root, "📁"+shareFile.FileName, shareFile.FID, NodeData{IsDir: true})
							last := root.Children[len(root.Children)-1]
							last.Children = append(last.Children, subTree.root.Children...)
						}
					}
				}
			}
		}
		if task.StartFID != "" && shareFile.FID == task.StartFID {
			break
		}
	}

	if reIPlus.MatchString(replace) {
		// {I}/{I+} continues from the numbers already in the destination.
		// For a "subdir/name" target those numbers live in the sub-directory,
		// so its entries are offered under the same prefixed name the rule
		// produces; otherwise every run would start numbering at 1 again.
		numbered := append([]ShareFile{}, dirFiles...)
		seenSubdirs := map[string]bool{}
		for _, f := range needSave {
			subdir, _, ok := SplitRenamedName(f.FileNameRe)
			if !ok || subdir == "" {
				continue
			}
			full := normalizePath(savepath + "/" + subdir)
			if seenSubdirs[full] {
				continue
			}
			seenSubdirs[full] = true
			entries, err := r.listedSubdir(full)
			if err != nil {
				return nil, err
			}
			for _, entry := range entries {
				if entry.Dir {
					continue
				}
				entry.FileName = subdir + "/" + entry.FileName
				numbered = append(numbered, entry)
			}
		}
		if err := magic.SetDirFileList(numbered, replace); err != nil {
			return nil, err
		}
		magic.SortFileList(needSave)
	}

	needSave = r.filterEpisodes(needSave)

	if err := r.saveBatch(task, needSave, toPdirFID, pwdID, stoken, savepath, root); err != nil {
		return nil, err
	}
	return tree, nil
}

// filterEpisodes drops the leaves the task's episodes selector does not cover.
// The judgment runs on the final name: the pattern has already renamed it, and
// "Show.S01E11.mkv" and "剧名.第11集.mkv" only agree after that rename.
//
// Directories are never dropped: a directory is transferred as one fid, so its
// contents cannot be judged per episode. A file whose name carries no episode
// number is not proven to be in range and is dropped with the others.
func (r *Runner) filterEpisodes(files []*ShareFile) []*ShareFile {
	if r.episodes.Empty() {
		return files
	}
	kept := make([]*ShareFile, 0, len(files))
	for _, file := range files {
		if file.Dir {
			kept = append(kept, file)
			continue
		}
		name := file.FileNameRe
		if name == "" {
			name = file.FileName
		}
		episode, ok := ParseEpisode(name)
		if ok && r.episodes.Contains(episode) {
			r.episodeKept++
			kept = append(kept, file)
			continue
		}
		r.episodeDropped++
	}
	return kept
}

func (r *Runner) resaveSubdir(dirFiles []ShareFile, existingName string) error {
	var subdir *ShareFile
	for i := range dirFiles {
		if dirFiles[i].FileName == existingName {
			subdir = &dirFiles[i]
			break
		}
	}
	if subdir == nil {
		return fmt.Errorf("找不到子目录 %q 的 fid", existingName)
	}
	if r.DryRun {
		r.logf("（演练）将删除并重存 %s", existingName)
		return nil
	}
	taskID, err := r.api.Delete([]string{subdir.FID})
	if err != nil {
		return fmt.Errorf("删除子目录失败: %w", err)
	}
	if _, err := r.api.QueryTask(taskID); err != nil {
		return fmt.Errorf("等待删除完成失败: %w", err)
	}
	recycle, err := r.api.RecycleList()
	if err != nil {
		return fmt.Errorf("读取回收站失败: %w", err)
	}
	var records []string
	for _, item := range recycle {
		if item.FID == subdir.FID {
			records = append(records, item.RecordID)
		}
	}
	if len(records) > 0 {
		if err := r.api.RecycleRemove(records); err != nil {
			return fmt.Errorf("清理回收站失败: %w", err)
		}
	}
	return nil
}

// resaveFile deletes an existing destination file so the leaf can be saved
// again, then reports the removed name so the caller can drop it from its cached
// listing. It mirrors resaveSubdir: wait for the delete to finish, purge the
// recycle record (a deleted file still occupies quota, and the re-save needs the
// room), and fail the task on any error instead of transferring half of it.
func (r *Runner) resaveFile(dirFiles []ShareFile, existingName string) (string, error) {
	var entry *ShareFile
	for i := range dirFiles {
		if dirFiles[i].FileName == existingName {
			entry = &dirFiles[i]
			break
		}
	}
	if entry == nil || entry.FID == "" {
		return "", fmt.Errorf("目标目录里找不到 %q 的 fid，无法重存", existingName)
	}
	r.Replacements = append(r.Replacements, existingName)
	if r.DryRun {
		r.logf("（演练）将删除并重存 %s", existingName)
		return existingName, nil
	}
	taskID, err := r.api.Delete([]string{entry.FID})
	if err != nil {
		return "", fmt.Errorf("删除已存在的文件 %q 失败: %w", existingName, err)
	}
	if _, err := r.api.QueryTask(taskID); err != nil {
		return "", fmt.Errorf("等待删除 %q 完成失败: %w", existingName, err)
	}
	r.logf("重存：删除 %s（旧 %s）", existingName, entry.FID)
	recycle, err := r.api.RecycleList()
	if err != nil {
		return "", fmt.Errorf("读取回收站失败: %w", err)
	}
	var records []string
	for _, item := range recycle {
		if item.FID == entry.FID {
			records = append(records, item.RecordID)
		}
	}
	if len(records) > 0 {
		if err := r.api.RecycleRemove(records); err != nil {
			return "", fmt.Errorf("清理回收站失败: %w", err)
		}
	}
	return existingName, nil
}

// dropDirEntry removes one name from the cached destination listing, so a file
// this run just deleted no longer shadows the re-save that follows.
func dropDirEntry(dirFiles []ShareFile, dirNames []string, name string) ([]ShareFile, []string) {
	files := make([]ShareFile, 0, len(dirFiles))
	for _, file := range dirFiles {
		if file.FileName == name {
			continue
		}
		files = append(files, file)
	}
	names := make([]string, 0, len(dirNames))
	for _, entry := range dirNames {
		if entry == name {
			continue
		}
		names = append(names, entry)
	}
	return files, names
}

func (r *Runner) saveBatch(task *Task, needSave []*ShareFile, toPdirFID, pwdID, stoken, savepath string, root *TreeNode) error {
	if len(needSave) == 0 {
		return nil
	}
	batchSize := r.SaveBatch
	if batchSize <= 0 {
		batchSize = 100
	}
	var topFIDs []string
	var errMsg string
	remaining := needSave
	for len(remaining) > 0 {
		errMsg = ""
		n := min(batchSize, len(remaining))
		batch := remaining[:n]
		remaining = remaining[n:]
		if r.DryRun {
			r.logf("（演练）将转存 %d 项到 %s", len(batch), savepath)
			continue
		}
		fids := make([]string, len(batch))
		tokens := make([]string, len(batch))
		for i, item := range batch {
			fids[i] = item.FID
			tokens[i] = item.ShareFIDToken
		}
		taskID, err := r.api.SaveFile(fids, tokens, toPdirFID, pwdID, stoken)
		if err != nil {
			errMsg = errorMessage(err)
		} else if got, err := r.api.QueryTask(taskID); err != nil {
			errMsg = errorMessage(err)
		} else {
			topFIDs = append(topFIDs, got...)
		}
		if errMsg != "" {
			display := fmt.Sprintf("❌《%s》转存失败：%s", task.TaskName, errMsg)
			r.recordNotice(Notice{
				Kind: NoticeSaveFailed, TaskName: task.TaskName,
				Reason: "转存失败：" + errMsg, Content: display,
			})
		}
	}
	if !r.DryRun && len(needSave) != len(topFIDs) {
		// The task result does not always report one fid per saved item.
		// Matching names in the destination keeps the tree (rename, stats and
		// local download) usable instead of dropping the whole batch.
		r.logf("转存结果数量不符：计划 %d，返回 %d，改为按目标目录匹配", len(needSave), len(topFIDs))
		topFIDs = r.matchSavedFIDs(toPdirFID, needSave)
	}
	for index, item := range needSave {
		data := NodeData{
			Size:        item.Size,
			FileName:    item.FileName,
			FileNameRe:  item.FileNameRe,
			Path:        savepath + "/" + item.FileNameRe,
			IsDir:       item.Dir,
			ObjCategory: item.ObjCategory,
		}
		if r.DryRun {
			data.Planned = true
		} else if topFIDs[index] == "" {
			r.logf("⚠ 目标目录中找不到 %q，跳过该项的改名与本地下载", item.FileName)
			continue
		} else {
			data.FID = topFIDs[index]
		}
		r.addNode(root, iconFor(item)+item.FileNameRe, item.FID, data)
	}
	return nil
}

// matchSavedFIDs maps each saved item to the fid of the same-named entry in
// the destination directory. Items without a match keep an empty fid.
func (r *Runner) matchSavedFIDs(toPdirFID string, needSave []*ShareFile) []string {
	fids := make([]string, len(needSave))
	entries, err := r.api.LsDir(toPdirFID)
	if err != nil {
		r.logf("✗ 读取目标目录失败，无法补全转存结果：%v", err)
		return fids
	}
	byName := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.FileName != "" && entry.FID != "" {
			byName[entry.FileName] = entry.FID
		}
	}
	matched := 0
	for index, item := range needSave {
		if fid, ok := byName[item.FileName]; ok {
			fids[index] = fid
			matched++
		}
	}
	r.logf("按目标目录匹配到 %d/%d 个转存结果", matched, len(needSave))
	return fids
}

func (r *Runner) addNode(parent *TreeNode, name, id string, data NodeData) {
	parent.Children = append(parent.Children, &TreeNode{ID: id, Name: name, Data: data})
}

func (r *Runner) doRename(tree *Tree) {
	placed := map[string]bool{}
	type targetState struct {
		// occupied counts names currently in the target directory. Counting
		// instead of a bool keeps a pre-existing copy with the same name as a
		// moved file intact when that moved file is renamed.
		occupied map[string]int
	}
	targets := map[string]*targetState{}
	for _, child := range tree.root.Children {
		file := child.Data
		if file.IsDir {
			continue
		}
		if file.FileNameRe == "" || file.FileNameRe == file.FileName {
			continue
		}
		// The tree root carries the save path in its name; Data.Path is only
		// set on the file nodes below it.
		savepath := tree.root.Name
		// keep makes the node describe where the file really is and what it
		// is called after a step that skipped or stopped the rename.
		keep := func(rel string) {
			child.Data.Path = strings.TrimSuffix(savepath, "/") + "/" + rel
			child.Data.FileNameRe = rel
			child.Name = iconFor(&ShareFile{Dir: false, ObjCategory: file.ObjCategory}) + rel
		}
		// A new name with "/" places the file in a sub-directory of the save
		// path: "Season 01/E01.mkv" lands in <savepath>/Season 01/E01.mkv. The
		// rename API rejects "/" in a name, so the move is a separate step.
		subdir, name, ok := SplitRenamedName(file.FileNameRe)
		if !ok {
			r.logf("      ↑ 新名字 %q 无效（不能包含 .. 或反斜杠），跳过该项", file.FileNameRe)
			keep(file.FileName)
			continue
		}
		if subdir == "" {
			r.logf("重命名：%s → %s", file.FileName, name)
		} else {
			r.logf("移动并重命名：%s → %s/%s", file.FileName, subdir, name)
		}
		if r.DryRun {
			if subdir != "" {
				r.logf("（演练）将确保子目录存在：%s/%s", savepath, subdir)
			}
			continue
		}

		targetFID := ""
		var target *targetState
		if subdir != "" {
			if placed[subdir+"/"+name] {
				r.logf("      ↑ 本次运行已放入 %s/%s，跳过该项", subdir, name)
				keep(file.FileName)
				continue
			}
			targetFID = r.ensureSubdir(savepath, subdir)
			if targetFID == "" {
				r.logf("      ↑ 子目录不可用，跳过该项")
				keep(file.FileName)
				continue
			}
			// Each target is listed once for this rename pass. Do not reuse the
			// planning-time r.subdirFiles snapshot here: SaveFile runs between
			// planning and rename and can leave a same-named file in the target
			// (pinned by TestRenameWithSlashSkipsWhenTargetExists).
			full := normalizePath(savepath + "/" + subdir)
			target = targets[full]
			if target == nil {
				entries, err := r.api.LsDir(targetFID)
				if err != nil {
					// Do not memoize a failed listing: the next file gets the
					// same retry chance the per-file implementation had.
					r.logf("      ↑ 读取子目录失败，跳过该项：%v", err)
					keep(file.FileName)
					continue
				}
				target = &targetState{occupied: map[string]int{}}
				for _, entry := range entries {
					target.occupied[entry.FileName]++
				}
				targets[full] = target
			}
			if target.occupied[name] > 0 {
				r.logf("      ↑ 子目录已有同名文件 %q，跳过（保留原文件，不覆盖）", name)
				keep(file.FileName)
				continue
			}
			if err := r.api.MoveFiles([]string{file.FID}, targetFID); err != nil {
				r.logf("      ↑ 移动失败，跳过改名：%v", err)
				keep(file.FileName)
				continue
			}
			// The moved file now sits in the target under its old name until
			// Rename either succeeds or leaves it there.
			target.occupied[file.FileName]++
		}
		if err := r.api.Rename(file.FID, name); err != nil {
			r.logf("      ↑ 失败，%v", err)
			if subdir != "" {
				// The move went through; the file keeps its old name inside
				// the sub-directory.
				keep(subdir + "/" + file.FileName)
			} else {
				keep(file.FileName)
			}
		} else if subdir != "" {
			target.occupied[file.FileName]--
			if target.occupied[file.FileName] <= 0 {
				delete(target.occupied, file.FileName)
			}
			target.occupied[name]++
			keep(subdir + "/" + name)
			placed[subdir+"/"+name] = true
		}
	}
}

// SplitRenamedName splits a new name that names a sub-directory:
// "Season 01/E01.mkv" -> ("Season 01", "E01.mkv"); "E01.mkv" -> ("", "E01.mkv").
// Empty segments and "." are dropped. A ".." segment would escape the task's
// save path and a backslash is not a usable cloud path separator, so either
// makes the name unusable through ok=false.
func SplitRenamedName(name string) (subdir, base string, ok bool) {
	if strings.Contains(name, "\\") {
		return "", "", false
	}
	var segs []string
	for _, seg := range strings.Split(name, "/") {
		switch seg {
		case "":
		case ".":
		case "..":
			return "", "", false
		default:
			segs = append(segs, seg)
		}
	}
	if len(segs) == 0 {
		return "", "", false
	}
	return strings.Join(segs[:len(segs)-1], "/"), segs[len(segs)-1], true
}

// findEntry returns the name of the entry called name, or "".
func findEntry(entries []ShareFile, name string) string {
	for _, entry := range entries {
		if entry.FileName == name {
			return entry.FileName
		}
	}
	return ""
}

// ensureSubdir resolves dir under base segment by segment, creating the
// segments that do not exist yet, and returns its fid. It returns "" when a
// lookup or creation fails; every created directory is remembered in the
// save-path cache so later files in the same run reuse it.
func (r *Runner) ensureSubdir(base, dir string) string {
	current := normalizePath(base)
	fid := r.savepathFID[current]
	if fid == "" {
		known, err := r.api.GetFids([]string{current})
		if err != nil || len(known) == 0 {
			return ""
		}
		fid = known[0].FID
		r.savepathFID[current] = fid
	}
	for _, seg := range strings.Split(dir, "/") {
		current = strings.TrimSuffix(current, "/") + "/" + seg
		if fid = r.savepathFID[current]; fid != "" {
			continue
		}
		known, err := r.api.GetFids([]string{current})
		if err != nil {
			return ""
		}
		if len(known) > 0 && known[0].FID != "" {
			fid = known[0].FID
		} else if fid, err = r.api.Mkdir(current); err != nil {
			r.logf("      ↑ 创建子目录失败 %s：%v", current, err)
			return ""
		} else {
			r.logf("创建子目录：%s", current)
		}
		r.savepathFID[current] = fid
	}
	return fid
}

// listedSubdir returns the entries of the cloud directory at fullPath,
// cached for this run. A directory that does not exist yet yields an empty
// listing rather than an error: doRename creates it once something has to
// be moved into it.
func (r *Runner) listedSubdir(fullPath string) ([]ShareFile, error) {
	if files, ok := r.subdirFiles[fullPath]; ok {
		return files, nil
	}
	if r.subdirFiles == nil {
		r.subdirFiles = map[string][]ShareFile{}
	}
	entries := []ShareFile{}
	known, err := r.api.GetFids([]string{fullPath})
	if err != nil {
		return nil, err
	}
	for _, item := range known {
		if item.FilePath == fullPath && item.FID != "" {
			entries, err = r.api.LsDir(item.FID)
			if err != nil {
				return nil, err
			}
			break
		}
	}
	r.subdirFiles[fullPath] = entries
	return entries, nil
}

func iconFor(file *ShareFile) string {
	if file.Dir {
		return "📁"
	}
	switch file.ObjCategory {
	case "video":
		return "🎞️"
	case "image":
		return "🖼️"
	case "audio":
		return "🎵"
	case "doc":
		return "📄"
	case "archive":
		return "📦"
	default:
		return ""
	}
}

func errorMessage(err error) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.Message != "" {
			return apiErr.Message
		}
		return apiErr.Error()
	}
	return err.Error()
}
