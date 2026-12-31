package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qas-poc/quark"
)

type downloadTestTransport func(*http.Request) (*http.Response, error)

func (fn downloadTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func testJSONResponse(request *http.Request, status int, body string) *http.Response {
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
}

func TestDownloadSessionRecoveryForTypedAPICodes(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusPreconditionFailed} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			payload := "session-recovered-payload"
			cdn := 0
			var cdnCookie string
			cdnServer := newSmallServer(t, func(w http.ResponseWriter, r *http.Request) {
				cdn++
				cdnCookie = r.Header.Get("Cookie")
				_, _ = io.WriteString(w, payload)
			})

			var calls atomic.Int32
			original := http.DefaultTransport
			http.DefaultTransport = downloadTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.URL.Path != "/1/clouddrive/file/download" {
					return testJSONResponse(request, http.StatusNotFound, `{}`), nil
				}
				if calls.Add(1) == 1 {
					return testJSONResponse(request, status,
						`{"status":`+strconv.Itoa(status)+`,"code":0,"message":"expired"}`), nil
				}
				body, _ := json.Marshal(map[string]any{
					"status": 200, "code": 0,
					"data": []map[string]any{{"download_url": cdnServer.URL}},
				})
				return testJSONResponse(request, http.StatusOK, string(body)), nil
			})
			t.Cleanup(func() { http.DefaultTransport = original })

			queue := newDownloadQueue(log.New(io.Discard, "", 0))
			oldCookie := "__pus=identity; __puus=expired-session"
			queue.setSessionCookie(oldCookie)
			var refreshes atomic.Int32
			queue.refreshCookie = func(_ context.Context, cookie string) (string, error) {
				refreshes.Add(1)
				return quark.MergeCookies(cookie, "__puus=refreshed-session"), nil
			}
			persisted := make(chan string, 1)
			queue.setOnCookieRefreshed(func(_, newCookie string) {
				persisted <- newCookie
			})

			root := t.TempDir()
			job := &downloadJob{
				TaskName: "session", Root: root,
				Client: quark.New(oldCookie), Overwrite: true,
			}
			item := downloadItem{RelPath: "file.bin", FID: "fid", Size: int64(len(payload))}
			if result := queue.transfer(job, context.Background(), item); result != transferDone {
				t.Fatalf("transfer = %v, message=%q", result, job.view().Message)
			}
			if calls.Load() != 2 || refreshes.Load() != 1 || cdn != 1 {
				t.Fatalf("calls=%d refreshes=%d cdn=%d", calls.Load(), refreshes.Load(), cdn)
			}
			if !strings.Contains(cdnCookie, "__puus=refreshed-session") ||
				!strings.Contains(cdnCookie, "__pus=identity") {
				t.Fatalf("CDN cookie = %q", cdnCookie)
			}
			select {
			case newCookie := <-persisted:
				if newCookie != cdnCookie {
					t.Fatalf("persisted cookie = %q, CDN used %q", newCookie, cdnCookie)
				}
			default:
				t.Fatal("refreshed cookie was not delivered to persistence callback")
			}
		})
	}
}

func TestDownloadSessionSecondFailureDoesNotRefreshAgainOrLeakCookie(t *testing.T) {
	const marker = "TOP_SECRET_COOKIE_VALUE"
	original := http.DefaultTransport
	http.DefaultTransport = downloadTestTransport(func(request *http.Request) (*http.Response, error) {
		return testJSONResponse(request, http.StatusPreconditionFailed,
			`{"status":412,"code":0,"message":"expired"}`), nil
	})
	t.Cleanup(func() { http.DefaultTransport = original })

	queue := newDownloadQueue(nil)
	oldCookie := "__pus=identity; __puus=" + marker
	queue.setSessionCookie(oldCookie)
	var refreshes atomic.Int32
	queue.refreshCookie = func(_ context.Context, cookie string) (string, error) {
		refreshes.Add(1)
		return quark.MergeCookies(cookie, "__puus=SECOND_SECRET_VALUE"), nil
	}
	root := t.TempDir()
	job := &downloadJob{TaskName: "session-fail", Root: root, Client: quark.New(oldCookie), Overwrite: true}
	if got := queue.transfer(job, context.Background(), downloadItem{RelPath: "f.bin", FID: "fid"}); got != transferFailed {
		t.Fatalf("transfer result = %v", got)
	}
	if refreshes.Load() != 1 {
		t.Fatalf("refreshes = %d, want 1", refreshes.Load())
	}
	if strings.Contains(job.view().Message, marker) || strings.Contains(job.view().Message, "SECOND_SECRET_VALUE") {
		t.Fatalf("download failure leaked a cookie value: %q", job.view().Message)
	}
}

