package mcp

func objectSchema(properties map[string]any, required ...string) map[string]any {
	if properties == nil {
		properties = map[string]any{}
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func stringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func integerSchema(description string) map[string]any {
	return map[string]any{"type": "integer", "description": description}
}

func booleanSchema(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

func arraySchema(items map[string]any, description string) map[string]any {
	return map[string]any{
		"type":        "array",
		"items":       items,
		"description": description,
	}
}

func taskSchema(description string) map[string]any {
	schema := objectSchema(map[string]any{
		"taskname":                  stringSchema("任务名称，也用于 {TASKNAME} 变量"),
		"shareurl":                  stringSchema("夸克分享链接"),
		"savepath":                  stringSchema("保存目录，例如 /video/tv/剧名"),
		"pattern":                   stringSchema("正则匹配式，支持 $TV_MAGIC 等魔法键"),
		"replace":                   stringSchema("正则替换式，支持 {TASKNAME}/{SXX}/{E}/{EXT} 等变量"),
		"magic_id":                  stringSchema("魔法规则 ID；与 pattern/replace 二选一"),
		"update_subdir":             stringSchema("追更时只更新指定子目录的匹配式"),
		"update_subdir_resave_mode": booleanSchema("追更子目录时重新转存"),
		"ignore_extension":          booleanSchema("比较已存在文件时忽略后缀"),
		"download_only":             booleanSchema("true 时为仅下载任务：savepath 是网盘源目录，不做分享转存，只把云端新增文件下载到 local_download.dir；shareurl 留空"),
		"disabled":                  booleanSchema("true 时停用任务：不参与定时调度与「运行全部」，仍可手动运行"),
		"archived_at":               stringSchema("已归档标记，由服务端/archive_task 维护（非空=已归档：不出现在默认列表、不参与调度与运行全部、只读）。新建与更新任务时不要传，传了会被拒绝；归档/取消归档用 archive_task"),
		"runweek": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "integer"},
			"description": "运行星期，1=周一 … 7=周日；也接受数字字符串或逗号分隔字符串",
		},
		"runtime": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "运行时间列表，HH:MM，例如 [\"08:00\", \"20:00\"]；也接受逗号分隔字符串",
		},
		"enddate":      stringSchema("截止日期 YYYY-MM-DD，空为永久"),
		"mode":         stringSchema("留空 = 定时追更；once = 仅执行一次"),
		"once_done_at": stringSchema("一次性任务完成时间，由服务端维护；通常不要手工传入"),
		"verify":       stringSchema("本地文件校验模式：name（默认）/ size"),
		"refresh":      stringSchema("本地文件刷新模式：missing（默认）/ update"),
		"episodes":     stringSchema("只处理指定集号，例如 11,17,18,24-51"),
		"resave":       booleanSchema("目标位置已有同名文件时先删除再转存"),
		"priority": map[string]any{
			"type":        "string",
			"enum":        []string{"high", "normal", "low"},
			"description": "本地下载队列优先级：high / normal / low",
		},
		"shareurl_ban": stringSchema("分享失效标记，由服务端维护；通常不要手工设置"),
		"local_download": map[string]any{
			"type":                 "object",
			"description":          "任务级下载到 NAS 设置",
			"additionalProperties": true,
			"properties": map[string]any{
				"enable":    booleanSchema("是否开启下载到 NAS"),
				"dir":       stringSchema("本地下载目录"),
				"overwrite": booleanSchema("同名文件覆盖，默认 false"),
			},
		},
		"startfid": stringSchema("起始文件 ID"),
		"addition": map[string]any{
			"type":                 "object",
			"description":          "插件配置（auto_unarchive/alist/aria2 等）",
			"additionalProperties": true,
		},
	})
	schema["description"] = description
	schema["additionalProperties"] = true
	return schema
}
