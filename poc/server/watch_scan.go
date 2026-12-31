package server

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"qas-poc/quark"
	"qas-poc/source"
)

type watchFile = quark.WatchFile

type watchLimits struct {
	Depth    int
	Dirs     int
	Nodes    int
	Files    int
	Requests int
	Pages    int
}

var shareWatchLimits = watchLimits{Depth: 4, Dirs: 200, Nodes: 2000, Files: 600, Requests: 300, Pages: 12}
var cloudWatchLimits = watchLimits{Depth: 4, Dirs: 1000, Nodes: 5000, Files: 5000, Requests: 1500, Pages: 100}

type watchPendingDir struct {
	fid    string
	prefix string
	depth  int
}

func walkShareFiles(client *quark.Client, pwdID, stoken string, limits watchLimits) ([]watchFile, bool, []string, error) {
	return walkShareFilesFrom(client, pwdID, stoken, "0", limits)
}

func walkShareFilesFrom(client *quark.Client, pwdID, stoken, startFID string, limits watchLimits) ([]watchFile, bool, []string, error) {
	if client == nil {
		return nil, true, nil, fmt.Errorf("下载客户端未配置")
	}
	if strings.TrimSpace(startFID) == "" {
		startFID = "0"
	}
	queue := []watchPendingDir{{fid: startFID}}
	var files []watchFile
	var warnings []string
	requests, dirs, nodes := 0, 0, 0
	truncated := false
	for len(queue) > 0 && !truncated {
		current := queue[0]
		queue = queue[1:]
		dirs++
		if dirs > limits.Dirs || current.depth > limits.Depth {
			truncated = true
			warnings = append(warnings, "分享目录或深度超过上限")
			break
		}
		seen := 0
		exhausted := false
		for page := 1; page <= limits.Pages; page++ {
			if requests >= limits.Requests {
				truncated = true
				warnings = append(warnings, "分享读取请求超过上限")
				break
			}
			requests++
			list, total, err := client.GetDetailPage(pwdID, stoken, current.fid, page, 50)
			if err != nil {
				truncated = true
				return files, true, warnings, err
			}
			if len(list) == 0 {
				exhausted = true
				break
			}
			for _, entry := range list {
				nodes++
				if nodes > limits.Nodes {
					truncated = true
					warnings = append(warnings, "分享节点超过上限")
					break
				}
				seen++
				rel := entry.FileName
				if current.prefix != "" {
					rel = current.prefix + "/" + entry.FileName
				}
				if isJunkShareFile(rel) {
					continue
				}
				if entry.Dir {
					if current.depth >= limits.Depth || entry.FID == "" {
						truncated = true
						warnings = append(warnings, "分享子目录无法完整遍历："+rel)
						break
					}
					queue = append(queue, watchPendingDir{
						fid: entry.FID, prefix: rel, depth: current.depth + 1,
					})
					continue
				}
				if len(files) >= limits.Files {
					truncated = true
					warnings = append(warnings, "分享文件数超过上限")
					break
				}
				if entry.FID == "" || entry.FileName == "" {
					continue
				}
				files = append(files, watchFile{
					FID: entry.FID, Token: entry.ShareFIDToken,
					Name: entry.FileName, RelPath: rel,
					ParentFID: current.fid, Size: entry.Size,
				})
			}
			if truncated {
				break
			}
			if total > 0 && seen >= total {
				exhausted = true
				break
			}
		}
		if !exhausted && !truncated {
			truncated = true
			warnings = append(warnings, "分享目录分页超过上限")
		}
	}
	return files, truncated, warnings, nil
}

type cloudWatchFile struct {
	FID     string
	Name    string
	RelPath string
	Size    int64
}

