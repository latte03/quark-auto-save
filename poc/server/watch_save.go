package server

import (
	"sort"
	"strings"
	"time"

	"qas-poc/quark"
)

type watchSaveChunk struct {
	indices  []int
	accepted map[string]bool
}

func (s *Server) saveWatchBatches(
	client *quark.Client,
	task *quark.Task,
	targetFID string,
	saves []quark.WatchSave,
	logf func(string, ...any),
) (int, map[int]string) {
	failed := 0
	if len(saves) == 0 {
		return failed, map[int]string{}
	}
	groups := map[string][]int{}
	for index, plan := range saves {
		key := plan.PwdID + "\x00" + plan.Stoken + "\x00" + plan.File.ParentFID
		groups[key] = append(groups[key], index)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	chunks := []watchSaveChunk{}
	for _, key := range keys {
		indices := groups[key]
		for start := 0; start < len(indices); start += 100 {
			end := start + 100
			if end > len(indices) {
				end = len(indices)
			}
			chunk := append([]int(nil), indices[start:end]...)
			fidList := make([]string, 0, len(chunk))
			tokenList := make([]string, 0, len(chunk))
			for _, index := range chunk {
				fidList = append(fidList, saves[index].File.FID)
				tokenList = append(tokenList, saves[index].File.Token)
			}
			first := saves[chunk[0]]
			taskID, err := client.SaveFileFromDir(
				fidList, tokenList, targetFID, first.PwdID, first.Stoken, first.File.ParentFID,
			)
			if err != nil {
				failed += len(chunk)
				logf("✗ 转存批次失败（%d 个文件）：%v", len(chunk), err)
				continue
			}
			result, err := client.WaitTask(taskID, 3*time.Minute)
			if err != nil {
				failed += len(chunk)
				logf("✗ 转存任务失败（%d 个文件）：%v", len(chunk), err)
				continue
			}
			accepted := map[string]bool{}
			for _, fid := range result.SaveAsTopFIDs {
				if fid = strings.TrimSpace(fid); fid != "" {
					accepted[fid] = true
				}
			}
			chunks = append(chunks, watchSaveChunk{indices: chunk, accepted: accepted})
		}
	}

	mapped := resolveWatchSavedFIDs(client, task, saves, chunks, logf)
	for _, chunk := range chunks {
		for _, index := range chunk.indices {
			if fid := mapped[index]; fid != "" {
				logf("✓ 已转存 %s：%s", saves[index].Unit, saves[index].File.Name)
			} else {
				logf("⚠ %s 已提交但未能按精确 FID 证明目标映射，不改名", saves[index].Unit)
			}
		}
	}
	return failed, mapped
}

func resolveWatchSavedFIDs(
	client *quark.Client,
	task *quark.Task,
	saves []quark.WatchSave,
	chunks []watchSaveChunk,
	logf func(string, ...any),
) map[int]string {
	mapped := map[int]string{}
	if len(chunks) == 0 {
		return mapped
	}
	acceptedByIndex := map[int]map[string]bool{}
	pathOwners := map[string][]int{}
	paths := []string{}
	seenPath := map[string]bool{}
	for _, chunk := range chunks {
		for _, index := range chunk.indices {
			acceptedByIndex[index] = chunk.accepted
			value := quark.NormalizePath(task.SavePath) + "/" + saves[index].File.Name
			pathOwners[value] = append(pathOwners[value], index)
			if !seenPath[value] {
				seenPath[value] = true
				paths = append(paths, value)
			}
		}
	}
	usedFID := map[string]bool{}
	resolved, err := client.GetFids(paths)
	if err != nil {
		logf("⚠ 转存后路径校验失败，改用目标目录精确 FID 扫描：%v", err)
	} else {
		for _, entry := range resolved {
			path := quark.NormalizePath(entry.FilePath)
			owners := pathOwners[path]
			if len(owners) != 1 || entry.FID == "" {
				continue
			}
			index := owners[0]
			if acceptedByIndex[index][entry.FID] && !usedFID[entry.FID] {
				mapped[index] = entry.FID
				usedFID[entry.FID] = true
			}
		}
	}

	unresolvedAccepted := []string{}
	for _, chunk := range chunks {
		for fid := range chunk.accepted {
			if !usedFID[fid] {
				unresolvedAccepted = append(unresolvedAccepted, fid)
			}
		}
	}
	if len(unresolvedAccepted) == 0 {
		return mapped
	}
	_, files, _, truncated, scanErr := listCloudMediaPaths(client, task.SavePath)
	if scanErr != nil {
		logf("⚠ 转存后目标目录扫描失败，%d 个 FID 映射不确定：%v", len(unresolvedAccepted), scanErr)
		return mapped
	}
	if truncated {
		logf("⚠ 转存后目标目录扫描被截断，不猜测 %d 个 FID 的映射", len(unresolvedAccepted))
		return mapped
	}
	byName := map[string]map[string]bool{}
	for _, file := range files {
		if file.FID == "" || file.Name == "" {
			continue
		}
		if byName[file.Name] == nil {
			byName[file.Name] = map[string]bool{}
		}
		byName[file.Name][file.FID] = true
	}
	nameOwners := map[string][]int{}
	for index := range acceptedByIndex {
		nameOwners[saves[index].File.Name] = append(nameOwners[saves[index].File.Name], index)
	}
	for _, chunk := range chunks {
		for _, index := range chunk.indices {
			if mapped[index] != "" || len(nameOwners[saves[index].File.Name]) != 1 {
				continue
			}
			matches := []string{}
			for fid := range byName[saves[index].File.Name] {
				if chunk.accepted[fid] && !usedFID[fid] {
					matches = append(matches, fid)
				}
			}
			if len(matches) == 1 {
				mapped[index] = matches[0]
				usedFID[matches[0]] = true
			}
		}
	}
	for _, chunk := range chunks {
		for _, index := range chunk.indices {
			if _, exists := mapped[index]; !exists {
				mapped[index] = ""
			}
		}
	}
	return mapped
}