func TestMissingPuusIsPrefetchedBeforeDownload(t *testing.T) {
	payload := "preflight-payload"
	cdn := newSmallServer(t, func(w http.ResponseWriter, r *http.Request) {
		if cookie := r.Header.Get("Cookie"); !strings.Contains(cookie, "__puus=preflight-session") {
			t.Errorf("CDN did not receive prefetched session: %q", cookie)
		}
		_, _ = io.WriteString(w, payload)
	})
	original := http.DefaultTransport
	http.DefaultTransport = downloadTestTransport(func(request *http.Request) (*http.Response, error) {
		body, _ := json.Marshal(map[string]any{
			"status": 200, "code": 0,
			"data": []map[string]any{{"download_url": cdn.URL}},
		})
		return testJSONResponse(request, http.StatusOK, string(body)), nil
	})
	t.Cleanup(func() { http.DefaultTransport = original })

	queue := newDownloadQueue(nil)
	oldCookie := "__pus=identity"
	queue.setSessionCookie(oldCookie)
	var refreshes atomic.Int32
	queue.refreshCookie = func(_ context.Context, cookie string) (string, error) {
		refreshes.Add(1)
		return quark.MergeCookies(cookie, "__puus=preflight-session"), nil
	}
	job := &downloadJob{
		TaskName: "preflight", Root: t.TempDir(),
		Client: quark.New(oldCookie), Overwrite: true,
	}
	if got := queue.transfer(job, context.Background(), downloadItem{RelPath: "f.bin", FID: "fid", Size: int64(len(payload))}); got != transferDone {
		t.Fatalf("transfer = %v, message=%q", got, job.view().Message)
	}
	if refreshes.Load() != 1 {
		t.Fatalf("preflight refreshes = %d, want 1", refreshes.Load())
	}
}

func TestSegmentedSessionFailureWaitsForAllSpansThenRefreshes(t *testing.T) {
	const size = segmentThreshold
	data := make([]byte, int(size))
	for index := range data {
		data[index] = 0x5a
	}
	var apiCalls atomic.Int32
	original := http.DefaultTransport
	http.DefaultTransport = downloadTestTransport(func(request *http.Request) (*http.Response, error) {
		apiCalls.Add(1)
		body := `{"status":200,"code":0,"data":[{"download_url":"https://cdn.invalid/file"}]}`
		return testJSONResponse(request, http.StatusOK, body), nil
	})
	t.Cleanup(func() { http.DefaultTransport = original })

	var active atomic.Int32
	var refreshSawActive atomic.Int32
	var firstFailure atomic.Bool
	cdnTransport := downloadTestTransport(func(request *http.Request) (*http.Response, error) {
		active.Add(1)
		defer active.Add(-1)
		if apiCalls.Load() == 1 {
			if firstFailure.CompareAndSwap(false, true) {
				header := make(http.Header)
				return &http.Response{
					StatusCode: http.StatusPreconditionFailed,
					Header:     header,
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    request,
				}, nil
			}
			<-request.Context().Done()
			return nil, request.Context().Err()
		}
		rangeValue := strings.TrimPrefix(request.Header.Get("Range"), "bytes=")
		bounds := strings.SplitN(rangeValue, "-", 2)
		start, _ := strconv.ParseInt(bounds[0], 10, 64)
		end, _ := strconv.ParseInt(bounds[1], 10, 64)
		header := make(http.Header)
		header.Set("Content-Range", "bytes "+bounds[0]+"-"+bounds[1]+"/"+strconv.FormatInt(size, 10))
		return &http.Response{
			StatusCode: http.StatusPartialContent,
			Header:     header,
			Body:       io.NopCloser(bytes.NewReader(data[start : end+1])),
			Request:    request,
		}, nil
	})
	queue := newDownloadQueue(nil)
	queue.http.Transport = cdnTransport
	oldCookie := "__pus=identity; __puus=expired-session"
	queue.setSessionCookie(oldCookie)
	var refreshes atomic.Int32
	queue.refreshCookie = func(_ context.Context, cookie string) (string, error) {
		refreshes.Add(1)
		refreshSawActive.Store(active.Load())
		return quark.MergeCookies(cookie, "__puus=segment-session"), nil
	}
	job := &downloadJob{
		TaskName: "segmented", Root: t.TempDir(),
		Client: quark.New(oldCookie), Overwrite: true,
	}
	item := downloadItem{RelPath: "large.bin", FID: "fid", Size: size}
	if got := queue.transfer(job, context.Background(), item); got != transferDone {
		t.Fatalf("transfer = %v, message=%q", got, job.view().Message)
	}
	if refreshes.Load() != 1 || apiCalls.Load() != 2 || refreshSawActive.Load() != 0 {
		t.Fatalf("refreshes=%d apiCalls=%d activeAtRefresh=%d",
			refreshes.Load(), apiCalls.Load(), refreshSawActive.Load())
	}
	info, err := os.Stat(filepath.Join(job.Root, "large.bin"))
	if err != nil || info.Size() != size {
		t.Fatalf("file stat = %v, err=%v", info, err)
	}
}

