package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (s *Server) buildTools() []*Tool {
	return []*Tool{
		{
			Name:        "get_status",
			Description: "查看 QAS 控制台状态：任务数（不含已归档）、已归档数、失效链接数、crontab、正在运行的任务和最近一次运行。",
			Schema:      objectSchema(nil),
			Handler:     s.toolGetStatus,
		},
		{
			Name:        "list_tasks",
			Description: "列出全部任务（含序号、状态、下次运行、失效原因；已归档任务 status=archived）。序号可直接用于 update_task / delete_task / archive_task / run_tasks；追更任务还有稳定 id，可直接用于 run_tasks 的 task_ids。",
			Schema:      objectSchema(nil),
			Handler:     s.toolListTasks,
		},
		{
			Name:        "get_task",
			Description: "按序号或名称查看单个任务，名称为精确匹配优先，其次唯一包含匹配。",
			Schema: objectSchema(map[string]any{
				"index": integerSchema("任务序号，从 0 开始"),
				"name":  stringSchema("任务名称或名称片段"),
			}),
			Handler: s.toolGetTask,
		},
		{
			Name:        "get_config",
			Description: "查看全局配置（crontab、插件、通知渠道、搜索源等）。Cookie、API token、密码类字段会被自动替换为 ***。",
			Schema:      objectSchema(nil),
			Handler:     s.toolGetConfig,
		},
		{
			Name: "list_backups",
			Description: "列出配置备份快照：来源（internal 全量 / external 脱敏）、名称、大小、创建时间、是否有效。" +
				"不返回服务器上的目录路径；之后可在设置页按 source + name 选择恢复。",
			Schema:  objectSchema(nil),
			Handler: s.toolListBackups,
		},
		{
			Name: "run_backup",
			Description: "立即生成一份配置快照：内部全量快照，以及配置了下载目录时的外置脱敏快照。" +
				"只新增快照并按保留份数轮转，不会修改当前配置。",
			Schema:  objectSchema(nil),
			Write:   true,
			Handler: s.toolRunBackup,
		},
		{
			Name:        "browse_files",
			Description: "浏览夸克网盘目录，返回当前目录下的文件与文件夹。",
			Schema: objectSchema(map[string]any{
				"path": stringSchema("绝对路径，例如 /video/tv；默认 /"),
			}),
			Handler: s.toolBrowse,
		},
		{
			Name:        "validate_share",
			Description: "校验夸克分享链接是否有效，返回标题与文件数量；不会转存。",
			Schema: objectSchema(map[string]any{
				"shareurl": stringSchema("https://pan.quark.cn/s/xxx，可带 #/list/share/... 子路径"),
			}, "shareurl"),
			Handler: s.toolValidateShare,
		},
		{
			Name:        "share_detail",
			Description: "查看分享内容，并按给定正则计算重命名结果与是否已存在；用于转存前确认。",
			Schema: objectSchema(map[string]any{
				"shareurl":         stringSchema("分享链接"),
				"taskname":         stringSchema("任务名，用于 {TASKNAME} 等魔法变量"),
				"pattern":          stringSchema("正则匹配式，支持 $TV_MAGIC 等魔法键"),
				"replace":          stringSchema("正则替换式，支持 {TASKNAME}/{SXX}/{E} 等变量"),
				"savepath":         stringSchema("目标目录，用于判断文件是否已存在"),
				"update_subdir":    stringSchema("追更子目录匹配式"),
				"ignore_extension": booleanSchema("比较已存在文件时忽略后缀"),
			}, "shareurl"),
			Handler: s.toolShareDetail,
		},
		{
			Name:        "preview_rename",
			Description: "用 QAS 的魔法正则引擎预览文件名替换结果（最多 50 个文件名）。",
			Schema: objectSchema(map[string]any{
				"taskname": stringSchema("任务名"),
				"pattern":  stringSchema("匹配表达式"),
				"replace":  stringSchema("替换表达式"),
				"files":    arraySchema(stringSchema("文件名"), "待预览的文件名"),
			}, "files"),
			Handler: s.toolPreviewRename,
		},
		{
			Name: "search_shares",
			Description: "用已配置的搜索源（CloudSaver / PanSou / 下歌吧，或内置 pansou）搜索网盘分享资源，返回候选链接。" +
				"下歌吧结果可能只有 result_id 与 resolve_required=true，需再调用 resolve_search_result 换真实链接；" +
				"verify=true 时服务端会对每条结果额外打一次上游校验（更慢、可能被上游限流），默认 false；" +
				"channels / plugins / cloud_types 限定来源与网盘类型（省略时服务端默认 cloud_types=quark）。",
			Schema: objectSchema(map[string]any{
				"keyword": stringSchema("搜索关键词"),
				"deep":    booleanSchema("深度搜索（PanSou 映射为强制刷新）"),
				"verify":  booleanSchema("true 时对每条结果做上游校验并丢弃失效链接；每条一次上游请求，较慢，默认 false"),
				"channels": arraySchema(
					stringSchema("TG 频道名"), "只搜这些 TG 频道，可省略"),
				"plugins": arraySchema(
					stringSchema("插件名"), "只搜这些 pansou 插件，可省略"),
				"cloud_types": arraySchema(
					stringSchema("网盘类型"), "只搜这些网盘类型，例如 quark；省略时服务端默认 quark"),
				"refresh": booleanSchema("true 时绕过上游缓存强制刷新"),
				"src":     stringSchema("来源过滤：all / tg / plugin，可省略"),
				"conc":    integerSchema("上游并发数，正整数；省略用服务端默认"),
			}, "keyword"),
			Handler: s.toolSearchShares,
		},
		{
			Name: "resolve_search_result",
			Description: "把搜索候选的 result_id 换成真实分享链接；当前仅支持 source=xiageba（下歌吧）。" +
				"这是只读操作，但会消耗下歌吧每分钟 15 次的 geturl 配额；仅应对用户选中的候选调用，不要批量解析整页结果。",
			Schema: objectSchema(map[string]any{
				"source":    stringSchema("搜索来源，当前仅支持 xiageba；可省略，默认 xiageba"),
				"result_id": stringSchema("search_shares 返回的 result_id"),
				"disk_type": stringSchema("网盘类型，例如 quark；可省略，由返回链接识别"),
			}, "result_id"),
			Handler: s.toolResolveSearchResult,
		},
		{
			Name: "check_links",
			Description: "用 pansou 校验器批量校验网盘分享链接：一次最多 256 条，返回逐条 state（ok/bad/locked/unsupported/uncertain）与 summary。" +
				"只读，不转存、不需要 confirm。内置 pansou 未就绪时服务端返回 503，本工具原样透出该文案。",
			Schema: objectSchema(map[string]any{
				"items": arraySchema(objectSchema(map[string]any{
					"disk_type": stringSchema("网盘类型：quark / uc / aliyun / baidu / tianyi / 123 / xunlei / 115 …"),
					"url":       stringSchema("分享链接"),
					"password":  stringSchema("分享密码，可省略"),
				}), "待校验的链接，1-256 条"),
				"proxy_url": stringSchema("校验用代理，例如 http://user:pass@host:port，可省略"),
			}, "items"),
			Handler: s.toolCheckLinks,
		},
		{
			Name:        "pansou_health",
			Description: "查看 pansou 搜索/校验后端的状态：mode（auto/embedded/remote）、内置是否就绪、插件数、代理来源、远程是否可达。只读。",
			Schema:      objectSchema(nil),
			Handler:     s.toolPansouHealth,
		},
		{
			Name:        "get_run",
			Description: "查看一次运行的概况；不传 id 时返回最近一次运行。",
			Schema: objectSchema(map[string]any{
				"id": stringSchema("运行 ID，缺省为最近一次"),
			}),
			Handler: s.toolGetRun,
		},
		{
			Name:        "get_run_log",
			Description: "读取运行的日志尾部；不传 id 时读取最近一次运行。",
			Schema: objectSchema(map[string]any{
				"id":   stringSchema("运行 ID，缺省为最近一次"),
				"tail": integerSchema("返回最后多少行，默认 200，最多 2000"),
			}),
			Handler: s.toolGetRunLog,
		},
		{
			Name:        "wait_run",
			Description: "等待指定的运行结束并返回尾部日志；超时后返回当前状态。",
			Schema: objectSchema(map[string]any{
				"id":              stringSchema("运行 ID"),
				"timeout_seconds": integerSchema("最长等待秒数，默认 60，最多 600"),
				"tail":            integerSchema("日志最后多少行，默认 100"),
			}, "id"),
			Handler: s.toolWaitRun,
		},
		{
			Name:        "add_task",
			Description: "新增一个持久化任务。分享任务必填 taskname、shareurl、savepath；追更任务传 watch 且 shareurl 可留空。新增后不会自动运行。",
			Schema: objectSchema(map[string]any{
				"task": taskSchema("任务对象"),
			}, "task"),
			Write:   true,
			Handler: s.toolAddTask,
		},
		{
			Name: "update_task",
			Description: "按序号局部更新任务：只传要修改的字段，未传字段保持原值；传空字符串或空数组可清空对应字段。" +
				"runweek/runtime 支持数组或逗号分隔字符串（元素被字符串化也会归一化）；未知字段会保留。",
			Schema: objectSchema(map[string]any{
				"index": integerSchema("任务序号，从 0 开始"),
				"task":  taskSchema("要修改的任务字段（局部对象）"),
			}, "index", "task"),
			Write:   true,
			Handler: s.toolUpdateTask,
		},
		{
			Name:        "delete_task",
			Description: "删除任务（不会删除已转存的文件）。必须传 confirm=true。",
			Schema: objectSchema(map[string]any{
				"index":   integerSchema("任务序号，从 0 开始"),
				"confirm": booleanSchema("确认删除"),
			}, "index", "confirm"),
			Write:       true,
			Destructive: true,
			Handler:     s.toolDeleteTask,
		},
		{
			Name:        "archive_task",
			Description: "归档任务：从默认列表隐藏并退出调度与「运行全部」，保留任务与历史；归档后任务只读（不可编辑/运行）。传 archived=false 取消归档、恢复可用。",
			Schema: objectSchema(map[string]any{
				"index":    integerSchema("任务序号，从 0 开始"),
				"archived": booleanSchema("true 归档（默认）；false 取消归档"),
			}, "index"),
			Write:   true,
			Handler: s.toolArchiveTask,
		},
		{
			Name:        "set_crontab",
			Description: "修改定时运行表达式（5 段 cron），保存后立即重载调度器。传空字符串表示停用定时运行。",
			Schema: objectSchema(map[string]any{
				"crontab": stringSchema("cron 表达式，例如 0 8,18,20 * * *"),
			}, "crontab"),
			Write:   true,
			Handler: s.toolSetCrontab,
		},
		{
			Name: "run_tasks",
			Description: "立即运行任务。可传 task_ids（追更任务的稳定 id，优先推荐）、tasks（任务序号）或 task（临时任务，不保存到任务列表），三者互斥，都不传则运行全部。" +
				"task_ids 与 tasks 不能同时指定；返回实际命中的任务（index/id/taskname）。" +
				"默认 write=false 仅演练；write=true 会真实转存，必须同时传 confirm=true。",
			Schema: objectSchema(map[string]any{
				"tasks":        arraySchema(integerSchema("任务序号"), "要运行的任务序号；空为全部"),
				"task_ids":     arraySchema(stringSchema("追更任务的稳定 id"), "按稳定任务 id 运行；与 tasks 互斥"),
				"task":         taskSchema("临时任务（执行后不写入配置）"),
				"write":        booleanSchema("true 会真正转存与改名；默认 false 仅演练"),
				"confirm":      booleanSchema("write=true 时必须为 true，表示确认真实写入网盘"),
				"wait_seconds": integerSchema("等待运行结束的秒数，默认 0 立即返回"),
				"tail":         integerSchema("等待时返回的日志行数，默认 100"),
			}),
			Write:       true,
			Destructive: true,
			Handler:     s.toolRunTasks,
		},
		{
			Name:        "sign_in",
			Description: "立即执行多账号签到（需要带 kps/sign/vcode 的移动端 Cookie），可等待结果。",
			Schema: objectSchema(map[string]any{
				"wait_seconds": integerSchema("等待签到结束的秒数，默认 0 立即返回"),
				"tail":         integerSchema("等待时返回的日志行数，默认 50"),
			}),
			Write:   true,
			Handler: s.toolSignIn,
		},
		{
			Name:        "rename_file",
			Description: "重命名网盘文件或文件夹，可用 path 或 fid 指定目标。新名称可写「子目录/文件名」把文件放进当前目录下的子目录：子目录不存在会自动创建；目标位置已有同名文件时跳过并返回 skipped=true。",
			Schema: objectSchema(map[string]any{
				"path": stringSchema("完整路径"),
				"fid":  stringSchema("文件 ID，与 path 二选一"),
				"name": stringSchema("新名称；可写「子目录/文件名」，如 Season 01/E01.mkv"),
			}, "name"),
			Write:   true,
			Handler: s.toolRenameFile,
		},
		{
			Name:        "delete_file",
			Description: "删除网盘文件或文件夹（移入回收站）。必须传 confirm=true；任务运行中会被拒绝。",
			Schema: objectSchema(map[string]any{
				"path":    stringSchema("完整路径"),
				"fid":     stringSchema("文件 ID，与 path 二选一"),
				"confirm": booleanSchema("确认删除"),
			}, "confirm"),
			Write:       true,
			Destructive: true,
			Handler:     s.toolDeleteFile,
		},
		{
			Name:        "mkdir",
			Description: "在网盘创建文件夹（自动创建缺失的上级目录）。",
			Schema: objectSchema(map[string]any{
				"path": stringSchema("完整目录路径"),
			}, "path"),
			Write:   true,
			Handler: s.toolMkdir,
		},
		{
			Name:        "notify_test",
			Description: "用当前推送配置发送一条测试通知，返回每个渠道的成功/失败。",
			Schema: objectSchema(map[string]any{
				"title":   stringSchema("标题，默认【夸克自动转存】"),
				"content": stringSchema("内容，默认带时间戳"),
			}),
			Write:   true,
			Handler: s.toolNotifyTest,
		},
		{
			Name: "list_downloads",
			Description: "查看下载队列的批次：状态、进度、速度、ETA、排队位次。" +
				"detail=true 时额外返回每个文件的状态（pending/done/skipped/failed），大批次体积明显变大。",
			Schema: objectSchema(map[string]any{
				"detail": booleanSchema("true 时返回每文件明细，默认只返回批次概览"),
			}),
			Handler: s.toolListDownloads,
		},
		{
			Name: "set_download_policy",
			Description: "修改全局下载队列策略（不是单个任务），只写传入的字段，其它下载设置保持不变。" +
				"限速单位 MiB/s，0 表示不限速；下载时段按服务本地时区解释（返回值含 download_timezone），支持跨午夜；" +
				"重试只针对 408/429/5xx 与可重试网络错误，401/403/412 走会话续签，不占重试次数。",
			Schema: objectSchema(map[string]any{
				"rate_limit_mibps": map[string]any{
					"type": "number", "description": "全局限速 MiB/s，范围 0–10000，0 表示不限速",
				},
				"download_window":        stringSchema("下载时段 HH:MM-HH:MM，空字符串表示全天；起止相同也为全天"),
				"retries":                integerSchema("普通重试次数 0–20（不含首次尝试），默认 0"),
				"retry_interval_seconds": integerSchema("重试间隔秒数 1–600，默认 15"),
				"same_name": map[string]any{
					"type":        "string",
					"enum":        []string{"skip", "overwrite", "keep"},
					"description": "同名处理：skip 跳过 / overwrite 覆盖 / keep 保留并加 (N) 后缀",
				},
			}),
			Write:   true,
			Handler: s.toolSetDownloadPolicy,
		},
		{
			Name: "pause_download",
			Description: "暂停一个下载批次（排队中或传输中都可以）。已下载的部分保留在磁盘上，可用 resume_download 续传；" +
				"id 取自 list_downloads，批次不存在或状态不支持时返回服务端中文错误。",
			Schema: objectSchema(map[string]any{
				"id": stringSchema("批次 ID，例如 dl-1700000000000000000"),
			}, "id"),
			Write:   true,
			Handler: s.toolPauseDownload,
		},
		{
			Name:        "resume_download",
			Description: "恢复一个已暂停的下载批次，从磁盘上的 .part 续传；id 取自 list_downloads，未暂停的批次会被服务端拒绝。",
			Schema: objectSchema(map[string]any{
				"id": stringSchema("批次 ID"),
			}, "id"),
			Write:   true,
			Handler: s.toolResumeDownload,
		},
		{
			Name: "cancel_download",
			Description: "取消一个还没结束的下载批次：不再传输、不能撤销，已下载的 .part 留在磁盘上但不会再自动续传；" +
				"id 取自 list_downloads，已结束的批次会被服务端拒绝。",
			Schema: objectSchema(map[string]any{
				"id": stringSchema("批次 ID"),
			}, "id"),
			Write:       true,
			Destructive: true,
			Handler:     s.toolCancelDownload,
		},
		{
			Name: "clear_downloads",
			Description: "清空下载队列里已结束（完成/失败/取消）的批次记录，不影响排队中、传输中与已暂停的批次，也不删除磁盘上的任何文件。" +
				"返回被移除的批次数。",
			Schema:  objectSchema(nil),
			Write:   true,
			Handler: s.toolClearDownloads,
		},
		{
			Name: "batch_files",
			Description: "批量操作云端文件，一次最多 200 项，逐项返回 ok/error；部分失败不回滚已成功的项。" +
				"op=delete 必须显式传 confirm=true，否则本工具直接拒绝、不会发出请求；" +
				"op=rename 用 name 统一改名，或 items[].name 逐条指定；新名称可写「子目录/文件名」，" +
				"相对该文件当前目录，子目录不存在会自动创建，目标位置已有同名文件则跳过（该条 ok=true、skipped=true，原文件不动）；" +
				"op=move / op=copy 需要 target_dir 或 target_fid（两个都给且不一致会报错）。任务运行中会被拒绝。",
			Schema: objectSchema(map[string]any{
				"op": map[string]any{
					"type":        "string",
					"enum":        []string{"delete", "rename", "move", "copy"},
					"description": "操作类型：delete 删除 / rename 重命名 / move 移动 / copy 复制",
				},
				"items": arraySchema(objectSchema(map[string]any{
					"path": stringSchema("云端绝对路径，例如 /video/tv/a.mp4"),
					"fid":  stringSchema("文件 ID，与 path 二选一"),
					"name": stringSchema("该条目的新名称（仅 rename），覆盖请求级 name；可写「子目录/文件名」，相对该文件当前目录"),
				}), "要操作的文件，1-200 项"),
				"name":       stringSchema("rename 的统一新名称；需要逐条命名时改用 items[].name；可写「子目录/文件名」，相对各文件当前目录"),
				"target_dir": stringSchema("move/copy 的目标目录，例如 /video/新目录"),
				"target_fid": stringSchema("move/copy 的目标目录 fid，与 target_dir 二选一"),
				"confirm":    booleanSchema("delete 必须为 true，表示确认删除；其它操作可省略"),
			}, "op", "items"),
			Write:       true,
			Destructive: true,
			Handler:     s.toolBatchFiles,
		},
		{
			Name: "share_tree",
			Description: "递归展开分享目录，返回 name/fid/is_dir/size/children 节点树；只读，不会转存。" +
				"depth 默认 1、上限 3；节点超过 2000 个会标注 truncated。" +
				"subpath、pdir_fid、startfid 都指同一个位置，最多用一个，冲突会报错而不是猜。",
			Schema: objectSchema(map[string]any{
				"shareurl": stringSchema("分享链接 https://pan.quark.cn/s/xxx，可带 #/list/share/<fid> 子路径"),
				"subpath":  stringSchema("子路径： #/list/share/<fid>-<名字>，或 /剧集/Season 1"),
				"pdir_fid": stringSchema("目录 fid，与 subpath / startfid 三选一"),
				"startfid": stringSchema("起始文件 fid，与 subpath / pdir_fid 三选一"),
				"depth":    integerSchema("展开深度 1-3，默认 1"),
			}, "shareurl"),
			Handler: s.toolShareTree,
		},
		{
			Name: "share_summary",
			Description: "汇总分享目录：标题、文件数、集数、缺失集号、大小分布（min/median/max/total）、是否含压缩包、垃圾文件与子目录；只读，不会转存。" +
				"位置来源同 share_tree（subpath / pdir_fid / startfid 三选一），节点超过 2000 个会标注 truncated。",
			Schema: objectSchema(map[string]any{
				"shareurl": stringSchema("分享链接 https://pan.quark.cn/s/xxx，可带 #/list/share/<fid> 子路径"),
				"subpath":  stringSchema("子路径： #/list/share/<fid>-<名字>，或 /剧集/Season 1"),
				"pdir_fid": stringSchema("目录 fid，与 subpath / startfid 三选一"),
				"startfid": stringSchema("起始文件 fid，与 subpath / pdir_fid 三选一"),
			}, "shareurl"),
			Handler: s.toolShareSummary,
		},
		{
			Name: "local_batch",
			Description: "批量操作 NAS 本地文件（delete/rename/move/copy），一次最多 200 项，逐项返回 ok/error（含 trashed_to / destination），部分失败不回滚。" +
				"delete 默认只是把文件移到「本地根/.qas-trash/<时间戳>/」而不是真删，hard=true 才直接删除且不可恢复；delete 必须显式传 confirm=true，否则本工具直接拒绝、不发出请求（不替调用方确认）。" +
				"路径必须落在服务端配置的本地根（全局下载目录或任务自己的目录）内，越界、含 ..、软链指向外部都会被逐条拒绝；任务运行中接口返回 409。" +
				"move 跨存储空间只支持普通文件；copy 是流式复制并保留 mtime。",
			Schema: objectSchema(map[string]any{
				"op": map[string]any{
					"type":        "string",
					"enum":        []string{"delete", "rename", "move", "copy"},
					"description": "操作类型：delete 删除 / rename 重命名 / move 移动 / copy 复制",
				},
				"items": arraySchema(objectSchema(map[string]any{
					"path": stringSchema("本地绝对路径，必须落在配置的本地根内"),
					"name": stringSchema("该条目的新名称（仅 rename），覆盖请求级 name"),
				}), "要操作的文件或目录，1-200 项"),
				"name":       stringSchema("rename 的统一新名称；需要逐条命名时改用 items[].name"),
				"target_dir": stringSchema("move/copy 的目标目录（本地绝对路径，必须落在允许的根内）"),
				"confirm":    booleanSchema("delete 必须为 true，表示确认（默认移入回收目录）"),
				"hard":       booleanSchema("仅 delete 有意义：true 时直接删除、不可恢复；默认 false 移入 .qas-trash"),
			}, "op", "items"),
			Write:       true,
			Destructive: true,
			Handler:     s.toolLocalBatch,
		},
		{
			Name: "media_index",
			Description: "读取 NAS 上的媒体索引（qas probe 生成）：每个文件的时长/分辨率/编码/码率 + summary 分布；只读，不会触发 probe 或重新扫盘。" +
				"索引需要先在 NAS 上运行 `qas probe -dir <目录>` 建立，否则返回 404（文案会写明要跑的命令）。" +
				"below 是码率阈值（kbps），只返回低于它的条目（probe 失败、无码率的条目会一起排除）；sort 默认码率升序，可选 path；limit 限制条数。",
			Schema: objectSchema(map[string]any{
				"path":  stringSchema("要查询的本地媒体目录，例如 /vol2/1000/影视"),
				"below": integerSchema("码率阈值（kbps），只返回低于它的条目；省略=不过滤"),
				"sort": map[string]any{
					"type":        "string",
					"enum":        []string{"bitrate", "path"},
					"description": "排序：bitrate 按码率升序（默认）/ path 按路径",
				},
				"limit": integerSchema("最多返回多少条，省略=全部"),
			}, "path"),
			Handler: s.toolMediaIndex,
		},
	}
}

