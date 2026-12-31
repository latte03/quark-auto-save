package server

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
)

func configuredDownloadMaxRequests() int {
	raw := strings.TrimSpace(os.Getenv(downloadRequestsEnv))
	if raw == "" {
		return defaultDownloadMaxRequests
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return defaultDownloadMaxRequests
	}
	if value < 1 {
		return 1
	}
	if value > maxDownloadRequestBudget {
		return maxDownloadRequestBudget
	}
	return value
}

// acquireRequest reserves one in-flight download data request. The returned
// release function is idempotent and safe to defer across every exit path.
func (q *downloadQueue) acquireRequest(ctx context.Context) (func(), error) {
	q.budgetOnce.Do(func() {
		if q.requestSem == nil {
			maxInflight := configuredDownloadMaxRequests()
			q.maxInflight = maxInflight
			q.requestSem = make(chan struct{}, maxInflight)
		}
	})
	select {
	case q.requestSem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-q.requestSem })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
