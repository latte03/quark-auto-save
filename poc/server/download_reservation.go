package server

import (
	"fmt"
	"path/filepath"
	"sync"
)

type downloadSpaceToken struct {
	queue       *downloadQueue
	root        string
	size        int64
	enabled     bool
	releaseOnce sync.Once
}

var downloadFreeSpaceBytes = freeBytes

func canonicalDownloadRoot(root string) string {
	clean := filepath.Clean(root)
	if absolute, err := filepath.Abs(clean); err == nil {
		clean = absolute
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	return filepath.Clean(clean)
}

func (q *downloadQueue) reserveDownloadSpace(root string, size int64) (*downloadSpaceToken, string) {
	minFreeGB := q.currentMinFreeGB()
	token := &downloadSpaceToken{queue: q, root: canonicalDownloadRoot(root)}
	if minFreeGB <= 0 {
		return token, ""
	}
	need := size
	if need < 0 {
		need = 0
	}
	const gibibyte = uint64(1024 * 1024 * 1024)
	if uint64(minFreeGB) > ^uint64(0)/gibibyte {
		return nil, "可用空间不足：空间阈值溢出"
	}
	threshold := uint64(minFreeGB) * gibibyte
	token.enabled = true
	token.size = need

	q.mu.Lock()
	defer q.mu.Unlock()
	if q.reservations == nil {
		q.reservations = map[string]int64{}
	}
	reserved := q.reservations[token.root]
	free := downloadFreeSpaceBytes(token.root)
	if threshold > ^uint64(0)-uint64(reserved) ||
		uint64(reserved) > ^uint64(0)-threshold {
		return nil, "可用空间不足：空间阈值溢出"
	}
	floor := threshold + uint64(reserved)
	if free < floor || uint64(need) > free-floor {
		return nil, fmt.Sprintf(
			"可用空间不足：剩余 %s，在途预留 %s，保留阈值 %d GB，本次需要 %s",
			formatBytes(int64(free)), formatBytes(reserved), minFreeGB, formatBytes(need),
		)
	}
	reservations := q.reservations
	reservations[token.root] = reserved + need
	return token, ""
}

func (token *downloadSpaceToken) release() {
	if token == nil || !token.enabled {
		return
	}
	token.releaseOnce.Do(func() {
		token.queue.mu.Lock()
		defer token.queue.mu.Unlock()
		remaining := token.queue.reservations[token.root] - token.size
		if remaining <= 0 {
			delete(token.queue.reservations, token.root)
		} else {
			token.queue.reservations[token.root] = remaining
		}
	})
}
