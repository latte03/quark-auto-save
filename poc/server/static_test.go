package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStaticTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	script := strings.Repeat("export const value = 'quark-auto-save static asset';\n", 200)
	if err := os.WriteFile(filepath.Join(assets, "app-DRgteRUS.js"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	index := "<!doctype html><html><body><div id=\"root\"></div></body></html>"
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Server{opts: Options{StaticDir: dir}}, assets, script
}

func doStaticRequest(s *Server, method, target, acceptEncoding string, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, nil)
	if acceptEncoding != "" {
		request.Header.Set("Accept-Encoding", acceptEncoding)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	s.handleStatic(recorder, request)
	return recorder
}

func decodeGzipBody(t *testing.T, body io.Reader) string {
	t.Helper()
	reader, err := gzip.NewReader(body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(decoded)
}

func TestStaticHashedAssetsGzipAndImmutableCache(t *testing.T) {
	instance, _, script := newStaticTestServer(t)

	response := doStaticRequest(instance, http.MethodGet, "/assets/app-DRgteRUS.js", "gzip, deflate, br", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	if got := response.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if got := response.Header().Get("Cache-Control"); got != immutableAssetsCacheControl {
		t.Fatalf("Cache-Control = %q, want %q", got, immutableAssetsCacheControl)
	}
	if got := response.Header().Values("Vary"); len(got) == 0 || !strings.Contains(strings.Join(got, ","), "Accept-Encoding") {
		t.Fatalf("Vary = %v, want Accept-Encoding", got)
	}
	if got := decodeGzipBody(t, response.Body); got != script {
		t.Fatalf("gunzipped body length = %d, want %d", len(got), len(script))
	}
	if got := response.Header().Get("Content-Length"); got == "" || got == "0" {
		t.Fatalf("Content-Length = %q, want compressed length", got)
	}

	// The same URL without gzip support stays uncompressed but keeps the cache
	// policy and Vary so a shared cache does not hand gzip bytes to everyone.
	identity := doStaticRequest(instance, http.MethodGet, "/assets/app-DRgteRUS.js", "identity", nil)
	if identity.Code != http.StatusOK {
		t.Fatalf("identity status = %d", identity.Code)
	}
	if got := identity.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("identity Content-Encoding = %q, want empty", got)
	}
	if got := identity.Body.String(); got != script {
		t.Fatalf("identity body length = %d, want %d", len(got), len(script))
	}
	if got := identity.Header().Get("Cache-Control"); got != immutableAssetsCacheControl {
		t.Fatalf("identity Cache-Control = %q", got)
	}
	if got := identity.Header().Values("Vary"); len(got) == 0 || !strings.Contains(strings.Join(got, ","), "Accept-Encoding") {
		t.Fatalf("identity Vary = %v, want Accept-Encoding", got)
	}

	// Explicitly disabling gzip wins over the wildcard.
	disabled := doStaticRequest(instance, http.MethodGet, "/assets/app-DRgteRUS.js", "gzip;q=0, *;q=1", nil)
	if got := disabled.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("gzip;q=0 Content-Encoding = %q, want empty", got)
	}
	// A wildcard still allows gzip.
	wildcard := doStaticRequest(instance, http.MethodGet, "/assets/app-DRgteRUS.js", "*", nil)
	if got := wildcard.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("wildcard Content-Encoding = %q, want gzip", got)
	}
}

func TestStaticRangeHeadAndBinaryAssetsStayUncompressed(t *testing.T) {
	instance, assets, script := newStaticTestServer(t)
	binary := []byte{0, 1, 2, 3, 4, 5, 6, 7}
	if err := os.WriteFile(filepath.Join(assets, "font.woff2"), binary, 0o644); err != nil {
		t.Fatal(err)
	}

	rangeResponse := doStaticRequest(instance, http.MethodGet, "/assets/app-DRgteRUS.js", "gzip", map[string]string{"Range": "bytes=0-15"})
	if rangeResponse.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", rangeResponse.Code)
	}
	if got := rangeResponse.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("range Content-Encoding = %q, want empty", got)
	}
	if got := rangeResponse.Body.String(); got != script[:16] {
		t.Fatalf("range body = %q, want first 16 bytes", got)
	}

	headResponse := doStaticRequest(instance, http.MethodHead, "/assets/app-DRgteRUS.js", "gzip", nil)
	if headResponse.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d", headResponse.Code)
	}
	if got := headResponse.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("HEAD Content-Encoding = %q, want empty", got)
	}
	if got := headResponse.Header().Get("Content-Length"); got == "" {
		t.Fatalf("HEAD Content-Length missing")
	}

	fontResponse := doStaticRequest(instance, http.MethodGet, "/assets/font.woff2", "gzip", nil)
	if fontResponse.Code != http.StatusOK {
		t.Fatalf("font status = %d", fontResponse.Code)
	}
	if got := fontResponse.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("woff2 Content-Encoding = %q, want empty", got)
	}
	if got := fontResponse.Body.Bytes(); string(got) != string(binary) {
		t.Fatalf("woff2 body changed: %v", got)
	}
	if got := fontResponse.Header().Get("Cache-Control"); got != immutableAssetsCacheControl {
		t.Fatalf("font Cache-Control = %q", got)
	}
}

func TestStaticIndexAndSPAFallbackStayRevalidatable(t *testing.T) {
	instance, _, _ := newStaticTestServer(t)

	for _, target := range []string{"/tasks", "/"} {
		response := doStaticRequest(instance, http.MethodGet, target, "gzip", nil)
		if response.Code != http.StatusOK {
			t.Fatalf("%s status = %d", target, response.Code)
		}
		if got := response.Header().Get("Cache-Control"); got != revalidateIndexCacheControl {
			t.Fatalf("%s Cache-Control = %q, want %q", target, got, revalidateIndexCacheControl)
		}
		if got := response.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("%s Content-Encoding = %q, want uncompressed index", target, got)
		}
		if !strings.Contains(response.Body.String(), "<div id=\"root\"></div>") {
			t.Fatalf("%s body is not index.html", target)
		}
	}

	missing := doStaticRequest(instance, http.MethodGet, "/assets/missing.js", "gzip", nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d, want 404", missing.Code)
	}
}
