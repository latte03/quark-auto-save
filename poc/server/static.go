package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Hashed build assets never change under the same URL: Vite fingerprints their
// names, so the browser can keep them for a year. index.html must stay
// revalidatable or an upgraded console would keep loading old asset names.
const (
	immutableAssetsCacheControl = "public, max-age=31536000, immutable"
	revalidateIndexCacheControl = "no-cache"
)

// compressibleStaticTypes pins the types we are willing to gzip. mime.TypeByExtension
// is not deterministic across machines (Windows reads the registry), and the
// frontend only ships a small, known set of text formats in /assets.
var compressibleStaticTypes = map[string]string{
	".js":   "text/javascript; charset=utf-8",
	".mjs":  "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".html": "text/html; charset=utf-8",
	".htm":  "text/html; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".map":  "application/json; charset=utf-8",
	".svg":  "image/svg+xml",
	".txt":  "text/plain; charset=utf-8",
	".xml":  "application/xml; charset=utf-8",
	".wasm": "application/wasm",
}

const minStaticGzipSize = 1024

var (
	staticGzipWriters = sync.Pool{
		New: func() any {
			writer, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
			return writer
		},
	}
	staticGzipBuffers = sync.Pool{
		New: func() any { return new(bytes.Buffer) },
	}
)

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}
	dir := s.opts.StaticDir
	if dir == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":    "quark-auto-save",
			"version": s.opts.Version,
			"message": "Web UI 未构建；开发时请用 Vite 代理 /api",
		})
		return
	}
	cleaned := path.Clean("/" + r.URL.Path)
	file := filepath.Join(dir, filepath.FromSlash(cleaned))
	if info, err := os.Stat(file); err == nil && !info.IsDir() {
		serveStaticFile(w, r, file, cleaned, info)
		return
	}
	if strings.Contains(path.Base(cleaned), ".") && cleaned != "/" {
		http.NotFound(w, r)
		return
	}
	index := filepath.Join(dir, "index.html")
	info, err := os.Stat(index)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// SPA routes all answer with the same index.html; no-cache keeps it fresh
	// across releases while still allowing a 304 through ServeFile.
	w.Header().Set("Cache-Control", revalidateIndexCacheControl)
	serveStaticFile(w, r, index, "/index.html", info)
}

func serveStaticFile(w http.ResponseWriter, r *http.Request, file, urlPath string, info os.FileInfo) {
	if urlPath == "/index.html" {
		w.Header().Set("Cache-Control", revalidateIndexCacheControl)
	}
	ext := strings.ToLower(filepath.Ext(file))
	contentType, compressible := compressibleStaticTypes[ext]
	if compressible {
		w.Header().Add("Vary", "Accept-Encoding")
	}
	if strings.HasPrefix(urlPath, "/assets/") {
		w.Header().Set("Cache-Control", immutableAssetsCacheControl)
		if compressible && info.Size() >= minStaticGzipSize && canGzipStatic(r) {
			if serveGzipStatic(w, file, contentType) {
				return
			}
		}
	}
	http.ServeFile(w, r, file)
}

// canGzipStatic reports whether this request can take a gzip response. HEAD and
// Range requests fall through to ServeFile so their existing semantics stay
// untouched.
func canGzipStatic(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get("Range") != "" {
		return false
	}
	return acceptsGzip(r.Header.Get("Accept-Encoding"))
}

// acceptsGzip parses Accept-Encoding q-values. An explicit gzip entry wins over
// the wildcard, so "gzip;q=0, *;q=1" correctly means no gzip.
func acceptsGzip(header string) bool {
	gzipQ, wildcardQ := -1.0, -1.0
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		coding := strings.ToLower(strings.TrimSpace(fields[0]))
		if coding != "gzip" && coding != "*" {
			continue
		}
		q := 1.0
		for _, parameter := range fields[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(parameter), "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
				continue
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err == nil {
				q = parsed
			}
		}
		if coding == "gzip" {
			gzipQ = q
		} else {
			wildcardQ = q
		}
	}
	if gzipQ >= 0 {
		return gzipQ > 0
	}
	return wildcardQ > 0
}

// serveGzipStatic compresses a small text asset into a pooled buffer and writes
// it with an explicit Content-Length. It returns false when the file cannot be
// read, in which case the caller falls back to ServeFile.
func serveGzipStatic(w http.ResponseWriter, file, contentType string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	buffer := staticGzipBuffers.Get().(*bytes.Buffer)
	buffer.Reset()
	writer := staticGzipWriters.Get().(*gzip.Writer)
	writer.Reset(buffer)
	_, writeErr := writer.Write(data)
	closeErr := writer.Close()
	writer.Reset(io.Discard)
	staticGzipWriters.Put(writer)
	if writeErr != nil || closeErr != nil {
		buffer.Reset()
		staticGzipBuffers.Put(buffer)
		return false
	}
	encoded := buffer.Bytes()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Content-Length", strconv.Itoa(len(encoded)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(encoded)
	buffer.Reset()
	staticGzipBuffers.Put(buffer)
	return true
}
