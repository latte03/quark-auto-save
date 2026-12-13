package server

import "net/http"

// registerExtraRoutes is the single extension point for routes that are not
// part of the core table in server.go. Workstreams that add endpoints register
// them here instead of editing routes() directly, so merges never collide on
// one function body.
//
// Everything registered here is still wrapped by s.auth like the rest of /api.
func (s *Server) registerExtraRoutes(mux *http.ServeMux) {
	// P1-4: share exploration. Both walk the share with GetDetail and report a
	// truncated sample instead of paging forever.
	mux.HandleFunc("POST /api/share/tree", s.auth(s.handleShareTree))
	mux.HandleFunc("POST /api/share/summary", s.auth(s.handleShareSummary))
	// P1-2: cloud batch file operations with per-item results.
	mux.HandleFunc("POST /api/files/batch", s.auth(s.handleBatchFiles))
	// P2-1: upgrade sugar — rerun a task's episodes from another share as a
	// temporary task (never stored), then leave the task table alone.
	mux.HandleFunc("POST /api/tasks/{index}/upgrade", s.auth(s.handleTaskUpgrade))
	// P3-M3: link checking + built-in pansou health (see handlers_links.go).
	mux.HandleFunc("POST /api/links/check", s.auth(s.handleLinksCheck))
	mux.HandleFunc("GET /api/pansou/health", s.auth(s.handlePansouHealth))
}
