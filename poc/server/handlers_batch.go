package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"qas-poc/quark"
)

// ---------- batch file operations (P1-2, cloud side) ----------
//
// One endpoint covers delete/rename/move/copy so a caller can act on a list
// without N round trips and without a second, parallel code path. Every item
// gets its own result: a bad path fails alone and the rest still run, and
// nothing is rolled back (partially applied batches are reported as such).

const maxBatchItems = 200

// errBatchInput marks a request problem the caller can fix; anything else from
// target resolution is an upstream failure and must not be reported as a 400.
type errBatchInput struct{ message string }

func (e *errBatchInput) Error() string { return e.message }

func batchInputError(format string, args ...any) error {
	return &errBatchInput{message: fmt.Sprintf(format, args...)}
}

type pathFIDCache struct {
	items []quark.PathFID
	err   error
}

type dirListingCache struct {
	items []quark.ShareFile
	err   error
}

// batchLookup caches the two upstream reads path resolution repeats: the same
// parent directory is resolved once and listed once however many of its files
// the batch contains. Every item is resolved before anything is mutated, so a
// cached listing can never be stale with respect to this request.
type batchLookup struct {
	client   *quark.Client
	fids     map[string]pathFIDCache
	listings map[string]dirListingCache
}

func newBatchLookup(client *quark.Client) *batchLookup {
	return &batchLookup{
		client:   client,
		fids:     map[string]pathFIDCache{},
		listings: map[string]dirListingCache{},
	}
}

func (l *batchLookup) pathFIDs(paths []string) ([]quark.PathFID, error) {
	// Resolution only ever asks for one parent at a time; anything else is
	// passed straight through so the cache stays a cache.
	if len(paths) != 1 {
		return l.client.GetFids(paths)
	}
	if cached, ok := l.fids[paths[0]]; ok {
		return cached.items, cached.err
	}
	items, err := l.client.GetFids(paths)
	l.fids[paths[0]] = pathFIDCache{items: items, err: err}
	return items, err
}

func (l *batchLookup) lsDir(fid string) ([]quark.ShareFile, error) {
	if cached, ok := l.listings[fid]; ok {
		return cached.items, cached.err
	}
	items, err := l.client.LsDir(fid)
	l.listings[fid] = dirListingCache{items: items, err: err}
	return items, err
}

type batchItemRequest struct {
	Path string `json:"path"`
	FID  string `json:"fid"`
	// Name overrides the request-level name for this item, so a rename list can
	// carry one target name per file.
	Name string `json:"name"`
}

type batchItemResult struct {
	Index int    `json:"index"`
	Path  string `json:"path,omitempty"`
	FID   string `json:"fid,omitempty"`
	Name  string `json:"name,omitempty"`
	// Skipped marks a rename whose target position already held a same-named
	// file: the item counts as handled, but nothing was changed.
	Skipped bool   `json:"skipped,omitempty"`
	OK      bool   `json:"ok"`
	TaskID  string `json:"task_id,omitempty"`
	Error   string `json:"error,omitempty"`
}

// resolveBatchTarget resolves move/copy destinations. Both spellings are
// accepted; when they disagree the request is rejected instead of picking one.
func (s *Server) resolveBatchTarget(client *quark.Client, dir, fid string) (string, error) {
	dir = strings.TrimSpace(dir)
	fid = strings.TrimSpace(fid)
	fromDir := ""
	if dir != "" {
		path := quark.NormalizePath(dir)
		if len(path) > 1 {
			path = strings.TrimRight(path, "/")
		}
		if path == "/" {
			fromDir = "0"
		} else {
			items, err := client.GetFids([]string{path})
			if err != nil {
				return "", err
			}
			for _, item := range items {
				if item.FilePath == path && item.FID != "" {
					fromDir = item.FID
					break
				}
			}
			if fromDir == "" {
				return "", batchInputError("目标目录不存在：%s", path)
			}
		}
	}
	if fid != "" {
		if !validFID(fid) {
			return "", batchInputError("target_fid 格式无效")
		}
		if fromDir != "" && fromDir != fid {
			return "", batchInputError("target_dir 与 target_fid 冲突（%s ≠ %s），请只保留一个目标来源", fromDir, fid)
		}
		return fid, nil
	}
	if fromDir == "" {
		return "", batchInputError("move/copy 需要 target_dir 或 target_fid")
	}
	return fromDir, nil
}

