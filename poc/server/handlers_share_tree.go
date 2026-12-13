package server

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"

	"qas-poc/quark"
)

// ---------- share exploration (P1-4) ----------
//
// /api/share/tree and /api/share/summary resolve the same target (share link
// plus at most one navigation hint) and then walk the share with GetDetail.
// Depth and node budgets keep one request from turning a huge share into
// hundreds of upstream pages: both endpoints cap depth at 3 and report
// truncated instead of pretending the walk was complete.

const (
	maxShareWalkDepth = 3
	defaultTreeDepth  = 1
	maxShareWalkNodes = 2000
)

// errSharePath marks a subpath the caller got wrong (unknown directory). The
// handler answers 404 for it instead of blaming the upstream with 502.
type errSharePath struct{ message string }

func (e *errSharePath) Error() string { return e.message }

func sharePathError(format string, args ...any) error {
	return &errSharePath{message: fmt.Sprintf(format, args...)}
}

// shareTargetRequest is the request shape shared by tree and summary. subpath,
// pdir_fid and startfid all point at the same thing, so at most one of them may
// win: a conflict is reported, never guessed.
type shareTargetRequest struct {
	ShareURL string `json:"shareurl"`
	SubPath  string `json:"subpath"`
	PdirFID  string `json:"pdir_fid"`
	StartFID string `json:"startfid"`
}

// shareTarget is the resolved starting point of a share walk: a fid plus the
// name segments still to be walked below it.
type shareTarget struct {
	ref   quark.ShareRef
	fid   string
	names []string
}

// reFIDShape keeps a bare subpath from being mistaken for a fid: Quark fids are
// long alphanumeric ids, while a subpath is usually a directory name.
var reFIDShape = regexp.MustCompile(`^[0-9A-Za-z]{16,64}$`)

// resolveShareTarget merges the ways to point at a share directory. Only one
// source may name a fid; two different fids are a 400, not a coin flip.
func resolveShareTarget(request shareTargetRequest) (shareTarget, error) {
	raw := strings.TrimSpace(request.ShareURL)
	if raw == "" {
		return shareTarget{}, errors.New("缺少分享链接")
	}
	ref, err := quark.ExtractShareURL(raw)
	if err != nil {
		return shareTarget{}, errors.New("分享链接格式无效")
	}

	type candidate struct {
		label string
		fid   string
		names []string
	}
	var candidates []candidate
	// The link's own #/list/share/<fid>-<name> path names one directory; its
	// trailing name is descriptive, so the walk starts at the fid itself.
	if len(ref.Paths) > 0 {
		candidates = append(candidates, candidate{label: "链接子路径", fid: ref.Paths[len(ref.Paths)-1].FID})
	}
	if sub := strings.TrimSpace(request.SubPath); sub != "" {
		fid, names, err := parseShareSubPath(sub)
		if err != nil {
			return shareTarget{}, err
		}
		candidates = append(candidates, candidate{label: "subpath", fid: fid, names: names})
	}
	for _, item := range []struct{ label, fid string }{
		{"pdir_fid", request.PdirFID},
		{"startfid", request.StartFID},
	} {
		fid := strings.TrimSpace(item.fid)
		if fid == "" {
			continue
		}
		if !validFID(fid) {
			return shareTarget{}, fmt.Errorf("%s 格式无效", item.label)
		}
		candidates = append(candidates, candidate{label: item.label, fid: fid})
	}

	fid, fidLabel := "", ""
	for _, item := range candidates {
		// "0" means "not specified" (the share root), not a competing answer.
		if item.fid == "" || item.fid == "0" {
			continue
		}
		if fid == "" {
			fid, fidLabel = item.fid, item.label
			continue
		}
		if item.fid != fid {
			return shareTarget{}, fmt.Errorf("%s 与 %s 冲突（%s ≠ %s），请只保留一个位置来源", fidLabel, item.label, fid, item.fid)
		}
	}

	var names []string
	for _, item := range candidates {
		if len(item.names) == 0 {
			continue
		}
		if len(names) == 0 {
			names = item.names
			continue
		}
		if strings.Join(item.names, "/") != strings.Join(names, "/") {
			return shareTarget{}, errors.New("多个位置来源给出了不同的子目录，请只保留一个位置来源")
		}
	}
	return shareTarget{ref: ref, fid: fid, names: names}, nil
}

