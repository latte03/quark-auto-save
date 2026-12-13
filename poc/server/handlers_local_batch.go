package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ---------- local batch file operations (P1-2, local side) ----------
//
// The cloud endpoint (/api/files/batch) acts on the drive; this one acts on the
// NAS filesystem the process owns. Because a local delete/rename is not
// undoable by re-downloading, the rules are stricter than on the cloud side:
//   - every path must live inside a configured local root (global download dir
//     or a task's own dir), pass the fnOS storage-space validator, and be on a
//     mounted storage space;
//   - the path is cleaned and then resolved through symlinks, and the resolved
//     path is checked again: ".." and a link that points outside are both
//     rejected;
//   - delete moves the file into <root>/.qas-trash/<unix-ts>/<relative path>
//     unless hard:true is set, and always needs confirm:true;
//   - copy streams the bytes (never the whole file in memory), keeps mtime, and
//     checks free space before writing.

const localBatchTrashDir = ".qas-trash"

type localBatchItem struct {
	Path string `json:"path"`
	// Name overrides the request-level name for rename, one target name per item.
	Name string `json:"name"`
}

type localBatchResult struct {
	Index       int    `json:"index"`
	Path        string `json:"path,omitempty"`
	OK          bool   `json:"ok"`
	Name        string `json:"name,omitempty"`
	Destination string `json:"destination,omitempty"`
	TrashedTo   string `json:"trashed_to,omitempty"`
	Error       string `json:"error,omitempty"`
}

// localBatchRoots lists the directories a local batch may touch: the global
// download directory plus every task's own directory. Roots that are themselves
// symlinks are resolved so their children match by real path.
func localBatchRoots(snapshot Snapshot) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		cleaned := filepath.Clean(dir)
		if !filepath.IsAbs(cleaned) {
			return
		}
		if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
			cleaned = resolved
		}
		if seen[cleaned] {
			return
		}
		seen[cleaned] = true
		roots = append(roots, cleaned)
	}
	add(snapshot.Download.Dir)
	for _, task := range snapshot.Tasks {
		if task == nil || task.LocalDownload == nil {
			continue
		}
		add(task.LocalDownload.Dir)
	}
	sort.Strings(roots)
	return roots
}

// localBatchTarget is a path that passed every authorisation check.
type localBatchTarget struct {
	Path string
	Root string
}

type localPathOptions struct {
	// allowRoot is set for destination directories: moving a file to the root of
	// an allowed directory is fine, operating on the root itself is not.
	allowRoot bool
	mustBeDir bool
}

