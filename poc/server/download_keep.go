package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func keepCandidate(base string, suffix int) string {
	if suffix == 0 {
		return base
	}
	extension := filepath.Ext(base)
	stem := strings.TrimSuffix(base, extension)
	return fmt.Sprintf("%s (%d)%s", stem, suffix, extension)
}

// claimDownloadItem resolves keep and the concrete file key in one queue
// critical section. That prevents concurrent batches from choosing the same
// suffix between a filesystem probe and the in-flight reservation.
func (q *downloadQueue) claimDownloadItem(job *downloadJob, item downloadItem) (string, string, bool, bool, string) {
	base, ok := safeRelPath(item.RelPath)
	if !ok {
		return "", item.RelPath, false, true, ""
	}
	policy := q.currentDownloadPolicy()
	if job.Overwrite || policy.SameName != "keep" {
		key, claimed := q.claimFile(job.Root, base)
		return key, base, false, claimed, ""
	}

	root := filepath.Clean(job.Root)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.inflight == nil {
		q.inflight = map[string]struct{}{}
	}

	if persisted, valid := safeRelPath(item.TargetRel); valid {
		key, keyOK := fileKey(root, persisted)
		if keyOK {
			if _, busy := q.inflight[key]; !busy {
				info, statErr := os.Stat(filepath.Join(root, persisted))
				if os.IsNotExist(statErr) {
					q.inflight[key] = struct{}{}
					job.setItemTarget(item.RelPath, persisted)
					return key, persisted, false, true, ""
				} else if statErr == nil && !info.IsDir() && item.Size > 0 && info.Size() == item.Size {
					return "", persisted, true, true, ""
				}
			}
		}
	}

	// A same-size sibling is the first-version heuristic for "already here".
	// Only size is claimed, never content equality.
	if item.Size > 0 {
		for suffix := 0; suffix <= 500; suffix++ {
			candidate := keepCandidate(base, suffix)
			info, err := os.Stat(filepath.Join(root, candidate))
			if err == nil && !info.IsDir() && info.Size() == item.Size {
				return "", candidate, true, true, ""
			}
		}
	}

	for suffix := 0; suffix <= 500; suffix++ {
		candidate := keepCandidate(base, suffix)
		key, keyOK := fileKey(root, candidate)
		if !keyOK {
			continue
		}
		if _, busy := q.inflight[key]; busy {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, candidate)); err == nil {
			continue
		}
		q.inflight[key] = struct{}{}
		job.setItemTarget(item.RelPath, candidate)
		return key, candidate, false, true, ""
	}
	return "", base, false, false, "同名保留找不到可用文件名（已尝试 500 个后缀）"
}

func effectiveSameName(job *downloadJob, item downloadItem, policy downloadPolicy) string {
	if job.Overwrite {
		return "overwrite"
	}
	if policy.SameName == "keep" {
		return "keep"
	}
	if policy.SameName == "overwrite" || item.Replace {
		return "overwrite"
	}
	return "skip"
}
