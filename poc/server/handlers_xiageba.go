package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"qas-poc/source"
)

func (s *Server) xiagebaConfig() (source.XiagebaConfig, bool) {
	cfg := s.store.Sources().Xiageba
	return cfg, cfg.Enable
}

// handleSearchResolve resolves an opaque search result id into a validated
// share URL. Callers cannot pass arbitrary URLs: source and id go through the
// fixed provider implementation and the returned host is checked there.
func (s *Server) handleSearchResolve(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Source   string `json:"source"`
		ResultID string `json:"result_id"`
		DiskType string `json:"disk_type"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式错误")
		return
	}
	if sourceName := strings.ToLower(strings.TrimSpace(request.Source)); sourceName != "" && sourceName != "xiageba" {
		writeError(w, http.StatusBadRequest, "暂只支持解析下歌吧搜索结果")
		return
	}
	if strings.TrimSpace(request.ResultID) == "" {
		writeError(w, http.StatusBadRequest, "result_id 不能为空")
		return
	}
	cfg := s.store.Sources().Xiageba
	if !cfg.Enable {
		writeError(w, http.StatusBadRequest, "下歌吧搜索源未启用，请先到「设置 → 搜索源」开启")
		return
	}
	resolved, err := source.ResolveXiageba(r.Context(), cfg, request.ResultID, request.DiskType, s.http)
	if err != nil {
		writeXiagebaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"source":    "xiageba",
			"source_id": request.ResultID,
			"result_id": request.ResultID,
			"shareurl":  resolved.ShareURL,
			"disk_type": resolved.DiskType,
			"password":  resolved.Password,
		},
	})
}

func (s *Server) handleDiscoveryDouban(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.xiagebaConfig()
	if !ok {
		writeError(w, http.StatusBadRequest, "下歌吧搜索源未启用，请先到「设置 → 搜索源」开启")
		return
	}
	query := url.Values{}
	for _, key := range []string{"categoryId", "page", "filters"} {
		if value := strings.TrimSpace(r.URL.Query().Get(key)); value != "" {
			query.Set(key, value)
		}
	}
	s.writeDiscovery(w, r, cfg, "/api/home/douban", query)
}

func (s *Server) handleDiscoveryBangumi(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.xiagebaConfig()
	if !ok {
		writeError(w, http.StatusBadRequest, "下歌吧搜索源未启用，请先到「设置 → 搜索源」开启")
		return
	}
	s.writeDiscovery(w, r, cfg, "/api/home/bangumi", nil)
}

func (s *Server) handleDiscoveryCategories(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.xiagebaConfig()
	if !ok {
		writeError(w, http.StatusBadRequest, "下歌吧搜索源未启用，请先到「设置 → 搜索源」开启")
		return
	}
	s.writeDiscovery(w, r, cfg, "/api/category", url.Values{"withLatest": {"true"}})
}

func (s *Server) writeDiscovery(
	w http.ResponseWriter,
	r *http.Request,
	cfg source.XiagebaConfig,
	endpoint string,
	query url.Values,
) {
	raw, err := source.FetchXiagebaDiscoveryJSON(r.Context(), cfg, endpoint, query, s.http)
	if err != nil {
		writeXiagebaError(w, err)
		return
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		writeError(w, http.StatusBadGateway, "下歌吧发现页响应解析失败")
		return
	}
	rewriteDiscoveryImages(value, cfg.ServerOrDefault())
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": value})
}

func rewriteDiscoveryImages(value any, base string) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if raw, ok := child.(string); ok && (key == "vod_pic" || key == "image") {
				typed[key] = xiagebaImageURL(raw, base)
				continue
			}
			rewriteDiscoveryImages(child, base)
		}
	case []any:
		for _, child := range typed {
			rewriteDiscoveryImages(child, base)
		}
	}
}

func xiagebaImageURL(raw, base string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if !parsed.IsAbs() {
		absolute, err := url.Parse(base + "/")
		if err != nil {
			return raw
		}
		parsed = absolute.ResolveReference(parsed)
	}
	host := strings.ToLower(parsed.Hostname())
	referer := ""
	switch {
	case strings.HasSuffix(host, ".doubanio.com"):
		referer = "https://m.douban.com"
	case strings.HasSuffix(host, ".iqiyipic.com"):
		referer = "https://www.iqiyi.com"
	case host == "bgmimg.anibt.net":
	default:
		return parsed.String()
	}
	proxy := base + "/api/image-proxy?url=" + url.QueryEscape(parsed.String())
	if referer != "" {
		proxy += "&referer=" + url.QueryEscape(referer)
	}
	return proxy
}

func writeXiagebaError(w http.ResponseWriter, err error) {
	var typed *source.XiagebaError
	if !errors.As(err, &typed) {
		writeError(w, http.StatusBadGateway, "下歌吧请求失败："+err.Error())
		return
	}
	status := typed.Status
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	body := map[string]any{
		"success": false,
		"message": typed.Error(),
	}
	if typed.RetryAfter > 0 {
		body["data"] = map[string]any{"retry_after": typed.RetryAfter}
	}
	writeJSON(w, status, body)
}