// ---------- read tools ----------

func (s *Server) toolGetStatus(ctx context.Context, _ map[string]any) (any, error) {
	var data map[string]any
	if err := s.api.get(ctx, "/api/status", nil, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolListTasks(ctx context.Context, _ map[string]any) (any, error) {
	var data map[string]any
	if err := s.api.get(ctx, "/api/tasks", nil, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolGetTask(ctx context.Context, args map[string]any) (any, error) {
	tasks, err := s.fetchTasks(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := args["index"]; ok {
		index, err := intArg(args, "index", -1)
		if err != nil {
			return nil, err
		}
		if index < 0 || index >= len(tasks) {
			return nil, fmt.Errorf("任务序号 %d 超出范围 0..%d", index, len(tasks)-1)
		}
		return tasks[index], nil
	}
	name := stringArg(args, "name")
	if name == "" {
		return nil, errors.New("需要 index 或 name")
	}
	var partial []map[string]any
	for _, task := range tasks {
		title, _ := task["taskname"].(string)
		if title == name {
			return task, nil
		}
		if strings.Contains(title, name) {
			partial = append(partial, task)
		}
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	if len(partial) == 0 {
		return nil, fmt.Errorf("没有名称包含 %q 的任务", name)
	}
	var names []string
	for _, task := range partial {
		names = append(names, fmt.Sprint(task["taskname"]))
	}
	return nil, fmt.Errorf("匹配到多个任务，请用 index：%s", strings.Join(names, "、"))
}

func (s *Server) toolGetConfig(ctx context.Context, _ map[string]any) (any, error) {
	var data map[string]any
	if err := s.api.get(ctx, "/api/config", nil, &data); err != nil {
		return nil, err
	}
	return sanitizeConfig(data), nil
}

func (s *Server) toolBrowse(ctx context.Context, args map[string]any) (any, error) {
	path := stringArg(args, "path")
	if path == "" {
		path = "/"
	}
	var data map[string]any
	if err := s.api.get(ctx, "/api/browse", url.Values{"path": {path}}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolValidateShare(ctx context.Context, args map[string]any) (any, error) {
	shareurl := stringArg(args, "shareurl")
	if shareurl == "" {
		return nil, errors.New("shareurl 不能为空")
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/share/validate", map[string]any{"shareurl": shareurl}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolShareDetail(ctx context.Context, args map[string]any) (any, error) {
	shareurl := stringArg(args, "shareurl")
	if shareurl == "" {
		return nil, errors.New("shareurl 不能为空")
	}
	body := map[string]any{
		"shareurl":         shareurl,
		"taskname":         stringArg(args, "taskname"),
		"pattern":          stringArg(args, "pattern"),
		"replace":          stringArg(args, "replace"),
		"savepath":         stringArg(args, "savepath"),
		"update_subdir":    stringArg(args, "update_subdir"),
		"ignore_extension": boolArg(args, "ignore_extension"),
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/share/detail", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolPreviewRename(ctx context.Context, args map[string]any) (any, error) {
	rawFiles, ok := args["files"].([]any)
	if !ok || len(rawFiles) == 0 {
		return nil, errors.New("files 需要 1 到 50 个文件名")
	}
	if len(rawFiles) > 50 {
		return nil, errors.New("一次最多预览 50 个文件名")
	}
	files := make([]string, 0, len(rawFiles))
	for _, item := range rawFiles {
		files = append(files, fmt.Sprint(item))
	}
	body := map[string]any{
		"taskname": stringArg(args, "taskname"),
		"pattern":  stringArg(args, "pattern"),
		"replace":  stringArg(args, "replace"),
		"files":    files,
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/rename/preview", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolSearchShares(ctx context.Context, args map[string]any) (any, error) {
	keyword := stringArg(args, "keyword")
	if keyword == "" {
		return nil, errors.New("keyword 不能为空")
	}
	query := url.Values{"keyword": {keyword}}
	if boolArg(args, "deep") {
		query.Set("deep", "1")
	}
	if boolArg(args, "verify") {
		query.Set("verify", "1")
	}
	if boolArg(args, "refresh") {
		query.Set("refresh", "1")
	}
	// The console splits these on commas (source.QueryFromValues), so an array
	// is joined here instead of being repeated as several query keys.
	for _, item := range []struct {
		key   string
		value string
	}{
		{"channels", strings.Join(stringListArg(args, "channels"), ",")},
		{"plugins", strings.Join(stringListArg(args, "plugins"), ",")},
		{"cloud_types", strings.Join(stringListArg(args, "cloud_types"), ",")},
	} {
		if item.value != "" {
			query.Set(item.key, item.value)
		}
	}
	if src := stringArg(args, "src"); src != "" {
		query.Set("src", src)
	}
	conc, err := intArg(args, "conc", 0)
	if err != nil {
		return nil, err
	}
	if conc > 0 {
		query.Set("conc", strconv.Itoa(conc))
	}
	var data map[string]any
	if err := s.api.get(ctx, "/api/search", query, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolResolveSearchResult(ctx context.Context, args map[string]any) (any, error) {
	resultID := stringArg(args, "result_id")
	if resultID == "" {
		return nil, errors.New("result_id 不能为空")
	}
	sourceName := stringArg(args, "source")
	if sourceName == "" {
		sourceName = "xiageba"
	}
	body := map[string]any{
		"source":    sourceName,
		"result_id": resultID,
	}
	if diskType := stringArg(args, "disk_type"); diskType != "" {
		body["disk_type"] = diskType
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/search/resolve", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ---------- pansou link checking & health ----------

// maxCheckLinks mirrors the server's own limit, so an oversized batch fails
// locally with the limit spelled out instead of one opaque 400.
const maxCheckLinks = 256

func (s *Server) toolCheckLinks(ctx context.Context, args map[string]any) (any, error) {
	rawItems, ok := args["items"].([]any)
	if !ok || len(rawItems) == 0 {
		return nil, fmt.Errorf("items 需要 1 到 %d 条链接", maxCheckLinks)
	}
	if len(rawItems) > maxCheckLinks {
		return nil, fmt.Errorf("一次最多校验 %d 条链接（收到 %d 条），请分批调用", maxCheckLinks, len(rawItems))
	}
	items := make([]map[string]any, 0, len(rawItems))
	for index, raw := range rawItems {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("items[%d] 必须是含 disk_type 与 url 的对象", index)
		}
		diskType := stringArg(item, "disk_type")
		if diskType == "" {
			return nil, fmt.Errorf("items[%d].disk_type 不能为空", index)
		}
		link := stringArg(item, "url")
		if link == "" {
			return nil, fmt.Errorf("items[%d].url 不能为空", index)
		}
		entry := map[string]any{"disk_type": diskType, "url": link}
		if password := stringArg(item, "password"); password != "" {
			entry["password"] = password
		}
		items = append(items, entry)
	}
	body := map[string]any{
		"items":     items,
		"proxy_url": stringArg(args, "proxy_url"),
	}
	var data map[string]any
	// A 503 here means the embedded checker is not up; the handler explains
	// what to do instead, so its message must reach the caller unchanged.
	if err := s.api.post(ctx, "/api/links/check", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolPansouHealth(ctx context.Context, _ map[string]any) (any, error) {
	var data map[string]any
	if err := s.api.get(ctx, "/api/pansou/health", nil, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolGetRun(ctx context.Context, args map[string]any) (any, error) {
	id := stringArg(args, "id")
	if id == "" {
		var latest map[string]any
		if err := s.api.get(ctx, "/api/runs/latest", nil, &latest); err != nil {
			return nil, err
		}
		if latest == nil {
			return nil, errors.New("还没有运行记录")
		}
		return latest, nil
	}
	var view map[string]any
	if err := s.api.get(ctx, "/api/runs/"+url.PathEscape(id), nil, &view); err != nil {
		return nil, err
	}
	return view, nil
}

func (s *Server) toolGetRunLog(ctx context.Context, args map[string]any) (any, error) {
	tail, err := intArg(args, "tail", 200)
	if err != nil {
		return nil, err
	}
	id := stringArg(args, "id")
	if id == "" {
		id, err = s.latestRunID(ctx)
		if err != nil {
			return nil, err
		}
	}
	return s.runLog(ctx, id, tail)
}

func (s *Server) toolWaitRun(ctx context.Context, args map[string]any) (any, error) {
	id := stringArg(args, "id")
	if id == "" {
		return nil, errors.New("id 不能为空")
	}
	timeout, err := intArg(args, "timeout_seconds", 60)
	if err != nil {
		return nil, err
	}
	tail, err := intArg(args, "tail", 100)
	if err != nil {
		return nil, err
	}
	return s.waitRun(ctx, id, boundedSeconds(timeout, 600), tail)
}

// ---------- write tools ----------

func (s *Server) toolAddTask(ctx context.Context, args map[string]any) (any, error) {
	task, err := objectArg(args, "task")
	if err != nil {
		return nil, err
	}
	if err := normalizeTaskFields(task); err != nil {
		return nil, err
	}
	delete(task, "id")
	var data map[string]any
	if err := s.api.post(ctx, "/api/tasks", map[string]any{"task": task}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolUpdateTask(ctx context.Context, args map[string]any) (any, error) {
	index, err := intArg(args, "index", -1)
	if err != nil {
		return nil, err
	}
	if index < 0 {
		return nil, errors.New("index 不能为空")
	}
	task, err := objectArg(args, "task")
	if err != nil {
		return nil, err
	}
	if err := normalizeTaskFields(task); err != nil {
		return nil, err
	}
	current, err := s.fetchTaskAt(ctx, index)
	if err != nil {
		return nil, err
	}
	task = mergeTaskPatch(current, task)
	var data map[string]any
	path := fmt.Sprintf("/api/tasks/%d", index)
	if err := s.api.put(ctx, path, map[string]any{"task": task}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolDeleteTask(ctx context.Context, args map[string]any) (any, error) {
	if !boolArg(args, "confirm") {
		return nil, errors.New("删除任务需要 confirm=true")
	}
	index, err := intArg(args, "index", -1)
	if err != nil {
		return nil, err
	}
	if index < 0 {
		return nil, errors.New("index 不能为空")
	}
	var data map[string]any
	if err := s.api.delete(ctx, fmt.Sprintf("/api/tasks/%d", index), &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolArchiveTask(ctx context.Context, args map[string]any) (any, error) {
	index, err := intArg(args, "index", -1)
	if err != nil {
		return nil, err
	}
	if index < 0 {
		return nil, errors.New("index 不能为空")
	}
	archived := true
	if _, present := args["archived"]; present {
		archived = boolArg(args, "archived")
	}
	var data map[string]any
	path := fmt.Sprintf("/api/tasks/%d/archive", index)
	if err := s.api.post(ctx, path, map[string]any{"archived": archived}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolSetCrontab(ctx context.Context, args map[string]any) (any, error) {
	raw, ok := args["crontab"]
	if !ok {
		return nil, errors.New("crontab 不能为空（传空字符串表示停用）")
	}
	crontab, ok := raw.(string)
	if !ok {
		return nil, errors.New("crontab 必须是字符串")
	}
	var data map[string]any
	if err := s.api.put(ctx, "/api/config", map[string]any{"crontab": strings.TrimSpace(crontab)}, &data); err != nil {
		return nil, err
	}
	return sanitizeConfig(data), nil
}

func (s *Server) toolRunTasks(ctx context.Context, args map[string]any) (any, error) {
	write := boolArg(args, "write")
	if write && !boolArg(args, "confirm") {
		return nil, errors.New("write=true 会真实转存与改名，必须先取得用户同意并传 confirm=true")
	}
	var indices []int
	if raw, ok := args["tasks"]; ok && raw != nil {
		items, ok := raw.([]any)
		if !ok {
			return nil, errors.New("tasks 必须是任务序号数组")
		}
		for _, item := range items {
			index, err := toInt(item)
			if err != nil {
				return nil, fmt.Errorf("tasks 含无效序号: %v", item)
			}
			indices = append(indices, index)
		}
	}
	var taskIDs []string
	if raw, ok := args["task_ids"]; ok && raw != nil {
		items, ok := raw.([]any)
		if !ok {
			return nil, errors.New("task_ids 必须是任务 id 数组")
		}
		for _, item := range items {
			id, ok := item.(string)
			if !ok || strings.TrimSpace(id) == "" {
				return nil, fmt.Errorf("task_ids 含无效 id: %v", item)
			}
			taskIDs = append(taskIDs, strings.TrimSpace(id))
		}
	}
	if len(indices) > 0 && len(taskIDs) > 0 {
		return nil, errors.New("tasks 与 task_ids 不能同时指定")
	}
	task, hasTask := args["task"].(map[string]any)
	if hasTask && (len(indices) > 0 || len(taskIDs) > 0) {
		return nil, errors.New("task 与 tasks/task_ids 不能同时指定")
	}
	if hasTask {
		if err := normalizeTaskFields(task); err != nil {
			return nil, err
		}
	}
	body := map[string]any{"tasks": indices, "write": write}
	if len(taskIDs) > 0 {
		body = map[string]any{"task_ids": taskIDs, "write": write}
	}
	if hasTask {
		body["task"] = task
	}
	var created struct {
		RunID string           `json:"run_id"`
		Tasks []map[string]any `json:"tasks"`
	}
	if err := s.api.post(ctx, "/api/run", body, &created); err != nil {
		return nil, err
	}
	result := map[string]any{"run_id": created.RunID, "write": write}
	if len(created.Tasks) > 0 {
		result["tasks"] = created.Tasks
	}
	if wait, err := intArg(args, "wait_seconds", 0); err != nil {
		return nil, err
	} else if wait > 0 {
		tail, err := intArg(args, "tail", 100)
		if err != nil {
			return nil, err
		}
		waited, err := s.waitRun(ctx, created.RunID, boundedSeconds(wait, 600), tail)
		if err != nil {
			return nil, err
		}
		result["wait"] = waited
	}
	return result, nil
}

func (s *Server) toolListBackups(ctx context.Context, args map[string]any) (any, error) {
	var data map[string]any
	if err := s.api.get(ctx, "/api/backup", nil, &data); err != nil {
		return nil, err
	}
	// The REST view also carries server-side directory paths; MCP callers
	// address snapshots by source + name and do not need them.
	out := map[string]any{
		"external_available": data["external_available"],
		"snapshots":          data["snapshots"],
	}
	if out["snapshots"] == nil {
		out["snapshots"] = []any{}
	}
	if last, ok := data["last_auto_restore"]; ok && last != nil {
		out["last_auto_restore"] = last
	}
	return out, nil
}

func (s *Server) toolRunBackup(ctx context.Context, args map[string]any) (any, error) {
	var data map[string]any
	if err := s.api.post(ctx, "/api/backup/run", map[string]any{}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolSetDownloadPolicy(ctx context.Context, args map[string]any) (any, error) {
	patch := map[string]any{}
	if raw, ok := args["rate_limit_mibps"]; ok && raw != nil {
		number, ok := raw.(float64)
		if !ok {
			return nil, errors.New("rate_limit_mibps 必须是数字")
		}
		if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 10000 {
			return nil, errors.New("rate_limit_mibps 必须是 0–10000 的有限数字")
		}
		patch["rate_limit_mibps"] = number
	}
	if raw, ok := args["download_window"]; ok && raw != nil {
		text, ok := raw.(string)
		if !ok {
			return nil, errors.New("download_window 必须是字符串")
		}
		text = strings.TrimSpace(text)
		if text != "" && !validDownloadWindow(text) {
			return nil, errors.New("download_window 格式应为 HH:MM-HH:MM")
		}
		patch["download_window"] = text
	}
	if raw, ok := args["retries"]; ok && raw != nil {
		number, err := toInt(raw)
		if err != nil || number < 0 || number > 20 {
			return nil, errors.New("retries 必须是 0–20 的整数")
		}
		patch["retries"] = number
	}
	if raw, ok := args["retry_interval_seconds"]; ok && raw != nil {
		number, err := toInt(raw)
		if err != nil || number < 1 || number > 600 {
			return nil, errors.New("retry_interval_seconds 必须是 1–600 的整数")
		}
		patch["retry_interval_seconds"] = number
	}
	if raw, ok := args["same_name"]; ok && raw != nil {
		text, ok := raw.(string)
		if !ok || (text != "skip" && text != "overwrite" && text != "keep") {
			return nil, errors.New("same_name 仅支持 skip、overwrite 或 keep")
		}
		patch["same_name"] = text
	}
	if len(patch) == 0 {
		return nil, errors.New("至少提供 rate_limit_mibps、download_window、retries、retry_interval_seconds、same_name 之一")
	}
	var data map[string]any
	if err := s.api.put(ctx, "/api/download/policy", patch, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func validDownloadWindow(value string) bool {
	parts := strings.Split(value, "-")
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if len(part) != 5 || part[2] != ':' {
			return false
		}
		hour, hourErr := strconv.Atoi(part[:2])
		minute, minuteErr := strconv.Atoi(part[3:])
		if hourErr != nil || minuteErr != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
			return false
		}
	}
	return true
}

func (s *Server) toolSignIn(ctx context.Context, args map[string]any) (any, error) {
	var created struct {
		RunID string `json:"run_id"`
	}
	if err := s.api.post(ctx, "/api/sign", map[string]any{}, &created); err != nil {
		return nil, err
	}
	result := map[string]any{"run_id": created.RunID}
	if wait, err := intArg(args, "wait_seconds", 0); err != nil {
		return nil, err
	} else if wait > 0 {
		tail, err := intArg(args, "tail", 50)
		if err != nil {
			return nil, err
		}
		waited, err := s.waitRun(ctx, created.RunID, boundedSeconds(wait, 600), tail)
		if err != nil {
			return nil, err
		}
		result["wait"] = waited
	}
	return result, nil
}

func (s *Server) toolRenameFile(ctx context.Context, args map[string]any) (any, error) {
	name := stringArg(args, "name")
	if name == "" {
		return nil, errors.New("name 不能为空")
	}
	body := map[string]any{"path": stringArg(args, "path"), "fid": stringArg(args, "fid"), "name": name}
	var data map[string]any
	if err := s.api.post(ctx, "/api/files/rename", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolDeleteFile(ctx context.Context, args map[string]any) (any, error) {
	if !boolArg(args, "confirm") {
		return nil, errors.New("删除文件需要 confirm=true")
	}
	path := stringArg(args, "path")
	fid := stringArg(args, "fid")
	if path == "" && fid == "" {
		return nil, errors.New("需要 path 或 fid")
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/files/delete", map[string]any{
		"path": path, "fid": fid, "confirm": true,
	}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolMkdir(ctx context.Context, args map[string]any) (any, error) {
	path := stringArg(args, "path")
	if path == "" {
		return nil, errors.New("path 不能为空")
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/files/mkdir", map[string]any{"path": path}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolNotifyTest(ctx context.Context, args map[string]any) (any, error) {
	body := map[string]any{
		"title":   stringArg(args, "title"),
		"content": stringArg(args, "content"),
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/notify/test", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ---------- download queue ----------

func (s *Server) toolListDownloads(ctx context.Context, args map[string]any) (any, error) {
	// detail is opt-in: a large batch carries one entry per file and would
	// otherwise ride along on every poll of the queue.
	query := url.Values{}
	if boolArg(args, "detail") {
		query.Set("detail", "1")
	}
	var data map[string]any
	if err := s.api.get(ctx, "/api/downloads", query, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// downloadAction posts one queue control verb. All three share the same
// {id}/<action> route and the same 404 when the batch or its state says no, so
// the handler's Chinese message is passed straight through.
func (s *Server) downloadAction(ctx context.Context, args map[string]any, action string) (any, error) {
	id := stringArg(args, "id")
	if id == "" {
		return nil, errors.New("id 不能为空，先 list_downloads 取批次 ID")
	}
	var data map[string]any
	path := "/api/downloads/" + url.PathEscape(id) + "/" + action
	if err := s.api.post(ctx, path, map[string]any{}, &data); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "action": action, "ok": true}, nil
}

func (s *Server) toolPauseDownload(ctx context.Context, args map[string]any) (any, error) {
	return s.downloadAction(ctx, args, "pause")
}

func (s *Server) toolResumeDownload(ctx context.Context, args map[string]any) (any, error) {
	return s.downloadAction(ctx, args, "resume")
}

func (s *Server) toolCancelDownload(ctx context.Context, args map[string]any) (any, error) {
	return s.downloadAction(ctx, args, "cancel")
}

func (s *Server) toolClearDownloads(ctx context.Context, _ map[string]any) (any, error) {
	var data map[string]any
	if err := s.api.post(ctx, "/api/downloads/clear", map[string]any{}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ---------- cloud batch operations ----------

// maxBatchFiles mirrors the server's own limit, so an oversized list fails
// before it is sent instead of coming back as one opaque 400.
const maxBatchFiles = 200

func (s *Server) toolBatchFiles(ctx context.Context, args map[string]any) (any, error) {
	op := strings.ToLower(stringArg(args, "op"))
	switch op {
	case "delete", "rename", "move", "copy":
	default:
		return nil, fmt.Errorf("op 只支持 delete / rename / move / copy，收到 %q", op)
	}
	rawItems, ok := args["items"].([]any)
	if !ok || len(rawItems) == 0 {
		return nil, errors.New("items 需要 1 到 200 个文件")
	}
	if len(rawItems) > maxBatchFiles {
		return nil, fmt.Errorf("一次最多处理 %d 个文件，请分批调用", maxBatchFiles)
	}
	items := make([]map[string]any, 0, len(rawItems))
	for index, raw := range rawItems {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("items[%d] 必须是含 path 或 fid 的对象", index)
		}
		path := stringArg(item, "path")
		fid := stringArg(item, "fid")
		if path == "" && fid == "" {
			return nil, fmt.Errorf("items[%d] 需要 path 或 fid", index)
		}
		entry := map[string]any{"path": path, "fid": fid}
		if name := stringArg(item, "name"); name != "" {
			entry["name"] = name
		}
		items = append(items, entry)
	}
	// Deleting is the only irreversible operation here; it stays behind the
	// same explicit confirmation the server endpoint requires. The tool never
	// fills confirm in on the caller's behalf.
	confirm := boolArg(args, "confirm")
	if op == "delete" && !confirm {
		return nil, errors.New("批量删除需要显式 confirm=true（本工具不会替调用方确认）")
	}
	body := map[string]any{
		"op":         op,
		"items":      items,
		"name":       stringArg(args, "name"),
		"target_dir": stringArg(args, "target_dir"),
		"target_fid": stringArg(args, "target_fid"),
		"confirm":    confirm,
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/files/batch", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ---------- share exploration ----------

// shareTargetBody forwards only the caller's answers: the server merges the
// three position sources and reports a conflict instead of guessing one.
func shareTargetBody(args map[string]any) (map[string]any, error) {
	shareurl := stringArg(args, "shareurl")
	if shareurl == "" {
		return nil, errors.New("shareurl 不能为空")
	}
	return map[string]any{
		"shareurl": shareurl,
		"subpath":  stringArg(args, "subpath"),
		"pdir_fid": stringArg(args, "pdir_fid"),
		"startfid": stringArg(args, "startfid"),
	}, nil
}

func (s *Server) toolShareTree(ctx context.Context, args map[string]any) (any, error) {
	body, err := shareTargetBody(args)
	if err != nil {
		return nil, err
	}
	depth, err := intArg(args, "depth", 0)
	if err != nil {
		return nil, err
	}
	body["depth"] = depth
	var data map[string]any
	if err := s.api.post(ctx, "/api/share/tree", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) toolShareSummary(ctx context.Context, args map[string]any) (any, error) {
	body, err := shareTargetBody(args)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := s.api.post(ctx, "/api/share/summary", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ---------- local (NAS filesystem) batch operations ----------

// maxLocalBatchItems mirrors the server's own cap, so an oversized list fails
// locally with the limit spelled out instead of one opaque 400.
const maxLocalBatchItems = 200

func (s *Server) toolLocalBatch(ctx context.Context, args map[string]any) (any, error) {
	op := strings.ToLower(stringArg(args, "op"))
	switch op {
	case "delete", "rename", "move", "copy":
	default:
		return nil, fmt.Errorf("op 只支持 delete / rename / move / copy，收到 %q", op)
	}
	rawItems, ok := args["items"].([]any)
	if !ok || len(rawItems) == 0 {
		return nil, fmt.Errorf("items 需要 1 到 %d 个本地路径", maxLocalBatchItems)
	}
	if len(rawItems) > maxLocalBatchItems {
		return nil, fmt.Errorf("一次最多处理 %d 项，请分批调用", maxLocalBatchItems)
	}
	items := make([]map[string]any, 0, len(rawItems))
	for index, raw := range rawItems {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("items[%d] 必须是含 path 的对象", index)
		}
		path := stringArg(item, "path")
		if path == "" {
			return nil, fmt.Errorf("items[%d].path 不能为空", index)
		}
		entry := map[string]any{"path": path}
		if name := stringArg(item, "name"); name != "" {
			entry["name"] = name
		}
		items = append(items, entry)
	}
	// A local delete cannot be undone by re-downloading it, so it waits for the
	// caller's explicit confirmation; the tool never fills confirm in.
	confirm := boolArg(args, "confirm")
	if op == "delete" && !confirm {
		return nil, errors.New("本地删除需要显式 confirm=true（默认移入回收目录，hard=true 才真删；本工具不会替调用方确认）")
	}
	targetDir := stringArg(args, "target_dir")
	if (op == "move" || op == "copy") && targetDir == "" {
		return nil, errors.New("move/copy 需要 target_dir")
	}
	body := map[string]any{
		"op":         op,
		"items":      items,
		"name":       stringArg(args, "name"),
		"target_dir": targetDir,
		"confirm":    confirm,
		"hard":       boolArg(args, "hard"),
	}
	var data map[string]any
	// A 409 means a task run currently owns the filesystem; the handler's
	// Chinese wording is passed through unchanged.
	if err := s.api.post(ctx, "/api/local/batch", body, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ---------- media index ----------

func (s *Server) toolMediaIndex(ctx context.Context, args map[string]any) (any, error) {
	path := stringArg(args, "path")
	if path == "" {
		return nil, errors.New("path 不能为空（要查询的本地媒体目录，例如 /vol2/1000/影视）")
	}
	query := url.Values{"path": {path}}
	below, err := intArg(args, "below", 0)
	if err != nil {
		return nil, err
	}
	if below < 0 {
		return nil, errors.New("below 必须是非负整数（单位 kbps）")
	}
	if below > 0 {
		query.Set("below", strconv.Itoa(below))
	}
	limit, err := intArg(args, "limit", 0)
	if err != nil {
		return nil, err
	}
	if limit < 0 {
		return nil, errors.New("limit 必须是非负整数")
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if order := stringArg(args, "sort"); order != "" {
		switch order {
		case "bitrate", "path":
			query.Set("sort", order)
		default:
			return nil, fmt.Errorf("sort 只支持 bitrate 或 path，收到 %q", order)
		}
	}
	var data map[string]any
	if err := s.api.get(ctx, "/api/media/index", query, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ---------- helpers ----------

func (s *Server) fetchTasks(ctx context.Context) ([]map[string]any, error) {
	var payload struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := s.api.get(ctx, "/api/tasks", nil, &payload); err != nil {
		return nil, err
	}
	return payload.Tasks, nil
}

func (s *Server) fetchTaskAt(ctx context.Context, index int) (map[string]any, error) {
	tasks, err := s.fetchTasks(ctx)
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(tasks) {
		return nil, fmt.Errorf("任务序号 %d 超出范围 0..%d", index, len(tasks)-1)
	}
	return tasks[index], nil
}

func (s *Server) latestRunID(ctx context.Context) (string, error) {
	var latest map[string]any
	if err := s.api.get(ctx, "/api/runs/latest", nil, &latest); err != nil {
		return "", err
	}
	id, _ := latest["id"].(string)
	if id == "" {
		return "", errors.New("还没有运行记录")
	}
	return id, nil
}

func (s *Server) runLog(ctx context.Context, id string, tail int) (any, error) {
	if tail <= 0 {
		tail = 200
	}
	if tail > 2000 {
		tail = 2000
	}
	var payload struct {
		Run   map[string]any `json:"run"`
		Lines []string       `json:"lines"`
		Done  bool           `json:"done"`
	}
	if err := s.api.get(ctx, "/api/runs/"+url.PathEscape(id)+"/log", nil, &payload); err != nil {
		return nil, err
	}
	lines := payload.Lines
	if tail > 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return map[string]any{
		"run":   payload.Run,
		"done":  payload.Done,
		"lines": lines,
		"log":   strings.Join(lines, "\n"),
	}, nil
}

func (s *Server) waitRun(ctx context.Context, id string, timeoutSeconds, tail int) (any, error) {
	deadline := time.Now().Add(time.Duration(timeoutSeconds) * time.Second)
	for {
		var view map[string]any
		if err := s.api.get(ctx, "/api/runs/"+url.PathEscape(id), nil, &view); err != nil {
			return nil, err
		}
		done, _ := view["done"].(bool)
		if done || time.Now().After(deadline) {
			logData, err := s.runLog(ctx, id, tail)
			if err != nil {
				return map[string]any{"run": view, "timeout": !done}, nil
			}
			result, _ := logData.(map[string]any)
			result["timeout"] = !done
			return result, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func boundedSeconds(value, max int) int {
	if value <= 0 {
		return 60
	}
	if value > max {
		return max
	}
	return value
}

func intArg(args map[string]any, key string, fallback int) (int, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return fallback, nil
	}
	return toInt(raw)
}

func toInt(value any) (int, error) {
	switch typed := value.(type) {
	case float64:
		return int(typed), nil
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case string:
		return strconv.Atoi(strings.TrimSpace(typed))
	}
	return 0, fmt.Errorf("需要整数，收到 %T", value)
}

func stringArg(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

// stringListArg reads an optional string array. A bare comma-separated string
// is accepted too, because MCP clients often send lists as plain text; empty
// entries are dropped so callers never forward ",," to the console.
func stringListArg(args map[string]any, key string) []string {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	var parts []string
	switch typed := raw.(type) {
	case []any:
		for _, item := range typed {
			if item == nil {
				continue
			}
			parts = append(parts, fmt.Sprint(item))
		}
	case []string:
		parts = append(parts, typed...)
	case string:
		parts = append(parts, strings.Split(typed, ",")...)
	default:
		parts = append(parts, fmt.Sprint(typed))
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func boolArg(args map[string]any, key string) bool {
	switch typed := args[key].(type) {
	case bool:
		return typed
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "1", "yes", "on":
			return true
		}
	}
	return false
}

func objectArg(args map[string]any, key string) (map[string]any, error) {
	value, ok := args[key].(map[string]any)
	if !ok || value == nil {
		return nil, fmt.Errorf("%s 必须是对象", key)
	}
	return value, nil
}
