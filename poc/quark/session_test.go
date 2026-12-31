package quark

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCookieMergeStripAndHasPuus(t *testing.T) {
	merged := MergeCookies("__pus=identity; a=1; __puus=old", "a=2; __puus=new", "b=3")
	if merged != "__pus=identity; a=2; __puus=new; b=3" {
		t.Fatalf("merged = %q", merged)
	}
	if !HasPuus(merged) || HasPuus("__pus=identity") {
		t.Fatal("HasPuus did not distinguish __puus from __pus")
	}
	stripped := StripCookieKeys(merged, "__PUUS")
	if strings.Contains(strings.ToLower(stripped), "__puus=") || !strings.Contains(stripped, "__pus=identity") {
		t.Fatalf("stripped = %q", stripped)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func response(status int, cookies ...string) *http.Response {
	header := make(http.Header)
	for _, cookie := range cookies {
		header.Add("Set-Cookie", cookie)
	}
	return &http.Response{
		StatusCode: status, Header: header,
		Body: io.NopCloser(strings.NewReader(`{"status":0}`)),
	}
}

func TestRefreshWebSessionUsesScopedRollingCookies(t *testing.T) {
	var mu sync.Mutex
	var cookiesSeen []string
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		cookiesSeen = append(cookiesSeen, request.Header.Get("Cookie"))
		mu.Unlock()
		switch request.URL.Path {
		case "/1/clouddrive/member":
			return response(http.StatusOK,
				"__puus=rolling; Domain=.quark.cn; Path=/",
				"evil=TOP_SECRET_VALUE; Domain=example.com; Path=/",
			), nil
		case "/1/clouddrive/config":
			return response(http.StatusOK, "kps=rolling-kps; Domain=.quark.cn; Path=/"), nil
		case "/api/client_version":
			return response(http.StatusOK, "sign=rolling-sign; Domain=quark.cn; Path=/"), nil
		default:
			return response(http.StatusNotFound), nil
		}
	})
	client := &http.Client{Transport: transport, Timeout: time.Second}
	refreshed, err := RefreshWebSession(context.Background(), client,
		"__pus=identity; __puus=old-session; sign=old-sign")
	if err != nil {
		t.Fatal(err)
	}
	if !HasPuus(refreshed) || !strings.Contains(refreshed, "__puus=rolling") ||
		!strings.Contains(refreshed, "__pus=identity") {
		t.Fatalf("refreshed cookie missing rolling values: %q", refreshed)
	}
	if strings.Contains(refreshed, "evil=") || strings.Contains(refreshed, "TOP_SECRET_VALUE") ||
		strings.Contains(refreshed, "old-session") {
		t.Fatalf("unexpected or out-of-scope cookie survived: %q", refreshed)
	}
	if len(cookiesSeen) != 3 {
		t.Fatalf("steps = %d, want 3", len(cookiesSeen))
	}
	for _, seen := range cookiesSeen {
		if strings.Contains(seen, "old-session") {
			t.Fatal("__puus was not stripped before refreshing")
		}
		if !strings.Contains(seen, "__pus=identity") {
			t.Fatalf("identity cookie missing from request: %q", seen)
		}
	}
}

func TestRefreshWebSessionPartialFailureMergesAndSanitizesError(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/1/clouddrive/member":
			return response(http.StatusServiceUnavailable), nil
		case "/1/clouddrive/config":
			return response(http.StatusOK, "__puus=partial-session; Domain=.quark.cn; Path=/"), nil
		default:
			return response(http.StatusOK, "kps=partial-kps; Domain=.quark.cn; Path=/"), nil
		}
	})
	refreshed, err := RefreshWebSession(context.Background(), &http.Client{Transport: transport},
		"__pus=TOP_SECRET_IDENTITY; __puus=TOP_SECRET_OLD")
	if err == nil {
		t.Fatal("partial HTTP failure was not returned")
	}
	if !HasPuus(refreshed) || !strings.Contains(refreshed, "__puus=partial-session") {
		t.Fatalf("partial rolling cookie was not retained: %q", refreshed)
	}
	if strings.Contains(err.Error(), "TOP_SECRET") {
		t.Fatalf("error leaked a cookie value: %v", err)
	}
}

func TestWithCookieReturnsIndependentSnapshot(t *testing.T) {
	original := New("a=1")
	snapshot := original.WithCookie("kps=k; sign=s; vcode=v")
	if original.CookieHeader() != "a=1" || original.HasMobileParams() {
		t.Fatalf("original client mutated: %q", original.CookieHeader())
	}
	if snapshot == original || !snapshot.HasMobileParams() || snapshot.CookieHeader() != "kps=k; sign=s; vcode=v" {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if snapshot.http != original.http {
		t.Fatal("cookie snapshots should share the transport")
	}
}

func TestDownloadContextPreservesHTTPStatusCookiesAndCancellation(t *testing.T) {
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/1/clouddrive/file/download" {
			return response(http.StatusNotFound), nil
		}
		header := make(http.Header)
		header.Add("Set-Cookie", "__puus=from-download; Domain=.quark.cn; Path=/")
		header.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode: http.StatusPreconditionFailed,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(`{"status":412,"code":0,"message":"expired"}`)),
			Request:    request,
		}, nil
	})
	client := New("__pus=identity")
	client.baseURL = "https://drive-pc.quark.cn"
	client.http = &http.Client{Transport: transport}
	_, updates, err := client.DownloadContext(context.Background(), []string{"fid"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.HTTPStatus != http.StatusPreconditionFailed {
		t.Fatalf("error = %#v, want typed HTTP 412", err)
	}
	if !strings.Contains(updates, "__puus=from-download") {
		t.Fatalf("response Set-Cookie was lost: %q", updates)
	}

	blocked := make(chan struct{})
	client.http = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		close(blocked)
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, callErr := client.DownloadContext(ctx, []string{"fid"})
		done <- callErr
	}()
	<-blocked
	cancel()
	select {
	case callErr := <-done:
		if callErr == nil {
			t.Fatal("canceled DownloadContext returned nil error")
		}
	case <-time.After(time.Second):
		t.Fatal("DownloadContext ignored context cancellation")
	}
}

func TestRequestErrorsDoNotExposeSignedURLs(t *testing.T) {
	client := New("")
	client.http = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial failed")
	})}
	_, _, _, err := client.doJSONContext(
		context.Background(), http.MethodGet,
		"https://drive-pc.quark.cn/private/path?token=URL_SECRET_VALUE", nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "dial failed") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "URL_SECRET_VALUE") || strings.Contains(err.Error(), "/private/path") {
		t.Fatalf("request error leaked the request URL: %v", err)
	}
}