// resolveLocalBatchPath is the security boundary of this endpoint. A rejection
// here means nothing on disk was touched.
func resolveLocalBatchPath(raw string, roots []string, options localPathOptions) (localBatchTarget, error) {
	trimmed := strings.TrimSpace(raw)
	switch {
	case trimmed == "":
		return localBatchTarget{}, errors.New("缺少 path")
	case strings.ContainsRune(trimmed, 0):
		return localBatchTarget{}, errors.New("路径包含非法字符")
	case !filepath.IsAbs(trimmed):
		return localBatchTarget{}, fmt.Errorf("请使用绝对路径：%s", trimmed)
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "/" {
		return localBatchTarget{}, errors.New("不能操作根目录")
	}
	// Only the parent chain is resolved through symlinks: the entry itself keeps
	// its identity, so deleting, moving or renaming a link acts on the link and
	// never on whatever it points at, while a link in the chain still cannot
	// carry the path out of the allowed roots.
	parent, err := filepath.EvalSymlinks(filepath.Dir(cleaned))
	if err != nil {
		if os.IsNotExist(err) {
			return localBatchTarget{}, fmt.Errorf("路径不存在：%s", filepath.Dir(cleaned))
		}
		return localBatchTarget{}, fmt.Errorf("解析路径失败：%v", err)
	}
	resolved := filepath.Join(parent, filepath.Base(cleaned))
	var root string
	if isLocalRoot(resolved, roots) {
		if !options.allowRoot {
			return localBatchTarget{}, errors.New("不能对整个本地目录根操作")
		}
		// The root itself is a valid destination even though its parent lies
		// outside the allowed roots.
		root = resolved
	} else if root = matchAuthorizedRoot(parent, roots); root == "" {
		return localBatchTarget{}, fmt.Errorf("路径不在允许的本地目录内：%s", cleaned)
	}
	if options.allowRoot {
		// A destination is followed all the way: writing through a link that
		// points outside would put the data outside the allowed roots.
		fully, err := filepath.EvalSymlinks(resolved)
		if err != nil {
			if os.IsNotExist(err) {
				return localBatchTarget{}, fmt.Errorf("路径不存在：%s", cleaned)
			}
			return localBatchTarget{}, fmt.Errorf("解析路径失败：%v", err)
		}
		if root = matchAuthorizedRoot(fully, roots); root == "" {
			return localBatchTarget{}, fmt.Errorf("路径指向允许目录之外：%s", cleaned)
		}
		resolved = fully
	}
	if isInsideLocalTrash(resolved, root) {
		return localBatchTarget{}, errors.New("不能操作回收目录中的内容")
	}
	if options.mustBeDir {
		info, err := os.Stat(resolved)
		if err != nil {
			return localBatchTarget{}, fmt.Errorf("读取目录失败：%v", err)
		}
		if !info.IsDir() {
			return localBatchTarget{}, fmt.Errorf("目标不是目录：%s", resolved)
		}
	} else if _, err := os.Lstat(resolved); err != nil {
		if os.IsNotExist(err) {
			return localBatchTarget{}, fmt.Errorf("路径不存在：%s", cleaned)
		}
		return localBatchTarget{}, fmt.Errorf("读取路径失败：%v", err)
	}
	return localBatchTarget{Path: resolved, Root: root}, nil
}

func isLocalRoot(path string, roots []string) bool {
	for _, root := range roots {
		if path == root {
			return true
		}
	}
	return false
}

func isInsideLocalTrash(path, root string) bool {
	trash := filepath.Join(root, localBatchTrashDir)
	return path == trash || strings.HasPrefix(path, trash+string(os.PathSeparator))
}

// localUniquePath returns path, or an unused "path.N" variant, so a batch that
// trashes two files with the same name never overwrites the first one.
func localUniquePath(path string) string {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return path
	}
	for index := 1; index < 1000; index++ {
		candidate := path + "." + strconv.Itoa(index)
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return path + "." + strconv.FormatInt(time.Now().UnixNano(), 10)
}

// moveLocalPath renames within one filesystem and falls back to copy+delete
// only for regular files across storage spaces: a half-copied directory with no
// rollback is worse than telling the caller to copy and delete explicitly.
func moveLocalPath(source, destination, targetRoot string, minFreeGB int64) error {
	err := os.Rename(source, destination)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return fmt.Errorf("移动失败：%v", err)
	}
	info, statErr := os.Lstat(source)
	if statErr != nil {
		return fmt.Errorf("读取源文件失败：%v", statErr)
	}
	if info.IsDir() {
		return errors.New("跨存储空间不支持移动目录，请先复制再删除")
	}
	if message := ensureFreeSpace(targetRoot, minFreeGB); message != "" {
		return errors.New(message)
	}
	if message := localCopySpaceProblem(uint64(info.Size()), freeBytes(filepath.Dir(destination))); message != "" {
		return errors.New(message)
	}
	if err := copyLocalFile(source, destination, info); err != nil {
		return err
	}
	if err := os.Remove(source); err != nil {
		return fmt.Errorf("源文件已复制但删除失败：%v", err)
	}
	return nil
}

func localCopySpaceProblem(need, free uint64) string {
	if need > free {
		return fmt.Sprintf("目标空间不足：需要 %s，剩余 %s", formatBytes(int64(need)), formatBytes(int64(free)))
	}
	return ""
}

// localPathSize sums the regular files inside path, so the free-space check
// knows the cost before the copy starts.
func localPathSize(path string) (uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, errors.New("不支持复制软链")
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return 0, errors.New("不支持复制该类型文件")
		}
		return uint64(info.Size()), nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, err
	}
	var total uint64
	for _, entry := range entries {
		size, err := localPathSize(filepath.Join(path, entry.Name()))
		if err != nil {
			return 0, err
		}
		total += size
	}
	return total, nil
}

