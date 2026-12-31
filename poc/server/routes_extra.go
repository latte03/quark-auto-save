package server

import "net/http"

// registerExtraRoutes is the single extension point for routes that are not
// part of the core table in server.go. Workstreams that add endpoints register
// them here instead of editing routes() directly, so merges never collide on
// one function body.
//
// Everything registered here is still wrapped by s.auth like the rest of /api.
func (s *Server) registerExtraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/download/policy", s.auth(s.handleUpdateDownloadPolicy))
	mux.HandleFunc("GET /api/backup", s.auth(s.handleBackupList))
	mux.HandleFunc("POST /api/backup/run", s.auth(s.handleBackupRun))
	mux.HandleFunc("POST /api/backup/restore", s.auth(s.handleBackupRestore))
	mux.HandleFunc("GET /api/backup/export", s.auth(s.handleBackupExport))
	mux.HandleFunc("POST /api/backup/import", s.auth(s.handleBackupImport))
	// P1-4: share exploration. Both walk the share with GetDetail and report a
	// truncated sample instead of paging forever.
	mux.HandleFunc("POST /api/share/tree", s.auth(s.handleShareTree))
	mux.HandleFunc("POST /api/share/summary", s.auth(s.handleShareSummary))
	// P1-2: cloud batch file operations with per-item results.
	mux.HandleFunc("POST /api/files/batch", s.auth(s.handleBatchFiles))
	// P1-2 (local side): the same batch operations on the NAS filesystem, with a
	// strict root boundary and a trash directory instead of instant deletion.
	mux.HandleFunc("POST /api/local/batch", s.auth(s.handleLocalBatch))
	// P2-1: upgrade sugar — rerun a task's episodes from another share as a
	// temporary task (never stored), then leave the task table alone.
	mux.HandleFunc("POST /api/tasks/{index}/upgrade", s.auth(s.handleTaskUpgrade))
	// P3-M3: link checking + built-in pansou health (see handlers_links.go).
	mux.HandleFunc("POST /api/links/check", s.auth(s.handleLinksCheck))
	mux.HandleFunc("GET /api/pansou/health", s.auth(s.handlePansouHealth))
	// P2-2: read-only media index written by `qas probe -dir` (see handlers_media.go).
	// 只读：这里不触发 probe、不写索引。
	mux.HandleFunc("GET /api/media/index", s.auth(s.handleMediaIndex))
	// 下歌吧按需取链与发现页内容。所有路由都要求已登录，并要求管理员在
	// 搜索源设置中显式启用；发现页只代理固定的三个接口，不做任意 URL 代理。
	mux.HandleFunc("POST /api/search/resolve", s.auth(s.handleSearchResolve))
	mux.HandleFunc("GET /api/discovery/douban", s.auth(s.handleDiscoveryDouban))
	mux.HandleFunc("GET /api/discovery/bangumi", s.auth(s.handleDiscoveryBangumi))
	mux.HandleFunc("GET /api/discovery/categories", s.auth(s.handleDiscoveryCategories))
}