func (s *Server) handleBatchFiles(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Op        string             `json:"op"`
		Items     []batchItemRequest `json:"items"`
		Name      string             `json:"name"`
		TargetDir string             `json:"target_dir"`
		TargetFID string             `json:"target_fid"`
		Confirm   bool               `json:"confirm"`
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
		writeError(w, http.StatusBadRequest, fmt.Sprintf("一次最多处理 %d 个文件", maxBatchItems))
		return
	}
	// Deleting is the only irreversible operation here; it keeps the same
	// explicit confirmation the single-file endpoint requires.
	if op == "delete" && !request.Confirm {
		writeError(w, http.StatusBadRequest, "删除需要显式确认")
		return
	}
	if !s.guardIdle(w) {
		return
	}
	client, err := s.client()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	results := make([]batchItemResult, len(request.Items))
	fids := make([]string, len(request.Items))
	lookup := newBatchLookup(client)
	for index, item := range request.Items {
		results[index] = batchItemResult{Index: index, Path: item.Path, FID: item.FID}
		// Resolve first so one bad path never hides the rest of the batch.
		fid, err := resolveFIDWith(lookup, item.Path, item.FID)
		if err != nil {
			results[index].FID = ""
			results[index].Error = apiMessage(err)
			continue
		}
		fids[index] = fid
		results[index].FID = fid
	}

	switch op {
	case "delete":
		indexes := make([]int, 0, len(fids))
		targets := make([]string, 0, len(fids))
		for index, fid := range fids {
			if fid == "" {
				continue
			}
			indexes = append(indexes, index)
			targets = append(targets, fid)
		}
		if len(targets) > 0 {
			taskID, err := client.Delete(targets)
			for _, index := range indexes {
				if err != nil {
					results[index].Error = apiMessage(err)
					continue
				}
				results[index].OK = true
				results[index].TaskID = taskID
			}
		}
	case "rename":
		shared := strings.TrimSpace(request.Name)
		for index, item := range request.Items {
			if fids[index] == "" {
				continue
			}
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = shared
			}
			if message := validateCloudRenameName(name); message != "" {
				results[index].Error = message
				continue
			}
			// A name with "/" is relative to the item's own directory, so
			// the directory has to be known; an item named only by fid
			// cannot take one.
			var dirPath, dirFID string
			origName := ""
			if p := strings.TrimSpace(item.Path); p != "" {
				_, origName = splitCloudPath(strings.TrimRight(quark.NormalizePath(p), "/"))
			}
			if strings.Contains(name, "/") {
				var err error
				dirPath, dirFID, err = parentOf(client, item.Path)
				if err != nil {
					results[index].Error = err.Error()
					continue
				}
			} else {
				dirPath, dirFID = "/", "0"
			}
			result, err := renameInto(client, dirPath, dirFID, fids[index], origName, name, func(format string, args ...any) {
				s.logger.Printf("批量改名 "+format, args...)
			})
			if err != nil {
				results[index].Error = apiMessage(err)
				continue
			}
			results[index].OK = true
			results[index].Name = result.Name
			results[index].Skipped = result.Skipped
		}
	case "move", "copy":
		targetFID, err := s.resolveBatchTarget(client, request.TargetDir, request.TargetFID)
		if err != nil {
			var input *errBatchInput
			if errors.As(err, &input) {
				writeError(w, http.StatusBadRequest, input.message)
				return
			}
			writeError(w, http.StatusBadGateway, apiMessage(err))
			return
		}
		indexes := make([]int, 0, len(fids))
		targets := make([]string, 0, len(fids))
		for index, fid := range fids {
			if fid == "" {
				continue
			}
			indexes = append(indexes, index)
			targets = append(targets, fid)
		}
		if len(targets) > 0 {
			// MoveFiles/CopyFiles batch internally and name the failing batch;
			// per-item results cannot be finer than that, so every item of the
			// batch carries the same error.
			var opErr error
			if op == "move" {
				opErr = client.MoveFiles(targets, targetFID)
			} else {
				opErr = client.CopyFiles(targets, targetFID)
			}
			for _, index := range indexes {
				if opErr != nil {
					results[index].Error = apiMessage(opErr)
					continue
				}
				results[index].OK = true
			}
		}
	}

	succeeded, failed := 0, 0
	for _, result := range results {
		if result.OK {
			succeeded++
		} else {
			failed++
		}
	}
	s.logger.Printf("批量%s：共 %d 项，成功 %d，失败 %d", batchOpLabel(op), len(results), succeeded, failed)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"op":        op,
			"total":     len(results),
			"succeeded": succeeded,
			"failed":    failed,
			"results":   results,
		},
	})
}

func batchOpLabel(op string) string {
	switch op {
	case "delete":
		return "删除"
	case "rename":
		return "重命名"
	case "move":
		return "移动"
	case "copy":
		return "复制"
	}
	return op
}