// copyLocalFile streams one file. io.Copy uses a fixed buffer, so a 4K movie
// never lands in memory, and the source mtime is restored on the copy.
func copyLocalFile(source, destination string, info os.FileInfo) error {
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("打开源文件失败：%v", err)
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("创建目标文件失败：%v", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(destination)
		return fmt.Errorf("复制失败：%v", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("写入失败：%v", err)
	}
	if err := os.Chtimes(destination, time.Now(), info.ModTime()); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("保留修改时间失败：%v", err)
	}
	return nil
}

// copyLocalTree copies a file or a directory tree into a path that must not
// exist yet, and removes what it wrote if any step fails.
func copyLocalTree(source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return fmt.Errorf("读取源文件失败：%v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// Copying a link would replicate whatever it points at, including
		// something outside the allowed root.
		return errors.New("不支持复制软链")
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return errors.New("不支持复制该类型文件")
		}
		return copyLocalFile(source, destination, info)
	}
	if err := os.Mkdir(destination, info.Mode().Perm()); err != nil {
		return fmt.Errorf("创建目标目录失败：%v", err)
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		_ = os.RemoveAll(destination)
		return fmt.Errorf("读取源目录失败：%v", err)
	}
	for _, entry := range entries {
		if err := copyLocalTree(filepath.Join(source, entry.Name()), filepath.Join(destination, entry.Name())); err != nil {
			_ = os.RemoveAll(destination)
			return err
		}
	}
	// Directory mtime is set after the children, otherwise writing them changes
	// it again.
	_ = os.Chtimes(destination, time.Now(), info.ModTime())
	return nil
}