// parseShareSubPath accepts the shapes a caller may send as a subpath: a
// #/list/share/<fid>-<name>/... fragment, a bare fid, or a name path such as
// "/剧集/Season 1".
func parseShareSubPath(raw string) (string, []string, error) {
	sub := strings.TrimSpace(raw)
	if sub == "" {
		return "", nil, nil
	}
	if paths := quark.ParseSharePath(sub); len(paths) > 0 {
		return paths[len(paths)-1].FID, []string{}, nil
	}
	if reFIDShape.MatchString(sub) && validFID(sub) {
		return sub, []string{}, nil
	}
	names := make([]string, 0, 4)
	for _, segment := range strings.Split(strings.Trim(sub, "/"), "/") {
		segment = strings.TrimSpace(segment)
		switch segment {
		case "", ".", "..":
			continue
		}
		names = append(names, segment)
	}
	if len(names) == 0 {
		return "", nil, errors.New("subpath 无效")
	}
	return "", names, nil
}

// resolveShareDir walks the remaining name segments one directory at a time,
// starting from fid. Each hop lists the share directory it lands in.
func resolveShareDir(client *quark.Client, pwdID, stoken, fid string, names []string) (string, error) {
	current := fid
	if current == "" {
		current = "0"
	}
	for _, name := range names {
		detail, err := client.GetDetail(pwdID, stoken, current, 0, 0)
		if err != nil {
			return "", err
		}
		next := ""
		for _, entry := range detail.List {
			if entry.Dir && entry.FileName == name && entry.FID != "" {
				next = entry.FID
				break
			}
		}
		if next == "" {
			return "", sharePathError("子目录不存在：%s", name)
		}
		current = next
	}
	return current, nil
}

func writeShareWalkError(w http.ResponseWriter, err error) {
	var pathErr *errSharePath
	if errors.As(err, &pathErr) {
		writeError(w, http.StatusNotFound, pathErr.Error())
		return
	}
	writeError(w, http.StatusBadGateway, apiMessage(err))
}

// ---------- tree ----------

type shareTreeNode struct {
	Name      string           `json:"name"`
	FID       string           `json:"fid"`
	IsDir     bool             `json:"is_dir"`
	Size      int64            `json:"size"`
	Truncated bool             `json:"truncated,omitempty"`
	Children  []*shareTreeNode `json:"children,omitempty"`
}

type shareTreeWalk struct {
	client    *quark.Client
	pwdID     string
	stoken    string
	depth     int
	nodes     int
	truncated bool
	logf      func(string, ...any)
}

// fill appends entries as children of parent and, while the requested depth
// allows, expands the directories among them. Running out of nodes marks the
// parent truncated: the tree is a sample, and the caller must know.
func (w *shareTreeWalk) fill(parent *shareTreeNode, entries []quark.ShareFile, level int) {
	for _, entry := range entries {
		if w.nodes >= maxShareWalkNodes {
			parent.Truncated = true
			w.truncated = true
			return
		}
		node := &shareTreeNode{Name: entry.FileName, FID: entry.FID, IsDir: entry.Dir, Size: entry.Size}
		parent.Children = append(parent.Children, node)
		w.nodes++
		if !entry.Dir || level >= w.depth || entry.FID == "" {
			continue
		}
		detail, err := w.client.GetDetail(w.pwdID, w.stoken, entry.FID, 0, 0)
		if err != nil {
			// One unreadable branch must not throw away the rest of the tree.
			node.Truncated = true
			w.truncated = true
			w.logf("⚠ 分享目录展开失败 %s（fid=%s）：%v", entry.FileName, entry.FID, err)
			continue
		}
		w.fill(node, detail.List, level+1)
	}
}