// listCloudMediaPaths is deliberately conservative: callers get a truncation
// flag unless every directory was proven exhausted by an empty page or total.
func listCloudMediaPaths(client *quark.Client, savePath string) (string, []cloudWatchFile, bool, bool, error) {
	clean := quark.NormalizePath(savePath)
	resolved, err := client.GetFids([]string{clean})
	if err != nil {
		return "", nil, false, false, err
	}
	root := ""
	for _, entry := range resolved {
		if quark.NormalizePath(entry.FilePath) == clean && entry.FID != "" {
			root = entry.FID
			break
		}
	}
	if root == "" {
		return "", nil, false, false, nil
	}
	queue := []watchPendingDir{{fid: root}}
	var files []cloudWatchFile
	requests, dirs, nodes := 0, 0, 0
	truncated := false
	for len(queue) > 0 && !truncated {
		current := queue[0]
		queue = queue[1:]
		dirs++
		if dirs > cloudWatchLimits.Dirs || current.depth > cloudWatchLimits.Depth {
			return root, files, true, true, nil
		}
		seen, exhausted := 0, false
		for page := 1; page <= cloudWatchLimits.Pages; page++ {
			if requests >= cloudWatchLimits.Requests {
				return root, files, true, true, nil
			}
			requests++
			list, total, err := client.LsDirPage(current.fid, page, 50)
			if err != nil {
				return root, files, true, true, err
			}
			if len(list) == 0 {
				exhausted = true
				break
			}
			for _, entry := range list {
				nodes++
				if nodes > cloudWatchLimits.Nodes {
					return root, files, true, true, nil
				}
				seen++
				rel := entry.FileName
				if current.prefix != "" {
					rel = current.prefix + "/" + entry.FileName
				}
				if entry.Dir {
					if current.depth >= cloudWatchLimits.Depth || entry.FID == "" {
						return root, files, true, true, nil
					}
					queue = append(queue, watchPendingDir{
						fid: entry.FID, prefix: rel, depth: current.depth + 1,
					})
					continue
				}
				if len(files) >= cloudWatchLimits.Files {
					return root, files, true, true, nil
				}
				files = append(files, cloudWatchFile{
					FID: entry.FID, Name: entry.FileName, RelPath: rel, Size: entry.Size,
				})
			}
			if total > 0 && seen >= total {
				exhausted = true
				break
			}
		}
		if !exhausted {
			truncated = true
		}
	}
	return root, files, true, truncated, nil
}

var reWatchYear = regexp.MustCompile(`(?:19|20)\d{2}`)

func watchResultAllowed(result source.Result, watch *quark.WatchSpec, taskName string) bool {
	if strings.EqualFold(strings.TrimSpace(result.State), "bad") {
		return false
	}
	if !quark.TitleMatchesSubject(result.TaskName, watch.SubjectNames(taskName)) {
		return false
	}
	haystack := strings.ToLower(result.TaskName)
	if strings.TrimSpace(watch.Year) != "" {
		if years := reWatchYear.FindAllString(haystack, -1); len(years) > 0 {
			hasYear := false
			for _, year := range years {
				if year == strings.TrimSpace(watch.Year) {
					hasYear = true
					break
				}
			}
			if !hasYear {
				return false
			}
		}
	}
	includeWords := splitWatchWordsLocal(watch.IncludeWords)
	if len(includeWords) > 0 {
		includeSatisfied := false
		for _, word := range includeWords {
			if strings.Contains(haystack, strings.ToLower(word)) {
				includeSatisfied = true
				break
			}
		}
		if !includeSatisfied {
			return false
		}
	}
	for _, word := range splitWatchWordsLocal(watch.ExcludeWords) {
		if strings.Contains(haystack, strings.ToLower(word)) {
			return false
		}
	}
	return true
}

func splitWatchWordsLocal(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n'
	})
	seen := map[string]bool{}
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.TrimSpace(field)
		key := strings.ToLower(field)
		if field == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, field)
	}
	return out
}

func sortWatchResults(results []source.Result) {
	sort.SliceStable(results, func(i, j int) bool {
		leftProgress := quark.ParseTitleProgress(results[i].TaskName)
		rightProgress := quark.ParseTitleProgress(results[j].TaskName)
		if leftProgress != rightProgress {
			return leftProgress > rightProgress
		}
		if results[i].Datetime != results[j].Datetime {
			return results[i].Datetime > results[j].Datetime
		}
		left := results[i].Source + ":" + results[i].ResultID + ":" + results[i].ShareURL
		right := results[j].Source + ":" + results[j].ResultID + ":" + results[j].ShareURL
		return left < right
	})
}

func canonicalWatchName(watch *quark.WatchSpec, taskName, unit, original string) string {
	return quark.CanonicalFileName(watch.EffectiveTitle(taskName), watch.Year, unit, original)
}