func TestSessionRefreshSingleFlightAndStaleResultGuard(t *testing.T) {
	queue := &downloadQueue{}
	oldCookie := "__pus=identity; __puus=old"
	queue.setSessionCookie(oldCookie)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	queue.refreshCookie = func(_ context.Context, cookie string) (string, error) {
		calls.Add(1)
		close(started)
		<-release
		return quark.MergeCookies(cookie, "__puus=shared-new"), nil
	}
	results := make(chan string, 2)
	errs := make(chan error, 2)
	go func() {
		cookie, err := queue.refreshSession(context.Background(), oldCookie)
		results <- cookie
		errs <- err
	}()
	<-started
	go func() {
		cookie, err := queue.refreshSession(context.Background(), oldCookie)
		results <- cookie
		errs <- err
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)
	for index := 0; index < 2; index++ {
		if cookie := <-results; !strings.Contains(cookie, "__puus=shared-new") {
			t.Fatalf("result cookie = %q", cookie)
		}
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("single-flight calls = %d, want 1", calls.Load())
	}

	stale := &downloadQueue{}
	stale.setSessionCookie(oldCookie)
	started = make(chan struct{})
	release = make(chan struct{})
	stale.refreshCookie = func(_ context.Context, cookie string) (string, error) {
		close(started)
		<-release
		return quark.MergeCookies(cookie, "__puus=stale-refresh"), nil
	}
	var callbacks atomic.Int32
	stale.setOnCookieRefreshed(func(string, string) { callbacks.Add(1) })
	done := make(chan string, 1)
	go func() {
		cookie, _ := stale.refreshSession(context.Background(), oldCookie)
		done <- cookie
	}()
	<-started
	stale.setSessionCookie("__pus=identity; __puus=new-user-session")
	close(release)
	if cookie := <-done; !strings.Contains(cookie, "__puus=new-user-session") {
		t.Fatalf("stale refresh overwrote newer cookie: %q", cookie)
	}
	if callbacks.Load() != 0 {
		t.Fatal("stale refresh invoked persistence callback")
	}
}

func TestRefreshContextCancellationStopsFollowerWait(t *testing.T) {
	queue := &downloadQueue{}
	oldCookie := "__puus=old"
	queue.setSessionCookie(oldCookie)
	started := make(chan struct{})
	release := make(chan struct{})
	queue.refreshCookie = func(_ context.Context, cookie string) (string, error) {
		close(started)
		<-release
		return quark.MergeCookies(cookie, "__puus=new"), nil
	}
	go func() { _, _ = queue.refreshSession(context.Background(), oldCookie) }()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := queue.refreshSession(ctx, oldCookie)
		result <- err
	}()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("follower error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("single-flight follower ignored cancellation")
	}
	close(release)
}

func newSmallServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}