func (s *Server) handleShareTree(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ShareURL string `json:"shareurl"`
		SubPath  string `json:"subpath"`
		PdirFID  string `json:"pdir_fid"`
		StartFID string `json:"startfid"`
		Depth    int    `json:"depth"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	depth := request.Depth
	if depth == 0 {
		depth = defaultTreeDepth
	}
	if depth < 0 || depth > maxShareWalkDepth {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("depth 超出范围：只支持 1-%d", maxShareWalkDepth))
		return
	}
	target, err := resolveShareTarget(shareTargetRequest{
		ShareURL: request.ShareURL,
		SubPath:  request.SubPath,
		PdirFID:  request.PdirFID,
		StartFID: request.StartFID,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	client, err := s.client()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	stoken, err := client.GetStoken(target.ref.PwdID, target.ref.Passcode)
	if err != nil {
		writeError(w, http.StatusBadGateway, apiMessage(err))
		return
	}
	dirFID, err := resolveShareDir(client, target.ref.PwdID, stoken.Stoken, target.fid, target.names)
	if err != nil {
		writeShareWalkError(w, err)
		return
	}
	detail, err := client.GetDetail(target.ref.PwdID, stoken.Stoken, dirFID, 0, 0)
	if err != nil {
		writeError(w, http.StatusBadGateway, apiMessage(err))
		return
	}
	title := detail.Title
	if title == "" {
		title = stoken.Title
	}
	if title == "" {
		title = strings.Join(target.names, "/")
	}
	walk := &shareTreeWalk{
		client: client,
		pwdID:  target.ref.PwdID,
		stoken: stoken.Stoken,
		depth:  depth,
		nodes:  1,
		logf:   s.logger.Printf,
	}
	root := &shareTreeNode{Name: title, FID: dirFID, IsDir: true}
	walk.fill(root, detail.List, 1)
	if walk.truncated {
		s.logger.Printf("⚠ 分享树超过 %d 个节点上限，已标注 truncated：%s", maxShareWalkNodes, target.ref.PwdID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"title":     title,
			"fid":       dirFID,
			"depth":     depth,
			"nodes":     walk.nodes,
			"truncated": walk.truncated,
			"tree":      root,
		},
	})
}

// ---------- summary ----------

type shareLeaf struct {
	Path string
	Size int64
}

// collectShareLeaves walks the directories below entries and returns files and
// directory names relative to the summary root. Unreadable branches are
// reported as warnings and the walk continues; running out of the node budget
// sets truncated.
func (s *Server) collectShareLeaves(client *quark.Client, pwdID, stoken string, entries []quark.ShareFile) (leaves []shareLeaf, dirs []string, truncated bool, warnings []string) {
	leaves = []shareLeaf{}
	dirs = []string{}
	warnings = []string{}
	type pendingDir struct {
		prefix string
		fid    string
		level  int
	}
	queue := []pendingDir{}
	nodes := 0
	fill := func(list []quark.ShareFile, prefix string, level int) {
		for _, entry := range list {
			if nodes >= maxShareWalkNodes {
				truncated = true
				return
			}
			nodes++
			rel := entry.FileName
			if prefix != "" {
				rel = prefix + "/" + entry.FileName
			}
			if entry.Dir {
				dirs = append(dirs, rel)
				if level < maxShareWalkDepth && entry.FID != "" {
					queue = append(queue, pendingDir{prefix: rel, fid: entry.FID, level: level + 1})
				}
				continue
			}
			leaves = append(leaves, shareLeaf{Path: rel, Size: entry.Size})
		}
	}
	fill(entries, "", 1)
	for index := 0; index < len(queue) && !truncated; index++ {
		item := queue[index]
		detail, err := client.GetDetail(pwdID, stoken, item.fid, 0, 0)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("读取子目录失败：%s（%s）", item.prefix, apiMessage(err)))
			continue
		}
		fill(detail.List, item.prefix, item.level)
	}
	sort.Strings(dirs)
	return leaves, dirs, truncated, warnings
}

var (
	// Junk is limited to things that are never media: system files, shortcuts,
	// web stubs and files advertising other channels.
	reJunkShareFile = regexp.MustCompile(`(?i)^(?:\.DS_Store|Thumbs\.db|desktop\.ini|\._[^/]*|.*\.(?:url|lnk|html?|torrent|db|tmp|bak|ini|log))$`)
	reJunkKeyword   = regexp.MustCompile(`(?i)公众号|更多资源|最新地址|免费下载|加群|微信|QQ群|广告`)
)

// parseEpisode sums a share up with the same episode rule the pipeline's
// episodes filter uses (quark.ParseEpisode), so "第 11 集" means the same number
// on both sides. The summary keeps its own call shape for its tests.
func parseEpisode(name string) (int, bool) { return quark.ParseEpisode(name) }

func isJunkShareFile(rel string) bool {
	name := path.Base(rel)
	return reJunkShareFile.MatchString(name) || reJunkKeyword.MatchString(name)
}

type sizeDistribution struct {
	Min    int64 `json:"min"`
	Median int64 `json:"median"`
	Max    int64 `json:"max"`
	Total  int64 `json:"total"`
	Count  int   `json:"count"`
}

func summarizeSizes(sizes []int64) sizeDistribution {
	out := sizeDistribution{Count: len(sizes)}
	if len(sizes) == 0 {
		return out
	}
	sort.Slice(sizes, func(i, j int) bool { return sizes[i] < sizes[j] })
	out.Min = sizes[0]
	out.Max = sizes[len(sizes)-1]
	for _, size := range sizes {
		out.Total += size
	}
	mid := len(sizes) / 2
	if len(sizes)%2 == 1 {
		out.Median = sizes[mid]
	} else {
		out.Median = (sizes[mid-1] + sizes[mid]) / 2
	}
	return out
}

func (s *Server) handleShareSummary(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ShareURL string `json:"shareurl"`
		SubPath  string `json:"subpath"`
		PdirFID  string `json:"pdir_fid"`
		StartFID string `json:"startfid"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	target, err := resolveShareTarget(shareTargetRequest{
		ShareURL: request.ShareURL,
		SubPath:  request.SubPath,
		PdirFID:  request.PdirFID,
		StartFID: request.StartFID,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	client, err := s.client()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	stoken, err := client.GetStoken(target.ref.PwdID, target.ref.Passcode)
	if err != nil {
		writeError(w, http.StatusBadGateway, apiMessage(err))
		return
	}
	dirFID, err := resolveShareDir(client, target.ref.PwdID, stoken.Stoken, target.fid, target.names)
	if err != nil {
		writeShareWalkError(w, err)
		return
	}
	detail, err := client.GetDetail(target.ref.PwdID, stoken.Stoken, dirFID, 0, 0)
	if err != nil {
		writeError(w, http.StatusBadGateway, apiMessage(err))
		return
	}
	title := detail.Title
	if title == "" {
		title = stoken.Title
	}

	segments := append([]string{}, target.names...)
	entries := detail.List
	walkFID := dirFID
	// A share whose root holds a single folder is the common shape; look
	// inside it the way /api/share/detail does and report the path landed on.
	if len(segments) == 0 && len(entries) == 1 && entries[0].Dir && entries[0].FID != "" {
		drilledFID := entries[0].FID
		drilledName := entries[0].FileName
		nested, err := client.GetDetail(target.ref.PwdID, stoken.Stoken, drilledFID, 0, 0)
		if err != nil {
			writeError(w, http.StatusBadGateway, apiMessage(err))
			return
		}
		if len(nested.List) > 0 {
			entries = nested.List
			walkFID = drilledFID
			segments = append(segments, drilledName)
		}
	}
	basePath := strings.Join(segments, "/")
	leaves, dirs, truncated, warnings := s.collectShareLeaves(client, target.ref.PwdID, stoken.Stoken, entries)

	episodeFiles := []shareLeaf{}
	junkFiles := []string{}
	archives := []string{}
	episodesByDir := map[string]map[int]bool{}
	for _, leaf := range leaves {
		// reArchiveFile is the same archive rule the download collector uses
		// (download_collect.go), so both sides agree on what a carrier is.
		isArchive := reArchiveFile.MatchString(leaf.Path)
		if isArchive {
			archives = append(archives, leaf.Path)
		}
		if isJunkShareFile(leaf.Path) {
			junkFiles = append(junkFiles, leaf.Path)
		}
		// An archive is a carrier, not an episode: the same rule the download
		// collector applies before queueing.
		if isArchive {
			continue
		}
		episode, ok := parseEpisode(path.Base(leaf.Path))
		if !ok {
			continue
		}
		episodeFiles = append(episodeFiles, leaf)
		group := path.Dir(leaf.Path)
		if group == "." {
			group = ""
		}
		if episodesByDir[group] == nil {
			episodesByDir[group] = map[int]bool{}
		}
		episodesByDir[group][episode] = true
	}

	missing := []int{}
	seenMissing := map[int]bool{}
	for _, set := range episodesByDir {
		low, high, first := 0, 0, true
		for episode := range set {
			if first || episode < low {
				low = episode
			}
			if first || episode > high {
				high = episode
			}
			first = false
		}
		for episode := low; episode <= high; episode++ {
			if !set[episode] {
				seenMissing[episode] = true
			}
		}
	}
	for episode := range seenMissing {
		missing = append(missing, episode)
	}
	sort.Ints(missing)
	sort.Strings(junkFiles)
	sort.Strings(archives)

	sizes := make([]int64, 0, len(leaves))
	for _, leaf := range episodeFiles {
		sizes = append(sizes, leaf.Size)
	}
	basis := "episodes"
	if len(episodeFiles) == 0 {
		basis = "files"
		sizes = sizes[:0]
		for _, leaf := range leaves {
			sizes = append(sizes, leaf.Size)
		}
	}
	distribution := summarizeSizes(sizes)

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"title":             title,
			"fid":               walkFID,
			"path":              "/" + basePath,
			"file_count":        len(leaves),
			"episode_count":     len(episodeFiles),
			"missing_episodes":  missing,
			"size_distribution": distribution,
			"size_basis":        basis,
			"has_archive":       len(archives) > 0,
			"archives":          archives,
			"junk_files":        junkFiles,
			"dirs":              dirs,
			"truncated":         truncated,
			"warnings":          warnings,
		},
	})
}
