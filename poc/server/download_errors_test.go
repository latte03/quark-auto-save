package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type failingDownloadTransport struct{}

func (failingDownloadTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial failed")
}

func TestDownloadRequestErrorsDoNotExposeSignedURLs(t *testing.T) {
	queue := &downloadQueue{
		http:           &http.Client{Transport: failingDownloadTransport{}},
		maxInflight:    1,
		requestSem:     make(chan struct{}, 1),
		rateGate:       newRateGate(),
		refreshFlights: map[string]*sessionRefreshCall{},
	}
	url := "https://cdn.example/private/file?token=URL_SECRET_VALUE"
	target := t.TempDir() + "/episode.mp4"
	_, err := queue.fetchFile(context.Background(), url, "", "", target, nil)
	if err == nil || !strings.Contains(err.Error(), "dial failed") {
		t.Fatalf("fetchFile error = %v", err)
	}
	if strings.Contains(err.Error(), "URL_SECRET_VALUE") || strings.Contains(err.Error(), "/private/file") {
		t.Fatalf("fetchFile error leaked the signed URL: %v", err)
	}

	_, err = queue.fetchSpan(context.Background(), url, "", "", nil, 0, 100, nil)
	if err == nil || !strings.Contains(err.Error(), "dial failed") {
		t.Fatalf("fetchSpan error = %v", err)
	}
	if strings.Contains(err.Error(), "URL_SECRET_VALUE") || strings.Contains(err.Error(), "/private/file") {
		t.Fatalf("fetchSpan error leaked the signed URL: %v", err)
	}
}
