package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"qas-poc/backup"
)

func (s *Server) backupOptions() backup.Options {
	return backup.Options{
		ConfigPath:        s.opts.ConfigPath,
		DataDir:           s.dataDir,
		DownloadRoot:      s.store.LocalDownload().Dir,
		DownloadRootCheck: ValidateExternalBackupRoot,
	}
}

func publicBackups(in []backup.Snapshot) []backup.Snapshot {
	out := make([]backup.Snapshot, 0, len(in))
	for _, item := range in {
		item.Path = ""
		out = append(out, item)
	}
	return out
}

func (s *Server) handleBackupList(w http.ResponseWriter, r *http.Request) {
	opts := s.backupOptions()
	externalAvailable := false
	if opts.DownloadRoot != "" {
		if info, err := os.Stat(opts.DownloadRoot); err == nil && info.IsDir() {
			externalAvailable = true
		}
	}
	var auto any
	if s.autoRestore != nil {
		auto = publicBackups([]backup.Snapshot{*s.autoRestore})[0]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"internal_dir":       backup.InternalDir(opts.DataDir),
			"download_root":      opts.DownloadRoot,
			"external_dir":       backup.ExternalDir(opts.DownloadRoot),
			"external_available": externalAvailable,
			"snapshots":          publicBackups(backup.List(opts)),
			"last_auto_restore":  auto,
		},
	})
}

func (s *Server) handleBackupRun(w http.ResponseWriter, r *http.Request) {
	s.maintenance.RLock()
	defer s.maintenance.RUnlock()
	opts := s.backupOptions()
	result, err := backup.Run(opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"snapshots": publicBackups(backup.List(opts)),
			"skipped":   result.Skipped,
		},
	})
}

func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Source string `json:"source"`
		Name   string `json:"name"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if request.Source != backup.SourceInternal && request.Source != backup.SourceExternal {
		writeError(w, http.StatusBadRequest, "快照来源无效")
		return
	}
	if request.Name == "" {
		writeError(w, http.StatusBadRequest, "快照名称不能为空")
		return
	}
	s.maintenance.Lock()
	defer s.maintenance.Unlock()
	if active := s.runs.ActiveID(); active != "" {
		writeError(w, http.StatusConflict, "有任务正在运行或排队，请完成后再恢复")
		return
	}
	if s.downloads.HasActive() {
		writeError(w, http.StatusConflict, "下载队列仍有活动任务，请完成后再恢复")
		return
	}
	opts := s.backupOptions()
	var selected *backup.Snapshot
	for _, item := range backup.List(opts) {
		if item.Source == request.Source && item.Name == request.Name {
			copy := item
			selected = &copy
			break
		}
	}
	if selected == nil {
		writeError(w, http.StatusBadRequest, "快照不存在")
		return
	}
	if !selected.Valid {
		writeError(w, http.StatusBadRequest, "快照无效: "+selected.Reason)
		return
	}
	s.installRestore(w, func(current []byte) ([]byte, error) {
		return backup.Restore(opts, *selected, current, selected.Redacted)
	})
}

func (s *Server) handleBackupExport(w http.ResponseWriter, r *http.Request) {
	raw, err := os.ReadFile(s.opts.ConfigPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取配置失败")
		return
	}
	redacted, err := backup.Redact(raw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "导出配置失败: "+err.Error())
		return
	}
	filename := "qas-config-backup-" + time.Now().Format("20060102-150405") + ".json"
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(redacted)
}

func (s *Server) handleBackupImport(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, backup.MaxImportSize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取导入文件失败")
		return
	}
	if len(raw) > backup.MaxImportSize {
		writeError(w, http.StatusBadRequest, "导入文件超过 2 MiB")
		return
	}
	s.maintenance.Lock()
	defer s.maintenance.Unlock()
	if s.runs.ActiveID() != "" || s.downloads.HasActive() {
		writeError(w, http.StatusConflict, "有任务或下载正在运行，无法恢复配置")
		return
	}
	s.installRestore(w, func(current []byte) ([]byte, error) {
		return backup.RestoreImport(s.backupOptions(), raw, current)
	})
}

func (s *Server) installRestore(w http.ResponseWriter, restore func([]byte) ([]byte, error)) {
	previous, installed, err := s.store.RestoreConfig(restore)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "回退快照失败") ||
			strings.Contains(err.Error(), "重新加载失败") {
			status = http.StatusInternalServerError
		}
		writeError(w, status, err.Error())
		return
	}
	if err := s.scheduler.Reload(); err != nil {
		s.logger.Printf("恢复配置后调度器重载失败: %v", err)
	}
	if s.notifications != nil {
		s.notifications.Reconfigure()
	}
	s.downloads.applyDownloadPolicy(s.store.LocalDownload())
	s.syncDownloadSessionCookie()
	webUIChanged := rawSectionChanged(previous, installed, "webui")
	restartRequired := rawSectionChanged(previous, installed, "source") ||
		rawSectionChanged(previous, installed, "plugins")
	if webUIChanged {
		clearSessionCookie(w)
	}
	username, password := s.store.WebUI()
	view := s.store.ConfigView(s.opts.Version, s.apiToken(username, password))
	view["download_timezone"] = downloadTimezoneLabel(time.Now())
	view["relogin_required"] = webUIChanged
	view["restart_required"] = restartRequired
	if restartRequired {
		view["note"] = "搜索源或插件配置已改变，请重启应用使其完整生效"
	}
	s.logger.Printf("配置恢复完成")
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": view})
}

func rawSectionChanged(left, right []byte, key string) bool {
	lhs := decodeRawSection(left, key)
	rhs := decodeRawSection(right, key)
	return !reflect.DeepEqual(lhs, rhs)
}

func decodeRawSection(raw []byte, key string) any {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Sprintf("invalid:%v", err)
	}
	section, ok := doc[key]
	if !ok {
		return nil
	}
	var value any
	if err := json.Unmarshal(section, &value); err != nil {
		return string(section)
	}
	return value
}
