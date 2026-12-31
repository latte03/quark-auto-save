package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"qas-poc/quark"
)

type sessionRefreshCall struct {
	done   chan struct{}
	cookie string
	err    error
}

func sessionFingerprint(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))
	return hex.EncodeToString(sum[:])
}

func (q *downloadQueue) setSessionCookie(cookie string) {
	if cookie == "" {
		return
	}
	q.sessionMu.Lock()
	q.sessionCookie = cookie
	q.sessionMu.Unlock()
}

func (q *downloadQueue) setOnCookieRefreshed(callback func(oldCookie, newCookie string)) {
	q.sessionMu.Lock()
	q.onCookieRefreshed = callback
	q.sessionMu.Unlock()
}

func (q *downloadQueue) currentSessionCookie(job *downloadJob) string {
	q.sessionMu.Lock()
	defer q.sessionMu.Unlock()
	if q.sessionCookie == "" && job != nil && job.Client != nil {
		q.sessionCookie = job.Client.CookieHeader()
	}
	return q.sessionCookie
}

// adoptSessionUpdate merges rolling cookies from a response. It only applies
// when the queue still holds oldCookie, preventing an older response from
// overwriting a newer session.
func (q *downloadQueue) adoptSessionUpdate(oldCookie, updates string) string {
	if updates == "" {
		return oldCookie
	}
	merged := quark.MergeCookies(oldCookie, updates)
	if merged == oldCookie {
		return oldCookie
	}
	var callback func(string, string)
	applied := false
	q.sessionMu.Lock()
	if q.sessionCookie == oldCookie || q.sessionCookie == "" {
		q.sessionCookie = merged
		callback = q.onCookieRefreshed
		applied = true
	} else {
		merged = q.sessionCookie
	}
	q.sessionMu.Unlock()
	if applied && callback != nil {
		callback(oldCookie, merged)
	}
	return merged
}

// refreshSession performs one real network refresh per old-cookie fingerprint.
// A partial refresh that produced a valid __puus is still adopted, but its
// sanitized diagnostic is returned so the queue can log the degradation.
func (q *downloadQueue) refreshSession(ctx context.Context, oldCookie string) (string, error) {
	q.sessionMu.Lock()
	if q.refreshFlights == nil {
		q.refreshFlights = make(map[string]*sessionRefreshCall)
	}
	if q.sessionCookie != "" && q.sessionCookie != oldCookie {
		current := q.sessionCookie
		q.sessionMu.Unlock()
		return current, nil
	}
	fingerprint := sessionFingerprint(oldCookie)
	if flight := q.refreshFlights[fingerprint]; flight != nil {
		q.sessionMu.Unlock()
		select {
		case <-flight.done:
			return flight.cookie, flight.err
		case <-ctx.Done():
			return oldCookie, ctx.Err()
		}
	}
	flight := &sessionRefreshCall{done: make(chan struct{})}
	q.refreshFlights[fingerprint] = flight
	refresh := q.refreshCookie
	q.sessionMu.Unlock()

	var (
		next string
		err  error
	)
	if refresh == nil {
		err = errors.New("网页会话续签未配置")
	} else {
		next, err = refresh(ctx, oldCookie)
	}
	if next == "" {
		next = oldCookie
		if err == nil {
			err = errors.New("网页会话续签未返回 Cookie")
		}
	}

	var callback func(string, string)
	applied := false
	q.sessionMu.Lock()
	current := q.sessionCookie
	if current == oldCookie || current == "" {
		if next != oldCookie && quark.HasPuus(next) {
			q.sessionCookie = next
			callback = q.onCookieRefreshed
			applied = true
		}
		flight.cookie = q.sessionCookie
		if flight.cookie == "" {
			flight.cookie = oldCookie
		}
		flight.err = err
	} else {
		flight.cookie = current
		flight.err = nil
	}
	delete(q.refreshFlights, fingerprint)
	close(flight.done)
	q.sessionMu.Unlock()
	if applied && callback != nil {
		callback(oldCookie, next)
	}
	return flight.cookie, flight.err
}
