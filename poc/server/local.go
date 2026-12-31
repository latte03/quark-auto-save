package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"qas-poc/quark"
)

type localDownloadSettings struct {
	Dir                  string
	Concurrency          int
	MinFreeGB            int64
	RateLimitMiBPS       float64
	Window               string
	Retries              int
	RetryIntervalSeconds int
	SameName             string
}

// LocalDownload reads the global download defaults from the config.
func (s *Store) LocalDownload() localDownloadSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return localDownloadFromConfig(s.cfg)
}

func (s *Store) InvalidDownloadPolicyFields() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return invalidLocalDownloadPolicyFields(s.cfg.Raw("local_download"))
}

func localDownloadFromConfig(cfg *quark.Config) localDownloadSettings {
	settings := localDownloadSettings{
		Concurrency:          2,
		MinFreeGB:            5,
		RateLimitMiBPS:       0,
		Retries:              0,
		RetryIntervalSeconds: 15,
		SameName:             "skip",
	}
	raw := cfg.Raw("local_download")
	if len(raw) == 0 {
		return settings
	}
	var stored struct {
		Dir                  string          `json:"dir"`
		Concurrency          int             `json:"concurrency"`
		MinFreeGB            *int64          `json:"min_free_gb"`
		RateLimitMiBPS       json.RawMessage `json:"rate_limit_mibps"`
		Window               json.RawMessage `json:"download_window"`
		Retries              json.RawMessage `json:"retries"`
		RetryIntervalSeconds json.RawMessage `json:"retry_interval_seconds"`
		SameName             json.RawMessage `json:"same_name"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return settings
	}
	settings.Dir = strings.TrimSpace(stored.Dir)
	if stored.Concurrency > 0 {
		settings.Concurrency = stored.Concurrency
	}
	// 缺省时沿用默认阈值；显式写 0 才表示不检查剩余空间。
	if stored.MinFreeGB != nil && *stored.MinFreeGB >= 0 {
		settings.MinFreeGB = *stored.MinFreeGB
	}
	if value, ok := parseStoredRate(stored.RateLimitMiBPS); ok {
		settings.RateLimitMiBPS = value
	}
	if value, err := parseDownloadWindowRaw(stored.Window); err == nil {
		settings.Window = value
	}
	if value, ok := parseStoredInt(stored.Retries, 0, 20); ok {
		settings.Retries = value
	}
	if value, ok := parseStoredInt(stored.RetryIntervalSeconds, 1, 600); ok {
		settings.RetryIntervalSeconds = value
	}
	if value, ok := parseStoredSameName(stored.SameName); ok {
		settings.SameName = value
	}
	return settings
}

func parseStoredRate(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var value float64
	if strings.TrimSpace(string(raw)) == "null" {
		return 0, false
	}
	if err := json.Unmarshal(raw, &value); err != nil || math.IsNaN(value) ||
		math.IsInf(value, 0) || value < 0 || value > 10000 {
		return 0, false
	}
	return value, true
}

func parseStoredInt(raw json.RawMessage, low, high int) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var number json.Number
	if err := decoder.Decode(&number); err != nil {
		return 0, false
	}
	value, err := strconv.Atoi(number.String())
	return value, err == nil && value >= low && value <= high
}

func parseStoredSameName(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return "", false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	if value != "skip" && value != "overwrite" && value != "keep" {
		return "", false
	}
	return value, true
}

func invalidLocalDownloadPolicyFields(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return []string{"local_download"}
	}
	var invalid []string
	if value, ok := fields["rate_limit_mibps"]; ok {
		if _, valid := parseStoredRate(value); !valid {
			invalid = append(invalid, "rate_limit_mibps")
		}
	}
	if value, ok := fields["download_window"]; ok {
		if _, err := parseDownloadWindowRaw(value); err != nil {
			invalid = append(invalid, "download_window")
		}
	}
	if value, ok := fields["retries"]; ok {
		if _, valid := parseStoredInt(value, 0, 20); !valid {
			invalid = append(invalid, "retries")
		}
	}
	if value, ok := fields["retry_interval_seconds"]; ok {
		if _, valid := parseStoredInt(value, 1, 600); !valid {
			invalid = append(invalid, "retry_interval_seconds")
		}
	}
	if value, ok := fields["same_name"]; ok {
		if _, valid := parseStoredSameName(value); !valid {
			invalid = append(invalid, "same_name")
		}
	}
	return invalid
}

func parseDownloadWindowRaw(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	if _, err := inDownloadWindow(value, time.Now()); err != nil {
		return "", err
	}
	return strings.TrimSpace(value), nil
}

// validateLocalDownloadPatch validates only fields supplied by the caller.
// Missing keys stay missing, so saving unrelated settings never materialises
// the new defaults into an old config file.
func validateLocalDownloadPatch(raw json.RawMessage) error {
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(raw, &patch); err != nil || patch == nil {
		return fmt.Errorf("local_download 必须是对象")
	}
	for key, value := range patch {
		switch key {
		case "rate_limit_mibps":
			var number float64
			if err := json.Unmarshal(value, &number); err != nil ||
				math.IsNaN(number) || math.IsInf(number, 0) ||
				number < 0 || number > 10000 {
				return fmt.Errorf("rate_limit_mibps 必须是 0–10000 的有限数字")
			}
		case "download_window":
			if _, err := parseDownloadWindowRaw(value); err != nil {
				return fmt.Errorf("download_window: %w", err)
			}
		case "retries":
			if _, ok := parseStoredInt(value, 0, 20); !ok {
				return fmt.Errorf("retries 必须是 0–20 的整数")
			}
		case "retry_interval_seconds":
			if _, ok := parseStoredInt(value, 1, 600); !ok {
				return fmt.Errorf("retry_interval_seconds 必须是 1–600 的整数")
			}
		case "same_name":
			if _, ok := parseStoredSameName(value); !ok {
				return fmt.Errorf("same_name 仅支持 skip、overwrite 或 keep")
			}
		}
	}
	return nil
}

func parseDownloadClock(value string) (int, error) {
	if len(value) != 5 || value[2] != ':' {
		return 0, fmt.Errorf("时段格式应为 HH:MM-HH:MM")
	}
	hour, hourErr := strconv.Atoi(value[:2])
	minute, minuteErr := strconv.Atoi(value[3:])
	if hourErr != nil || minuteErr != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, fmt.Errorf("时段格式应为 HH:MM-HH:MM")
	}
	return hour*60 + minute, nil
}

// inDownloadWindow implements a left-closed, right-open window in the supplied
// time's zone. Equal endpoints mean all day.
func inDownloadWindow(window string, now time.Time) (bool, error) {
	window = strings.TrimSpace(window)
	if window == "" {
		return true, nil
	}
	parts := strings.Split(window, "-")
	if len(parts) != 2 {
		return false, fmt.Errorf("时段格式应为 HH:MM-HH:MM")
	}
	start, err := parseDownloadClock(parts[0])
	if err != nil {
		return false, err
	}
	end, err := parseDownloadClock(parts[1])
	if err != nil {
		return false, err
	}
	if start == end {
		return true, nil
	}
	current := now.Hour()*60 + now.Minute()
	if start < end {
		return current >= start && current < end, nil
	}
	return current >= start || current < end, nil
}

func downloadTimezoneLabel(now time.Time) string {
	name, offset := now.Zone()
	if name == "" || name == "Local" {
		name = "Local"
	}
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s (UTC%s%02d:%02d)", name, sign, offset/3600, (offset%3600)/60)
}

func freeBytes(path string) uint64 {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize)
}

type localDirCheck struct {
	OK        bool   `json:"ok"`
	Writable  bool   `json:"writable"`
	FreeBytes uint64 `json:"free_bytes"`
	Message   string `json:"message"`
}

// handleLocalValidate checks a NAS directory for the built-in downloader:
// it must live under /vol and the QAS process must be able to create files.
func (s *Server) handleLocalValidate(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	path := filepath.Clean(strings.TrimSpace(request.Path))
	check := localDirCheck{}
	if message := validateLocalRoot(path); message != "" {
		check.Message = message
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": check})
		return
	}
	if message := checkStorageMounted(path); message != "" {
		check.Message = message
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": check})
		return
	}
	check = checkLocalDir(path)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": check})
}

type localDirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// handleLocalBrowse lists subdirectories below the administrator-approved
// roots so the UI can pick a child folder without re-authorising it.
func (s *Server) handleLocalBrowse(w http.ResponseWriter, r *http.Request) {
	data, err := trimCall(r.Context(), "trim.file.getSharedAccessibleFolders", map[string]any{})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var authorized struct {
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal(data, &authorized); err != nil {
		writeError(w, http.StatusBadGateway, "解析授权目录失败")
		return
	}
	roots := make([]string, 0, len(authorized.Paths))
	for _, item := range authorized.Paths {
		cleaned := filepath.Clean(strings.TrimSpace(item))
		if cleaned == "" || cleaned == "." {
			continue
		}
		// 授权根目录自身也可能是指向别处的软链，先解析成真实路径再比对。
		if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
			cleaned = resolved
		}
		roots = append(roots, cleaned)
	}
	sort.Strings(roots)

	response := map[string]any{
		"roots":  roots,
		"path":   "",
		"parent": "",
		"dirs":   []localDirEntry{},
	}
	requested := strings.TrimSpace(r.URL.Query().Get("path"))
	if requested == "" {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": response})
		return
	}
	clean := filepath.Clean(requested)
	// 按真实路径判定归属：授权目录内的软链不能把浏览带出授权范围。
	resolved, root, ok := resolveAuthorizedPath(clean, roots)
	if !ok {
		writeError(w, http.StatusBadRequest, "只能浏览已授权目录")
		return
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("读取目录失败: %v", err))
		return
	}
	dirs := make([]localDirEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirs = append(dirs, localDirEntry{Name: entry.Name(), Path: filepath.Join(resolved, entry.Name())})
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name < dirs[j].Name })
	parent := ""
	if resolved != root {
		parent = filepath.Dir(resolved)
	}
	response["path"] = resolved
	response["parent"] = parent
	response["dirs"] = dirs
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": response})
}

func matchAuthorizedRoot(path string, roots []string) string {
	for _, root := range roots {
		if path == root || strings.HasPrefix(path, root+string(os.PathSeparator)) {
			return root
		}
	}
	return ""
}

// resolveAuthorizedPath resolves path through any symlinks and reports the
// real path plus the authorized root it lands in.
func resolveAuthorizedPath(path string, roots []string) (string, string, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", false
	}
	root := matchAuthorizedRoot(resolved, roots)
	if root == "" {
		return "", "", false
	}
	return resolved, root, true
}

func validateLocalRoot(path string) string {
	if path == "" || path == "." {
		return "请选择或填写下载目录"
	}
	if !filepath.IsAbs(path) {
		return "请填写绝对路径，例如 /vol1/1000/Media"
	}
	if path == "/" {
		return "不能使用根目录"
	}
	if !strings.HasPrefix(path, "/vol") {
		return "目录必须位于 /vol1、/vol2 等存储空间下"
	}
	lower := strings.ToLower(path)
	for _, blocked := range []string{"/@appcenter", "/@appconf", "/@appdata", "/@apphome", "/@apptemp"} {
		if strings.Contains(lower, blocked) {
			return "不能选择应用系统目录"
		}
	}
	return ""
}

// localRootValidator is indirected so tests can loosen the fnOS storage-space
// rule and download into a temp directory.
var localRootValidator = validateLocalRoot

func checkLocalDir(path string) localDirCheck {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return localDirCheck{Message: "目录不存在"}
		}
		return localDirCheck{Message: fmt.Sprintf("读取目录失败: %v", err)}
	}
	if !info.IsDir() {
		return localDirCheck{Message: "目标不是目录"}
	}
	probe := filepath.Join(path, fmt.Sprintf(".qas-write-%d", time.Now().UnixNano()))
	file, err := os.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return localDirCheck{Message: fmt.Sprintf("目录不可写: %v", err)}
	}
	_, writeErr := file.WriteString("ok")
	closeErr := file.Close()
	_ = os.Remove(probe)
	if writeErr != nil || closeErr != nil {
		return localDirCheck{Message: "目录不可写"}
	}

	check := localDirCheck{OK: true, Writable: true}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err == nil {
		check.FreeBytes = uint64(stat.Bavail) * uint64(stat.Bsize)
	}
	return check
}
