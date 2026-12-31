package server

import (
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleDownloads(w http.ResponseWriter, r *http.Request) {
	// ?detail=1 is opt-in: the per-file list of a large batch would otherwise
	// ride along on every poll of the queue panel.
	views := s.downloads.Snapshot()
	if detailRequested(r) {
		views = s.downloads.SnapshotDetail()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"jobs":              views,
			"download_timezone": downloadTimezoneLabel(time.Now()),
		},
	})
}

// detailRequested reads the detail switch of GET /api/downloads. Anything else
// keeps the old response shape exactly as it was.
func detailRequested(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("detail"))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func (s *Server) downloadControl(w http.ResponseWriter, r *http.Request, action func(string) bool) {
	id := r.PathValue("id")
	if !action(id) {
		writeError(w, http.StatusNotFound, "下载任务不存在或当前状态不支持该操作")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePauseDownload(w http.ResponseWriter, r *http.Request) {
	s.downloadControl(w, r, s.downloads.Pause)
}

func (s *Server) handleResumeDownload(w http.ResponseWriter, r *http.Request) {
	s.downloadControl(w, r, s.downloads.Resume)
}

func (s *Server) handleCancelDownload(w http.ResponseWriter, r *http.Request) {
	s.downloadControl(w, r, s.downloads.Cancel)
}

func (s *Server) handleClearDownloads(w http.ResponseWriter, r *http.Request) {
	removed := s.downloads.ClearFinished()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{"removed": removed},
	})
}
