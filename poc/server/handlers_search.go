package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"qas-poc/notify"
	"qas-poc/source"
)

// ---------- search ----------

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	// kw 是 pansou 的写法、keyword 是 QAS 的老写法；两者同义，同时给时取 keyword。
	keyword := strings.TrimSpace(values.Get("keyword"))
	if keyword == "" {
		keyword = strings.TrimSpace(values.Get("kw"))
	}
	if keyword == "" {
		writeError(w, http.StatusBadRequest, "搜索关键词不能为空")
		return
	}
	options := s.store.Sources()
	cloudConfigured := options.CloudSaver.Enable && len(options.CloudSaver.Endpoints()) > 0
	cloudReady := cloudConfigured &&
		(strings.TrimSpace(options.CloudSaver.Token) != "" ||
			(strings.TrimSpace(options.CloudSaver.Username) != "" && strings.TrimSpace(options.CloudSaver.Password) != ""))
	// panMode = 这次搜索实际该用的 pansou 后端：embedded / remote / ""
	// （空 = 没有可用后端）。auto 是内置优先，内置 Init 失败才降级远程；
	// mode=remote 才是"只用远程"，mode=embedded 失败则报错而不是换源。
	panMode := s.resolvePansouMode(options.PanSou)
	panReady := options.PanSou.Enable && panMode != ""
	xiagebaReady := options.Xiageba.Enable
	if !cloudReady && !panReady && !xiagebaReady {
		switch {
		case cloudConfigured:
			writeError(w, http.StatusBadRequest, "CloudSaver 缺少账号密码或 Token，请到「设置 → 搜索源」补全")
		case options.CloudSaver.Enable || options.PanSou.Enable:
			if options.PanSou.Enable && panMode == "" {
				// 已启用 PanSou 但没有可用后端：按 mode 给出可执行的下一步，
				// 而不是笼统的"配置不完整"。
				if _, initErr := s.pansouStatus(); initErr != nil {
					if options.PanSou.ModeOrDefault() == source.PanSouModeEmbedded {
						writeError(w, http.StatusBadRequest, fmt.Sprintf(
							"内置 PanSou 不可用（%v）；mode=embedded 只使用内置：请修复内置配置后重启，或把 mode 改成 remote 走远程实例", initErr))
					} else {
						writeError(w, http.StatusBadRequest, fmt.Sprintf(
							"内置 PanSou 不可用（%v），且未配置远程实例；请到「设置 → 搜索源」填写远程实例（auto 会降级），或重启控制台重试", initErr))
					}
					return
				}
				if options.PanSou.ModeOrDefault() == source.PanSouModeRemote {
					writeError(w, http.StatusBadRequest, "mode=remote 但未配置远程实例，请到「设置 → 搜索源」填写 server 或 servers")
					return
				}
			}
			writeError(w, http.StatusBadRequest, "搜索源已启用但配置不完整，请到「设置 → 搜索源」补全")
		default:
			writeError(w, http.StatusBadRequest, "未配置搜索源，请先到「设置 → 搜索源」启用 PanSou、CloudSaver 或下歌吧")
		}
		return
	}
	var skipped []string
	if options.CloudSaver.Enable && !cloudReady {
		skipped = append(skipped, "CloudSaver 配置不完整，已跳过")
	}
	options.CloudSaver.Enable = cloudReady
	options.PanSou.Enable = panReady
	options.Xiageba.Enable = xiagebaReady
	options.HTTP = s.http

	// 检索参数全部可选：不传时与旧的 /api/search 行为完全一致。
	// kw 别名、src、conc 只影响 pansou（内置走 bridge 的 Query，远程透传给上游）。
	query := source.QueryFromValues(values)
	var results []source.Result
	var messages []string
	if panReady && panMode == source.PanSouModeEmbedded {
		// 内置路径：pansou 由 bridge 直调，CloudSaver 仍走 source；
		// 两路结果在 searchEmbedded 里用 source.MergeResults 合并成同一形状。
		results, messages = s.searchEmbedded(r.Context(), keyword, query, options, cloudReady || xiagebaReady)
	} else {
		var token string
		results, messages, token = source.SearchContext(r.Context(), keyword, query, options)
		s.persistSourceToken(token)
	}
	messages = append(skipped, messages...)
	if results == nil {
		results = []source.Result{}
	}
	if messages == nil {
		messages = []string{}
	}

	// verify 过滤发生在所有缓存之后（pansou 两级缓存 + source 单飞缓存），
	// 所以它既不影响缓存键，也不会因为打开校验而多打一次上游。
	verified := verifyOutcome{Results: results, Available: s.verifyAvailable(options.PanSou) || xiagebaReady}
	if query.Verify {
		verified = s.filterVerifiedResults(r.Context(), options.PanSou, results, xiagebaReady)
	}
	effectiveMode := ""
	if panReady {
		effectiveMode = panMode
	}
	data := map[string]any{
		"keyword":          keyword,
		"results":          verified.Results,
		"messages":         messages,
		"filtered":         verified.Filtered,
		"verify":           query.Verify && verified.Available,
		"verify_available": verified.Available,
		// mode 只用于展示：这条搜索实际走的是内置 bridge 还是远程实例。
		"mode": effectiveMode,
	}
	if verified.Note != "" {
		// 退化提示单独放一个字段：老客户端把 messages 当错误展示，不该被这条提示污染。
		data["verify_note"] = verified.Note
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
}

// ---------- sign & notify ----------

func (s *Server) handleSign(w http.ResponseWriter, r *http.Request) {
	if len(s.store.Cookies()) == 0 {
		writeError(w, http.StatusBadRequest, "未配置 Cookie，请先在设置中填写")
		return
	}
	run, err := s.startRun(runSpec{Label: "签到", Write: true, SignOnly: true})
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "run_id": run.ID})
}

func (s *Server) handleNotifyTest(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	_ = decodeJSON(r, &request)
	if strings.TrimSpace(request.Title) == "" {
		request.Title = "【夸克自动转存】"
	}
	if strings.TrimSpace(request.Content) == "" {
		request.Content = "通知测试\n\n" + time.Now().Format("2006-01-02 15:04:05")
	}

	cfg := s.store.Push()
	if len(notify.Channels(cfg)) == 0 {
		writeError(w, http.StatusBadRequest, "未配置推送渠道")
		return
	}
	var log strings.Builder
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	results := notify.New(&log).Send(ctx, cfg, request.Title, request.Content)

	channels := make([]map[string]any, 0, len(results))
	for _, result := range results {
		item := map[string]any{"channel": result.Channel, "ok": result.Err == nil}
		if result.Err != nil {
			item["error"] = result.Err.Error()
		}
		channels = append(channels, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"channels": channels,
			"log":      log.String(),
		},
	})
}