func (s *Server) handleLocalBatch(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Op        string           `json:"op"`
		Items     []localBatchItem `json:"items"`
		Name      string           `json:"name"`
		TargetDir string           `json:"target_dir"`
		Confirm   bool             `json:"confirm"`
		Hard      bool             `json:"hard"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	op := strings.ToLower(strings.TrimSpace(request.Op))
	switch op {
	case "delete", "rename", "move", "copy":
	default:
		writeError(w, http.StatusBadRequest, "不支持的操作：仅支持 delete/rename/move/copy")
		return
	}
	if len(request.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	if len(request.Items) > maxBatchItems {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("一次最多处理 %d 项", maxBatchItems))
		return
	}
	if op == "delete" && !request.Confirm {
		writeError(w, http.StatusBadRequest, "删除需要显式确认（默认移入回收目录，hard=true 才真正删除）")
		return
	}
	if (op == "move" || op == "copy") && strings.TrimSpace(request.TargetDir) == "" {
		writeError(w, http.StatusBadRequest, "move/copy 需要 target_dir")
		return
	}
	if !s.guardIdle(w) {
		return
	}

	snapshot := s.store.Snapshot()
	roots := localBatchRoots(snapshot)
	if len(roots) == 0 {
		writeError(w, http.StatusBadRequest, "未配置本地下载目录，无法执行本地批量操作")
		return
	}
	// One storage-space / mount verdict per root, reused by every item.
	rootProblems := map[string]string{}
	for _, root := range roots {
		if message := localRootValidator(root); message != "" {
			rootProblems[root] = message
			continue
		}
		if message := checkStorageMounted(root); message != "" {
			rootProblems[root] = message
		}
	}
	usable := 0
	for _, root := range roots {
		if _, bad := rootProblems[root]; !bad {
			usable++
		}
	}
	if usable == 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("本地目录不可用：%s（%s）", rootProblems[roots[0]], roots[0]))
		return
	}

	var targetDir localBatchTarget
	if op == "move" || op == "copy" {
		dir, err := resolveLocalBatchPath(request.TargetDir, roots, localPathOptions{allowRoot: true, mustBeDir: true})
		if err != nil {
			writeError(w, http.StatusBadRequest, "目标目录无效："+err.Error())
			return
		}
		if message, bad := rootProblems[dir.Root]; bad {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("目标目录不可用：%s（%s）", message, dir.Root))
			return
		}
		targetDir = dir
	}

	trashStamp := strconv.FormatInt(time.Now().Unix(), 10)
	shared := strings.TrimSpace(request.Name)
	results := make([]localBatchResult, len(request.Items))
	for index, item := range request.Items {
		result := localBatchResult{Index: index, Path: item.Path}
		source, err := resolveLocalBatchPath(item.Path, roots, localPathOptions{})
		if err != nil {
			result.Error = err.Error()
			results[index] = result
			continue
		}
		if message, bad := rootProblems[source.Root]; bad {
			result.Error = fmt.Sprintf("本地目录不可用：%s（%s）", message, source.Root)
			results[index] = result
			continue
		}
		switch op {
		case "delete":
			if request.Hard {
				if err := os.RemoveAll(source.Path); err != nil {
					result.Error = fmt.Sprintf("删除失败：%v", err)
					break
				}
				result.OK = true
				break
			}
			destination := localUniquePath(filepath.Join(source.Root, localBatchTrashDir, trashStamp, localBatchRelative(source)))
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				result.Error = fmt.Sprintf("创建回收目录失败：%v", err)
				break
			}
			if err := moveLocalPath(source.Path, destination, source.Root, snapshot.Download.MinFreeGB); err != nil {
				result.Error = err.Error()
				break
			}
			result.OK = true
			result.TrashedTo = destination
		case "rename":
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = shared
			}
			if message := validateRenameName(name); message != "" {
				result.Error = message
				break
			}
			destination := filepath.Join(filepath.Dir(source.Path), name)
			if destination == source.Path {
				result.OK = true
				result.Name = name
				break
			}
			if matchAuthorizedRoot(destination, []string{source.Root}) == "" {
				result.Error = "新名称会离开允许的本地目录"
				break
			}
			if isInsideLocalTrash(destination, source.Root) {
				result.Error = "不能把内容重命名为回收目录"
				break
			}
			if _, err := os.Lstat(destination); err == nil {
				result.Error = fmt.Sprintf("目标已存在：%s", destination)
				break
			}
			if err := os.Rename(source.Path, destination); err != nil {
				result.Error = fmt.Sprintf("重命名失败：%v", err)
				break
			}
			result.OK = true
			result.Name = name
		case "move", "copy":
			destination := filepath.Join(targetDir.Path, filepath.Base(source.Path))
			if destination == source.Path {
				result.Error = "源和目标相同"
				break
			}
			if message, bad := rootProblems[targetDir.Root]; bad {
				result.Error = fmt.Sprintf("目标目录不可用：%s（%s）", message, targetDir.Root)
				break
			}
			if isInsideLocalTrash(destination, targetDir.Root) {
				result.Error = "不能把内容移动或复制到回收目录"
				break
			}
			if info, err := os.Lstat(source.Path); err == nil && info.IsDir() && strings.HasPrefix(destination, source.Path+string(os.PathSeparator)) {
				result.Error = "不能把目录移动或复制到它自己的内部"
				break
			}
			if _, err := os.Lstat(destination); err == nil {
				result.Error = fmt.Sprintf("目标已存在：%s", destination)
				break
			}
			if op == "move" {
				if err := moveLocalPath(source.Path, destination, targetDir.Root, snapshot.Download.MinFreeGB); err != nil {
					result.Error = err.Error()
					break
				}
			} else {
				need, err := localPathSize(source.Path)
				if err != nil {
					result.Error = err.Error()
					break
				}
				if message := localCopySpaceProblem(need, freeBytes(targetDir.Path)); message != "" {
					result.Error = message
					break
				}
				if err := copyLocalTree(source.Path, destination); err != nil {
					result.Error = err.Error()
					break
				}
			}
			result.OK = true
			result.Destination = destination
		}
		results[index] = result
	}

	succeeded, failed := 0, 0
	for _, result := range results {
		if result.OK {
			succeeded++
		} else {
			failed++
		}
	}
	detail := ""
	if op == "delete" && request.Hard {
		detail = "（hard：直接删除）"
	}
	s.logger.Printf("本地批量%s%s：共 %d 项，成功 %d，失败 %d", batchOpLabel(op), detail, len(results), succeeded, failed)
	data := map[string]any{
		"op":        op,
		"total":     len(results),
		"succeeded": succeeded,
		"failed":    failed,
		"results":   results,
	}
	if op == "delete" {
		data["hard"] = request.Hard
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
}

// localBatchRelative is the path inside root, used to mirror the tree into the
// trash directory.
func localBatchRelative(target localBatchTarget) string {
	relative, err := filepath.Rel(target.Root, target.Path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		// resolveLocalBatchPath already proved containment; this is the last
		// guard so a surprising Rel can never point outside the trash dir.
		return filepath.Base(target.Path)
	}
	return relative
}
