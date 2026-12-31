package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"qas-poc/quark"
)

type downloadStatusError struct {
	Op         string
	HTTPStatus int
	Err        error
	RetryAfter time.Duration
}

func (e *downloadStatusError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: HTTP %d: %v", e.Op, e.HTTPStatus, e.Err)
	}
	return fmt.Sprintf("%s: HTTP %d", e.Op, e.HTTPStatus)
}

func (e *downloadStatusError) Unwrap() error { return e.Err }

func httpStatusOf(err error) int {
	var downloadErr *downloadStatusError
	if errors.As(err, &downloadErr) {
		return downloadErr.HTTPStatus
	}
	var apiErr *quark.APIError
	if errors.As(err, &apiErr) {
		if apiErr.HTTPStatus > 0 {
			return apiErr.HTTPStatus
		}
		return apiErr.Status
	}
	return 0
}

func isSessionStatus(status int) bool {
	return status == http.StatusUnauthorized ||
		status == http.StatusForbidden ||
		status == http.StatusPreconditionFailed
}

func isSessionStatusError(err error) bool {
	return isSessionStatus(httpStatusOf(err))
}

// A direct download URL can carry signed credentials in its query string.
// Strip net/http's url.Error wrapper so failures retain their cause without
// copying that URL into queue logs.
func sanitizeDownloadRequestError(err error) error {
	var requestError *url.Error
	for errors.As(err, &requestError) {
		err = requestError.Err
	}
	return err
}

func retryAfterDuration(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if delay := time.Until(when); delay > 0 {
			return delay
		}
	}
	return 0
}

func isRetryableDownloadError(err error, ctxErr error) bool {
	if err == nil || ctxErr != nil {
		return false
	}
	status := httpStatusOf(err)
	if isSessionStatus(status) {
		return false
	}
	if status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500 {
		return true
	}
	if status != 0 || isGoneInCloud(err) {
		return false
	}
	var networkError net.Error
	return errors.As(err, &networkError) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

func downloadRetryDelay(err error, fallback time.Duration) time.Duration {
	var statusErr *downloadStatusError
	if errors.As(err, &statusErr) && statusErr.RetryAfter > fallback {
		fallback = statusErr.RetryAfter
	}
	if fallback > 10*time.Minute {
		return 10 * time.Minute
	}
	return fallback
}

func waitDownloadRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var downloadRetryWait = waitDownloadRetry
