# QAS 下一阶段需求（v2）

> 基线：本仓库 commit `996cf7d`；本轮落地后版本升到 **0.5.2**（`poc/fnos/manifest`）。注意 NAS 上原有的 `0.4.4` 是更早的构建（2026-12-04，二进制里没有任何本轮功能的标记），同名不同码。
> 文中所有 `文件:行` 都是对当前 HEAD 核对过的位置，不是示意。
> 本文档给实施 agent 用：每条都写了**现状证据 / 改动点 / 验收 / 量级**。先读第 0 节，那里列了"已经实现、禁止重造"的清单。

量级：S ≤ 0.5 人日，M = 1–2 人日，L = 一周以上。

---

## 0. 现状盘点

### 0.1 已经有、禁止重造

| 能力 | 位置 | 说明 |
| --- | --- | --- |
| 下载队列 + 暂停/恢复/取消/清空 | `poc/server/download_queue.go:86-296`、`poc/server/download_handlers.go:23-41` | 单 worker 串行、带速度与计数 |
| 下载队列 Web UI | `web/src/features/files/DownloadQueue.tsx`（200 行）、`web/src/lib/api/downloads.ts` | 已接 4 个端点 |
| 通知渠道（25 个） | `poc/notify/channels.go`：bark / feishu / telegram / ntfy / dingtalk / wecomApp / wecomBot / serverChan / pushPlus / pushDeer / gotify / synologyChat / dodo / qmsg … | 配置在 `push_config`，`QUARK_RUN_NOTIFY` 控制每次运行摘要 |
| 运行摘要推送（含失效任务） | `poc/server/run_exec.go:379`、`poc/server/run_exec.go:204-281` | 失效链接会被标记 `shareurl_ban` 并计入失败数 |
| 魔法变量模板 | `poc/quark/magic.go:37-68`：`{TASKNAME}{I}{I+}{EXT}{S}{SXX}{E}{PART}{VER}{DATE}{YEAR}{CHINESE}` | 已覆盖 `SXX`/`E`/`EXT` |
| `\1` → `$1` 兼容 | `poc/quark/magic.go:533` `pyReplacementToDotNet` | 不用再让调用方改写法 |
| 改名预览 | `POST /api/rename/preview`、MCP `preview_rename` | 落库前可验 |
| 分享详情（单层 + 自动下钻一层） | `poc/server/handlers_browse.go:142-196`、`shareFileView` 121-126 | 带 size / matched / saved / renamed，500 条上限 |
| 搜索源：CloudSaver + PanSou | `poc/source/search.go:54` 统一 `Result`（`:16`） | 两个适配器共用一份 schema |
| 搜索 UI（任务面板内弹窗） | `web/src/features/SearchPreviewDialog.tsx`（232 行）、`web/src/features/task-sheet/useShareSearch.ts`（65 行）、`web/src/lib/api/search.ts` | 已有防抖 + seq 守卫 + 结果卡片；盘搜页应复用，不要另写一套搜索客户端 |
| 本地下载：分段 + 续传 + 空间校验 | `poc/server/segment.go`、`download_transfer.go:124-188` | 64MB 分段绕开 CDN 限速，`.part` 续传 |
| 仅下载任务 / 一次性任务 / 子目录追更 | `poc/quark/config.go:34-63` | `download_only`、`mode:"once"`、`update_subdir` |

结论：原清单里 **通知、命名变量、下载队列 API/UI、搜索双源** 都是"有但没暴露给 MCP / 没写进文档"，别再实现一遍。

### 0.2 已知的坑（写代码时别踩）

- 队列只在内存：`downloadQueue.jobs map[string]*downloadJob`（`download_queue.go:86-93`），进程退出即丢。
- 去重只看"同 task + 同 root + 仍 queued"：`download_queue.go:111-146`。
- 本地存在性只按文件名：`download_transfer.go:39`、`magic.go:245`。
- MCP 工具面（历史）：P0-3 之前只有 22 个工具、没有 downloads，外部 agent 只能 `ls` 猜进度；现在 30 个，含 5 个队列工具 + 批量文件 + 分享探查（`poc/mcp/tools.go`）。

## 0.3 实现进度（lead 逐条验收后回填）

| 条目 | 状态 | 实现要点 | 已知限制 / 待办 |
| --- | --- | --- | --- |
| P0-1 文件级去重 | ✅ 已合入 | `inflight` + 未终结批次的未完成条目；`fileKey` 与 `.part` 路径一致；每条被拦条目单行日志 + 批次汇总行 | 被拦条目**丢弃而非排队**；已 `done/skipped/failed` 的条目放行（overwrite 可重取） |
| P0-2 队列持久化 | ✅ 已合入 | `<appdata>/downloads.json`（先写 `.tmp` 再 rename，5s 节流）；恢复 `queued/paused`、`running→queued`；恢复后仍走完整 `prepare()`；`done` 清单避免重下 | `prepare` 失败即出队并提示"需重跑任务"；SIGKILL 最多丢 ≤5s 状态；进程内写盘 goroutine 常驻（`cmd_serve` 的 `FlushDownloads` 兜底） |
| P0-3 可观测 | ✅ 已合入 | `eta_seconds`、`queue_pos`、`GET /api/downloads?detail=1` 的 `items[]`；UI 显示 ETA/位次/明细 | MCP 工具属波 2（`task-7`） |
| P0-4 verify/refresh | ✅ 已合入 | 默认零变化；`verify:size` / `refresh:update` 共用一处 `judgeLocalCopy`；三态日志 | **单向保守**：本地比云端大时保留并告警；硬覆盖只能靠 `local_download.overwrite`（批次级，会连带重下同名同大小文件）；`hash` 驳回 |
| P1-1 队列优先级 | ✅ 已合入 | `Task.Priority`（high/normal/low，空=normal，未知值保存 400）；出队按 (优先级, 入队序)；`queue_pos` 按同口径；**文件边界让位**（高优先级到队后，当前批次传完手上的文件即让位，未开始的件回队首，不算暂停、不推事件）；`/api/run` 的 inline 任务同样生效；`downloads.json` 总是写 priority（缺字段=normal） | 暂停中的高优先级**不抢占**（要先恢复）；`queue_pos` 仍把 paused 计入"未终结"；channel 现在只作唤醒信号（缓冲满丢信号是安全的：worker 每次收尾都重扫）；配置里未知 priority 原样保留、只在解释与排序时按 normal |
| P1-2 批量文件 | ✅ 已合入（云端 + 本地） | 云端 `POST /api/files/batch`（≤200 项、逐条结果、请求级父目录缓存）；本地 `POST /api/local/batch`（同 op 集合，安全边界：只允许根内、`Clean` 拒 `..`、只解析父链 `EvalSymlinks` 防软链穿透、拒绝对根操作；delete 默认移入 `<root>/.qas-trash/<ts>/`，`hard:true` 才真删；copy 流式并保留 mtime，目录跨盘拒绝） | **云端 copy 已真机验证**（copy 一个文件 → 同名校验一致 → 清理干净）但它是**异步**的（约 2s 后可见）；云端 move/copy 粒度到批次；本地 `.qas-trash` 不自动清理（容量归用户管）；本地批量未接前端/MCP |
| P1-4 分享探查 | ✅ 已合入 | `/api/share/tree`（depth≤3、2000 节点、`truncated`）、`/api/share/summary`（集数/缺集/大小分布/压缩包/杂项）、subpath 冲突 400 | 集号是启发式，`S01E01`/`S02E01` 会合并；超大分享只采样 |
| P2-3 搜索适配器 | ✅ 已合入 | `source.Provider` + 重试（首次+3 次，5xx/网络错误；4xx 不重试）+ 5 分钟单飞缓存 + `servers[]` fallback；`/api/search` 新增可选参数（`kw` 别名、`src`、`conc`） | `verify` **按设计不进缓存键**：过滤发生在缓存之后（内置模式在 pansou 两级缓存之后，远程在单飞缓存之后），改 `verify` 不会命中错的结果 |
| 3.9 盘搜页 | ✅ 已合入（前端） | 侧栏「盘搜」、`ResultCard` 唯一实现、`seed` 只预填 `shareurl/taskname`、探查/校验/复制、引导态 | 服务端 `verify` 未接线 → 页面显示"未启用校验"，仅本地剔除 `state=bad`；`pansou.mode` 前端字段后端暂丢弃 |
| P1-3 告警事件 | ✅ 已合入 | `notify.Event` + `Emitter`（去重回填、可 Rebind）；`push_config.events`（空=全开、未知值退化全开、兼容逗号字符串）；`download_done/download_failed/disk_low/task_failed`；无渠道日志每进程一次；**恢复批次**在启动挂载 emitter 后也会推 | `disk_low` 靠 `ensureFreeSpace` 文案识别（有测试钉住）；推送同步，最坏让下一批延后 ~15s；全磁盘批次双推 |
| MCP 新工具 | ✅ 已合入 | 30 个工具（+8）：`list_downloads`（`detail`）、`pause/resume/cancel_download`、`clear_downloads`、`batch_files`、`share_tree`、`share_summary`；delete 必须调用方显式 `confirm` | `maxBatchFiles=200` 与服务端常量双写；`depth` 省略传 0 依赖服务端默认 1 |
| P2-1 episodes/upgrade | ✅ 已合入（后端） | `Task.Episodes` 严格解析（非法段 400）；`quark.ParseEpisode` 统一集号；pipeline 改名后过滤并打汇总行；`POST /api/tasks/{index}/upgrade`（临时任务，不落库）；`Task.Resave` + `replace=true` 实现"删旧集再重存"（演练只列计划、正式删后转存，删除失败即终止）；未知 `verify/refresh` 保存即 400 | `replace=true` 必须显式给 `episodes`（防整库重洗）；`episodes` 对 `download_only` 无效；目录级转存不按集细分；`max_bitrate` 仍 400（等 P2-2）；升级会清相关 fid 的回收站记录（沿用 `resaveSubdir` 做法，否则配额不够） |
| P3 内置 pansou | ✅ M1–M5 已合入（装到 NAS 后的控制台点验待用户） | vendor 上游 `221665fb`（284 文件/3.3 MB）+ 8 条补丁；`poc/pansoubridge`（Init/Search/Check/Health，幂等、env 隔离、代理显式化）；**21 个插件**（见 3.10）；`qas pansou health\|search`；运行时接线：`source.pansou.mode`+`embedded{}`、启动 Init 与降级、embedded 搜索、`verify` 过滤（夸克走自己的 `GetStoken`、其它走 Check）、`POST /api/links/check`、`GET /api/pansou/health`（暴露 `available_plugins`/`plugins`/`whitelist`/`missing`）；MCP `check_links`/`pansou_health`/`search_shares` 扩参（34 工具）；设置页三档模式 + 内置状态面板 + **插件逐个启停** + 盘搜页提示；fpk 已出包并在 NAS 上跑过 health/冷搜索/probe | 二进制 +0.92 MiB（21 插件，13.16 MiB）；auto=**内置优先**；`embedded.*` 只在首次 Init 生效，改参数要重启；异步窗口默认 8s（老配置若存过 4 会保留）；pansou 的 stdout 日志会混进 serve 日志；`GetStoken` 无 ctx，`verify=1` 最坏十几秒；`/api/links/check` 的 `proxy_url` 只接收不生效；运行期切回 remote 后已 Init 的 bridge 驻留（单例限制） |
| P2-2 probe 索引 | ✅ 已合入 | `qas probe -dir`（`--out/--match/--jobs/--newer/--json`，缺 ffprobe 退出码 2、先查再遍历）+ `GET /api/media/index?path=&below=&sort=&limit=`（只读、白名单目录、404 提示先 probe）；索引落 `<appdata>/media-index/<root-hash>.json`（写临时再 rename），CLI 与 API 共用 `poc/media` 的同一路径函数 | `qas probe` 现在按有无 `-dir` 分流（老用法是分享校验）；未设 `QAS_APPDATA`/`TRIM_PKGVAR` 时 CLI 落用户缓存目录、`serve -data` 的 API 找不到（fnOS 恒有 `TRIM_PKGVAR`，dev 需显式）；`--newer` 只认 mtime；probe 失败条目保留并计入 total；码率缺省按 size*8/duration 估算；真 ffprobe 待 NAS 联调验证 |

### 0.4 实机验证（NAS，2026-12-13）

| 项 | 结果 |
| --- | --- |
| fpk 体积 | `dist/qas_0.5.2_x86.fpk` = **5.87 MiB**（6 157 029 B，已签名，21 插件；0.4.3 是 4.18 MiB），远低于 60 MiB 上限 |
| 内置 pansou 初始化 | `qas pansou health`：0.03s、**RSS 15.0 MB**、8 插件、缓存落 appdata、代理直连 |
| 冷搜索 | `pansou search -kw 黑镜 -batch 15s`：**4.0s**、RSS 24.4 MB（增量 < 150 MB 要求）；**首次可能 0 条**——pansou 的异步窗口一到就返回，后台继续抓并写缓存，第二次 3.8s 命中缓存出结果。嫌首搜空可把 `embedded.async_response_timeout_seconds` 调到 8–10 |
| 真 ffprobe | `qas probe -dir /vol2/…/沧元图`：**37 个文件 / 2.4s**，码率 14 783–21 606 kbps（中位 16 817）、3840×1776 HEVC、无 HDR；`below=15000` 能精确挑出低码率那一集 |
| 控制台联调（临时数据目录起 `qas serve`） | 登录 200；`/api/downloads` 与 `?detail=1` 200；`/api/tasks`、`/api/status`、`/api/pansou/health` 200；`/api/media/index` 无索引 404；`/api/local/batch` 缺 confirm 400、`/api/files/batch` 非法 op 400、`/api/share/tree` 缺 url 400、`/api/links/check` 空 items 400 — 新端点全部按预期接线 |
| 内置 pansou 启动路径 | config 里 `source.pansou.enable=true` + `mode=auto` → 启动日志 `内置 pansou：已就绪（插件 8，缓存 64 MB，出口 8）`；`/api/pansou/health` 返回 `effective_mode=embedded` 与完整 embedded 明细；`/api/links/check` 对真实夸克链接返回 200 |
| 未覆盖 | 应用中心里的**安装/升级**未执行（需你在 NAS 上操作）；`/api/search` 与 `verify` 只在本地 fake + 一次性真实网络验证过，未在装好的控制台里点一遍 |

---

## P0 · 下载队列（4 条，约 3 人日）

### P0-1 文件级去重

**现状**：`Enqueue` 只在"同 taskname + 同 root + 状态还是 queued"时把新条目并进旧批次（`download_queue.go:111-146`、`absorb` `:150`）。running 的批次、以及**不同任务指向同一 root** 的情况完全拦不住。后果不是"重复排队"这么轻——两个 job 会同时对 `target + ".part"` 写（`download_transfer.go:125-129`、`:168-186`），互相截断，最后 `rename` 成一个坏文件。

**改动**：
1. `downloadQueue` 增 `inflight map[string]struct{}`，键 `filepath.Clean(filepath.Join(root, rel))`。
2. `Enqueue`/`absorb` 先过滤掉已在 `inflight` 或已在任一未终结 job `Items` 里的条目；过滤后为空的批次不入队（返回空 id + 日志一行）。
3. `nextPending` 取件时再判一次（防竞态）；`transfer` 返回后（done/skipped/failed 三态）删除键；job 终结时整批清键。
4. 保留现有 `queuedJobForLocked` 的批次折叠行为，不变。

**验收**（新增 `poc/server/downloads_test.go` 用例）：
- 两个不同 `TaskName`、同 root、同 rel 的 job 依次 enqueue → 只有一次 `✓ rel`；第二个 job 计数进 `skipped`。
- 慢速 stub server（每块 sleep）下连续 enqueue 3 次同一批 → 只产生 1 个 `.part`，最终 size 与 stub 一致。
- `go test ./poc/server -run Download` 全绿。

**量**：S

### P0-2 队列持久化与重启续跑

**现状**：纯内存。NAS 应用中心重启/升级 = 排队中的批次静默消失，磁盘上只剩 `.part`，用户以为在下载。

**改动**：
1. `<appdata>/downloads.json`：`{jobs:[{id,task_name,root,items:[{rel,fid,size}],status,overwrite,concurrency,min_free_gb,queued_at}]}`，写盘节流（状态变化 + 每 5s 至多一次）。
2. 启动时恢复：`queued` 原样回队；`paused` 恢复为 paused；`running` 降级为 `queued`（重启时必然中断，`.part` 会让它续传）。
3. 恢复的 job 必须重跑 `prepare()`（`download_queue.go:587`）里的 `checkStorageMounted` / `ensureFreeSpace`，防止 `/vol2` 没挂载就把整批写到系统盘。
4. 落盘失败只记日志，不影响队列运行。

**验收**：
- 单测：写盘 → 反序列化 → 状态映射（running→queued）。
- 手测：enqueue → `kill -TERM` → 重启 → `GET /api/downloads` 仍有该 job 且能 resume 到完成。
- 陈旧的 fid（云端已删）走现有 `isGoneInCloud` 跳过路径，不报失败（`download_transfer.go:69`）。

**量**：M

### P0-3 可观测：ETA、单文件、位次 + MCP 暴露

**现状**：`downloadJobView`（`download_queue.go:69-84`）只有批次级计数与速度。没有 ETA、没有单文件状态、没有排队位次。

**改动**：
1. view 增 `eta_seconds`（`(total_bytes-bytes)/speed`，speed 为 0 或 5s 无数据时省略）、`queue_pos`（`order` 中未终结 job 的 1 基序号）。
2. `GET /api/downloads?detail=1` 追加 `items[]`：`{rel, fid, size, state}`，`state ∈ pending | done | skipped | failed`。为控体积，`items` 仅 `detail=1` 时返回。
3. MCP 新增 4+1 个工具：`list_downloads`（含 detail 开关）、`pause_download`、`resume_download`、`cancel_download`、`clear_downloads`，全部直连现有 handler。
4. UI：`DownloadQueue.tsx` 显示 ETA 与位次（可选展开明细）。

**验收**：
- `curl /api/downloads`（旧形状不变，只加字段）与 `?detail=1` 两种 schema 固定，写进 `web/src/lib/types.ts`。
- `tools/list` 能看到 5 个新工具，且 `mcp_test.go` 有覆盖。
- 下载中 UI 显示 ETA，暂停后 ETA 消失。

**量**：S–M

### P0-4 一致性：`verify` 与 `refresh`

**现状**：任务没有 `verify` / `refresh` 字段（`quark/config.go:34-63`）。本地只看文件名存在（`download_transfer.go:39`），云端比对也只看文件名（`magic.go:245`）。所以：半截文件永远跳过；云端同集重制后 QAS 永远不拉。

**改动**：
1. `Task` 增 `verify: "name" | "size"`（默认 `name`）、`refresh: "missing" | "update"`（默认 `missing`）。
2. `verify=size`：云端 `Size>0` 且本地同名文件大小不等 → 视为缺失。云端 size 现成（`quark.ShareFile.Size`，`quark/client.go:94`）。
3. `refresh=update`：已存在且 size 不同 → 覆盖重下（复用 `TaskDownload.Overwrite` 语义，逐文件判定而非整批）。`refresh=missing` 保持今天的行为。
4. **驳回 `verify:"hash"`**：分享列表没有 md5/sha（`quark/client.go:89-99` 只有 fid/file_name/dir/size/updated_at），只能整集下载后再比对，等于把校验变成重下。写进"不做清单"。
5. 演练日志要能区分三种判定：`已存在（同名同大小）` / `大小不符，将重下` / `缺失`。

**验收**：
- 单测：本地 100B、云端 200B → `verify=size` 判重下；`verify=name` 判跳过；`refresh=update` + size 相等 → 跳过。
- 演练运行日志里三种判定各出现一次（用 fixture）。

**量**：S

---

## P1 · 四项（约 3–4 人日）

### P1-1 队列优先级（两档即可）

`Task` 与临时任务增 `priority: "high" | "normal" | "low"`（默认 normal）；队列按 `(priority 降序, 入队序)` 取下一个 job，仍保持"一次只跑一个 job"。不做硬抢占：高优先级任务在当前**文件**传完后切换。验收：低优先级 job 先入队并运行，随后入队高优先级 → 当前文件结束即切换，低优先级 job 状态回 `queued` 且不丢进度。**量**：M

### P1-2 批量文件操作

`POST /api/files/batch`，`{op: delete|rename|move|copy, items:[{path|fid}], name?, target_dir?}`；本地另给 `POST /api/local/batch`（同结构，走本地 fs）。底层 `client.Delete([]string)` 已是批量（`handlers_files.go:117`），handler 和 MCP 才是单条。返回逐条结果（`ok` / `error`），部分失败不回滚。`guardIdle` 语义保留（`handlers_files.go:82`）。**量**：S

### P1-3 告警事件

渠道和运行摘要都在（见 0.1），缺的是事件粒度。新增事件：`download_done`、`download_failed`、`disk_low`（`ensureFreeSpace` 触发时）、`task_failed`（单任务级，不拼在运行摘要里）。配置 `push_config.events: ["download_failed","disk_low",...]`，默认全开；`无推送渠道，请检查通知变量是否正确`（`notify/notify.go:169`）降为 debug，避免每次运行刷一行误导。**量**：S

**落地口径（已实现）**：

| 项 | 语义 |
| --- | --- |
| `push_config.events` | 数组；缺失、`[]`、空串 = 全开；未知值忽略；**全部未知时退化为全开**（拼错不许把告警全关掉）；也接受逗号分隔字符串（前端文本框误存成字符串时仍可用） |
| `download_done` | 批次终结为 done 时推一次，含文件数/字节/任务名 |
| `download_failed` | 批次终结为 failed 时推，带失败原因（`message`）；用户主动取消不推 |
| `disk_low` | 因最小保留空间不足被拒时推；按 `job.ID` 去重，同一批次只推一次。全磁盘批次会同时推 `disk_low` 与 `download_failed` 两条（订阅方自行过滤，不互相抑制） |
| `task_failed` | 单任务级，独立于运行摘要；去重键 `task:<runID>:<任务名>`；原因取真实失败点（周期解析/仅下载缺配置/本地目录无效/DoSaveTask 失败/分享失效/❌✗ 标记） |
| 无渠道日志 | 每进程只提示一次，文案保留"本进程只提示一次" |
| 恢复批次 | 进程启动时挂一次进程级 emitter（配置取当前 `push_config`），`downloads.json` 恢复的批次失败也会推；`run_exec` 按当次配置重挂且不重复推 |

### P1-4 分享探查：递归树 + 摘要

`POST /api/share/tree {shareurl, subpath|pdir_fid, depth≤3}` → 节点树（`name`/`fid`/`is_dir`/`size`/`children`），节点数上限 2000 并标注 `truncated`。
`POST /api/share/summary {shareurl, subpath}` → `{title, episode_count, missing_episodes, size_distribution{min,median,max,total}, has_archive, junk_files[], dirs[]}`。复用 `reArchiveFile`（`download_collect.go:15`）与 `{E}` 系列正则（`magic.go:53-62`）算集号。
`subpath` 统一：`#/list/share/<fid>`、显式 `pdir_fid`、`startfid` 三者取其一即可，冲突时报错而不是猜。**量**：S–M

---

## P2 · 三项（约 3–4 人日）

### P2-1 `episodes` 过滤器 + upgrade 糖

不做"多源 media 实体"（见不做清单）。改做：
1. `Task` 增 `episodes: "11,17,18,24-51"`（与 `pattern` 叠加：先按 pattern 改名，再按集号过滤）。集号归一化直接用 `{E}` 的 8 条正则（`magic.go:53-62`），抽成 `quark.ParseEpisode(name) (season, episode int, ok bool)`。
2. `POST /api/tasks/{index}/upgrade {shareurl, episodes, strategy:"max_bitrate"}`：按 episodes 从另一分享生成**临时任务**（`run_tasks` 的 `task` 参数已有此路径），`local_download.overwrite=true`，跑完不留任务。这样"这次为升级开 6 次临时任务"变成一个调用。
3. `strategy:max_bitrate` 需要码率信息，依赖 P2-2 的 probe 索引；索引缺失时降级为"按 size 取大并提示不确定"。

**量**：M（含测试）

### P2-2 probe 索引（不进下载热路径）

`qas probe --dir <path> [--out <json>]`：遍历目录，`ffprobe -v quiet -print_format json -show_streams -show_format`，落 `{path, size, duration, width, height, codec, bitrate, hdr}`。ffprobe 不存在时命令直接报"未安装 ffprobe"并退出 2，不猜。
`GET /api/media/index?path=<dir>&max_bitrate=` 读索引返回每集质量与"低于阈值"标记。索引刷新按 mtime，不自动后台跑。

数据目录必须与 serve 一致：probe 现在把 `数据目录 <dir>（来源 -appdata/QAS_APPDATA/TRIM_PKGVAR/serve -data）` 打在摘要前，`-json` 时走 stderr 并在 payload 里带 `appdata` / `appdata_from`；`TRIM_PKGVAR` 指向别的应用目录时会额外警告并给出 `-appdata <serve 的 -data 目录>` 的修法。`/api/media/index` 的 404 同样把服务端数据目录、`-appdata` 用法与索引文件路径一次写全（见 `docs/troubleshooting.md`）。

**明确**：不要在下载完成回调里 probe 4K 文件（I/O 会拖住队列）。**量**：M

### P2-3 搜索适配器接口化（不含内置 pansou）

`source.Provider` 接口（`Search(ctx, keyword, opts)`、`Check(ctx, items)`、`Name()`），现有 CloudSaver / PanSou 改为实现它；新增重试（3 次，指数退避，只对网络错误与 5xx）、单飞缓存（同 keyword 5 分钟内合并）、多实例 fallback（`servers: []string`，按顺序试）。**量**：S

---

## P3 · 内置 PanSou 专项 + 盘搜页（约 8–11 人日）

目标：**省掉一个容器**，把 pansou 的搜索与链接校验能力做进 QAS 进程，并对外暴露 API。

### 3.1 上游现状（已核）

| 项 | 事实 |
| --- | --- |
| 仓库 | `fish2018/pansou`，MIT，Go，1.5w star |
| 结构 | `api/`（gin 路由）、`config/`（全走环境变量）、`plugin/`（目录 377 个文件，`main.go` 里 **78 个空导入**触发 init 注册）、`service/`（`search_service.go` 67KB、`check_service.go` 52KB、`outbound_gate.go`、liveness/TG 探测）、`util/cache`（两级磁盘缓存，bbolt） |
| API | `POST/GET /api/search`、`POST /api/check/links`、`GET /api/health`、`/api/auth/{login,verify,logout}`、插件 Web 路由 |
| **可进程内调用** | `config.Init()` → `plugin.InitAsyncPluginSystem()` → `service.NewSearchService(pm)` → `svc.Search(kw, channels, conc, refresh, res, src, plugins, cloudTypes, ext)`；`service.NewCheckService().CheckWithProxy(items, proxy)` |
| 依赖 | gin 1.9.1、bytedance/sonic 1.14.0、bbolt、goja（cloudscraper 用）、golang-jwt |
| 体积 | `GOOS=linux CGO=0` 编译 **38.6 MB**（同条件 QAS 12.8 MB） |
| 工具链 | `go 1.25.0`。在 go1.27.3 上编译失败：`sonic@v1.14.0/internal/rt/stubs.go:33 undefined: GoMapIterator`；go1.25.0 可正常编译 |
| 结果模型 | `SearchResult{message_id, channel, datetime, title, content, links[{type,url,password}], tags}` + `merged_by_type{disk_type:[{url,password,note,datetime,source}]}` |
| 校验状态 | `ok / bad / locked / unsupported / uncertain`，按状态给 TTL 缓存（`check_service.go` `ttlForState`），支持 aliyun/quark/uc/baidu/tianyi/123/xunlei/115/mobile |

### 3.2 三个方案

| 方案 | 做法 | 优点 | 缺点 |
| --- | --- | --- | --- |
| **A（推荐）vendor + 进程内** | 把 pansou 源码放进 `poc/third_party/pansou`，`go.mod` 用 `require pansou v0.0.0` + `replace pansou => ./third_party/pansou`，写一个 bridge 包在进程内调用 | 一次编译一个二进制；无端口/无进程；check 与 search 共享缓存；bug 能在手里改 | 二进制 +35MB；依赖被锁（sonic/gin）；升级要跟上游 diff；全局 `config.AppConfig` 只能初始化一次 |
| B sidecar 子进程 | fpk 里带两个二进制，QAS 拉起并监管 pansou | 代码零耦合，可独立升级 | 还是两个进程两个端口；fpk 体积一样涨；进程监管/日志/端口冲突得自己写 |
| C 继续容器 | 现状 | 零改动 | 正是要消掉的那个容器 |

选 **A**。理由：QAS 已经是单二进制 fpk（`poc/fnos/build.sh`），再来一个进程只是把"容器"换成"sidecar"，运维成本没降；而 A 能让 `/api/search` 直接进函数调用，省一次 HTTP 和一层 JSON 转换。

### 3.3 关键约束与对策

1. **模块名没有域名**（`module pansou`）。本地 `replace` 可用，但发布/多机协作时不好用。对策：fork 到自己仓库并把模块名改成 `github.com/<org>/qas-pansou`，或就接受 `replace`（fpk 只在本机构建）。
2. **工具链被 sonic 锁死**。两条路：
   - (a) 构建锁 `GOTOOLCHAIN=go1.25.x`，模块 `go` 指令降到 `1.25.0`；
   - (b) **换掉 sonic**：pansou 业务代码全部走 `pansou/util/json`（`util/json/json.go`、`adapter.go` 各一屏），把它改成 `encoding/json` 即可，`sonic:"..."` 标签可忽略（每个 struct 同时有 `json:` 标签）。风险：`UseNumber` 语义与 `Decoder` 是值还是指针的差异，需要过一遍调用点。
   建议先做 (b) 的 1 小时 spike，通过就彻底解掉工具链耦合；不通过再退回 (a)。
3. **缓存目录默认 `./cache`**（`config/config.go:294` `getCachePath`）。fpk 里 cwd 不可靠，必须显式指到 `/vol1/@appdata/qas/pansou-cache`，并把 `CACHE_MAX_SIZE`（默认 100MB）纳入配置。
4. **插件是体积与维护的主要来源**。bridge 里只空导入我们要的（最终 21 个，见 3.10），其余不导入——插件靠 init 注册，不导入即不注册，无副作用；上游 `main.go` 实际生效的是 75 个空导入（不是文档早期的"78"）。
5. **全局配置只能初始化一次**（`config.AppConfig`、`plugin` 包内的 `apiResponseCache`）。QAS 已有自己的配置加载流程，bridge 必须在 `config.Init()` 之前把 pansou 需要的值准备好（或给 pansou 加一个 `config.Apply(Overrides)` 小函数，改 20 行），**不要**让 pansou 直接读一堆环境变量，避免和 `QUARK_*` 混在一起。
6. **内存与并发**：pansou 有出口总闸 `OUTBOUND_MAX_CONCURRENCY`（`service/outbound_gate.go`，默认 128）与后台 worker 池；内置后在 NAS 上要压到 8–16，否则一次搜索会把家里宽带上行打满。
7. **`API` 面不要直接暴露 pansou 的 JWT 认证**。QAS 自己的 session/cookie 认证（`poc/server/auth.go`）已经够用；pansou 的 `AUTH_ENABLED` 内置后必须固定 false。

### 3.4 里程碑（每步都可独立验收）

| 步 | 内容 | 验收 | 量 |
| --- | --- | --- | --- |
| M0 spike | 换 `util/json` 到 stdlib（或锁工具链），把 pansou 源码放进 `third_party`，`go build ./...` 通过 | 在 go1.27.3 上能编（走 (b)）或在 go1.25.x 上能编（走 (a)），QAS 现有测试全绿 | 1 人日 |
| M1 骨架 | bridge 包：`Init(cfg) / Search(ctx,...) / Check(ctx,...)`，只接 TG 频道 + 2 个插件；缓存目录指到 appdata | `qas debug pansou -kw 沧元图` 能在命令行出结果 | 2 人日 |
| M2 裁剪与配置 | 插件白名单、并发/超时/缓存上限配置项进 QAS `config.json`（`search.pansou.*`），UI 设置页加"内置/远程"切换 | 关掉全部插件只剩 TG 时搜索仍可用；`/api/status` 报 pansou 模式 | 1–2 人日 |
| M3 校验与过滤 | 接 `CheckService`；搜索结果按校验结果过滤（复用 pancheck 的做法，见 3.6） | 搜"沧元图"返回的夸克链接全部 `state=ok`；坏链接被丢弃并计数 | 1–2 人日 |
| M4 API/MCP/UI | 见 3.7 与 3.9：`/api/search` 扩参、`/api/links/check`、`/api/pansou/health`；MCP 增 `check_links`、`search_shares` 增 `verify`；**侧栏新增「盘搜」页** | MCP 工具可用；`#/search` 能搜能建任务；弹窗与页面共用结果卡片 | 3 人日 |
| M5 打包验证 | fpk 重新出包，体积/内存/首搜耗时记录进 `docs/` | 安装包 < 60MB；冷启动搜索 < 20s；常驻内存增量 < 150MB | 1 人日 |

### 3.5 已知 bug：`plugin/plugin.go` 的 `close of closed channel`

外部 agent 报的 `plugin.go:1007` 属实，就是 pansou。**两个 goroutine 各自 `defer` 同一段"select 判空再 close"**：

- 搜索 goroutine：`third_party/pansou/plugin/plugin.go:1003-1009`
- 超时后补跑的后台 goroutine：`third_party/pansou/plugin/plugin.go:1137-1143`（由 `:1059` 的 `go completeSearchInBackground(..., doneChan, ...)` 拉起）

`select { case <-doneChan: default: close(doneChan) }` 不是原子操作：两个 goroutine 可以同时走到 `default` 分支，于是第二次 `close` 直接 panic。触发条件是"这次搜索超时了，同时原 goroutine 也快跑完了"，所以偶发、且随并发上升。

**修法**（改自家 vendor 副本，1 行级）：`doneChan` 换 `sync.Once` 包一层 `closeDone := func(){ once.Do(func(){ close(doneChan) }) }`，两处都调它；或干脆把 `doneChan` 换成 `context.WithCancel` 的 cancel（幂等）。顺手补一个 `-race` 下的复现测试。

### 3.6 pancheck：不要移植，只移植它的"过滤"行为

`Silent1566/PansouAndPanCheck` 是 **Python 代理**（flask/gevent），本身不含校验逻辑：`/api/check/links` 优先透传 pansou，失败再回退到另一个独立服务 PanCheck（`CHECK_API_URL=/api/v1/links/check`）。它的真实增量只有一件：**按校验结果过滤搜索结果**——去重 unique 链接、批量校验、丢掉失效的、保持 `merged_by_type` 与 `results` 结构一致、打统计日志（`pancheck.py:166-209`）。

而 pansou 自己就有 `POST /api/check/links`（`service/check_service.go`，状态机 + 按状态 TTL 缓存，覆盖 quark/uc/baidu/tianyi/123/xunlei/115/aliyun）。所以：

- **不要**引入 Python 服务，也**不要**再实现一套校验器。
- 在 QAS 侧写 ~50 行"过滤层"：`search → 去重 → Check → drop{state: bad} → 保留 locked/uncertain（可配） → 返回 + 统计`。
- **夸克链接优先用 QAS 自己的 `POST /api/share/validate`**（带 cookie，还能拿标题/文件数，`handlers_browse.go:80-115`），pansou 的 check 只在"非夸克盘"或"没配 cookie"时兜底。避免同一条链接被两套逻辑重复打上游。

### 3.7 API / MCP / UI 增量

```
GET  /api/search?kw=&verify=1&channels=&plugins=&cloud_types=quark&refresh=0    # 兼容现有，新增 verify 等参数
POST /api/search                                                                 # 同上，JSON body 用 pansou 的 SearchRequest 形状
POST /api/links/check   {items:[{disk_type,url,password}], proxy_url?}            # 对齐 pansou，返回 results[].state
GET  /api/pansou/health                                                          # 透出 liveness / tg 可达性 / 插件数
```

- `mode: "embedded" | "remote"`：`remote` 保留今天的 HTTP 适配器（`poc/source/search.go:289`），`embedded` 走 bridge。默认按配置存在性自动选。
- MCP：新增 `check_links`；`search_shares` 增 `verify`（默认 false，避免每次都打上游）。
- UI：设置页"搜索源"加模式切换、插件白名单、并发/缓存上限；搜索弹窗显示"已过滤 N 条失效链接"。
- 安全：`/api/links/check` 必须限流 + `items` 上限（pansou 自己限 256，`api/limits.go`），否则内置后 QAS 变成打上游的放大器。

### 3.8 风险与回退

| 风险 | 处置 |
| --- | --- |
| 二进制 +35MB，fpk 逼近 60MB | 插件白名单裁剪；必要时 `-ldflags "-s -w"`（QAS 已在用，见 `poc/fnos/build.sh`） |
| pansou 内存/goroutine 常驻拖慢 QAS | 冷启动才 `Init`；给 `config.AppConfig` 设并发上限；M5 记录常驻内存增量 |
| 上游破坏性升级（配置/env 改名） | 我们只用 `Search`/`Check` 两个入口 + 一个 overrides 函数，升级时 diff 收敛在这一层 |
| sonic/工具链再次踩坑 | 走 3.3-(b)，把 `util/json` 换 stdlib 后不再受 sonic 影响 |
| 内置后 search 阻塞 QAS 请求 | bridge 全部 `context` 化；`AsyncResponseTimeout` 保留，超时返回"处理中"并后台补缓存 |

---

### 3.9 新侧栏页「盘搜」：手动搜索 + 一键建任务

目标：pansou 内置后，侧栏多一个一级页面，能手动搜索、看过结果、直接建任务——不必先进"新建任务"再打开搜索弹窗。

**建任务的定位（务必照此实现）**：盘搜只是**入口**，不是第二套建任务流程。点「新建任务」等价于任务页的「新建任务」，打开的是**同一个 `TaskSheet`**、走**同一个 `onSave` → `/api/tasks`**、同样的字段校验与失败提示；盘搜唯一多做的是把搜索结果里的链接和标题**预填**进去（用户可改）。不要新增"搜索专用"的任务表单、字段集合或后端接口。

**现状**：搜索只作为任务面板的辅助弹窗存在（`features/SearchPreviewDialog.tsx`、`task-sheet/useShareSearch.ts`、`lib/api/search.ts`），没有独立页面。`Page` 只有 5 个值（`web/src/lib/types.ts:1`），路由白名单在 `hooks/useHashRoute.ts:5`，侧栏分组在 `components/layout/AppSidebar.tsx:22-29`。

**改动**：

1. **路由与侧栏**
   - `Page` 增 `"search"`（`lib/types.ts:1`）、`PAGES` 增 `"search"`（`useHashRoute.ts:5`）。
   - `workspaceItems` 在「任务」之后插 `{ page: "search", label: "盘搜" }`（`AppSidebar.tsx:22-27`）；`components/layout/menu-icons.tsx` 补一个图标 id（lucide `Search` / `Telescope`），激活态样式沿用现有分支，不新增样式。
   - `App.tsx`：按现有模式 `const SearchPage = lazy(() => import("./features/SearchPage"))`，页面 switch 里加 `page === "search"`。顶栏搜索框仍只服务任务页（`App.tsx` 的 `search={page === "tasks" ? query : null}`），盘搜页自带输入框，不动 Topbar。
2. **新页面 `features/SearchPage.tsx`**
   - 顶部筛选条：关键词输入（回车触发，不用 350ms 防抖）、网盘类型（默认只勾 `quark`，可多选 → `cloud_types`）、来源（全部 / TG / 插件 → `src`；可指定 `channels`、`plugins`）、`只显示有效链接`（默认开，走 3.6 的过滤）、`强制刷新`（→ `refresh`）。
   - 结果区：把 `useShareSearch` 的防抖 + `seq` 守卫抽成 `features/search/useSearchPage.ts`（页面与弹窗共用同一 API 调用）；结果卡片抽成 `features/search/ResultCard.tsx`，`SearchPreviewDialog` 改为复用它，**不要留两套卡片**。
   - 每条结果显示：标题、来源（`source` 频道/插件名）、时间、盘类型徽标、链接（有 `password` 时一并展示并可复制）、`tags`。
   - 每条动作：`新建任务`（主按钮）、`探查`（调 P1-4 的 `POST /api/share/summary`，就地展开集数 / 单集大小分布 / 是否含压缩包）、`校验`（调 `POST /api/links/check`，就地刷新 `state` 徽标）、`复制链接`。
   - 空态/错误态沿用 `EmptyState`、`AlertStrip`；搜索中给 skeleton；「0 结果」与「上游 502」文案分开。
3. **建任务链路：复用现有表单，只加预填**
   - `App.tsx` 的 `taskSheet` 状态从 `{open, task, autoSearch}` 扩为 `{open, task, autoSearch, seed?}`，`seed: {shareurl, taskname?}`——**只有这两个字段**，其余字段一律留空由面板默认值决定（`runweek`/`enddate`/`plugins`/`local_download` 等都不许预填，否则"普通新建"变成了"另一种新建"）。
   - `TaskSheet` 增可选 `seed` prop 并透传给 `useTaskDraft`（`features/task-sheet/useTaskDraft.ts:20` 现在固定 `emptyTask`），draft 初值取 seed；`seed` 为空时行为与今天完全一致。
   - `shareurl`：结果 URL 原样（带 `password` 时按 Quark 认的写法拼 `?pwd=`；`quark/client.go:134` `ExtractShareURL` 已解析 passcode，前后端写法保持一致即可）。
   - `taskname`：结果 `title` 去噪（去表情、`密码:`、多余标点与网盘前缀，截断 64 字）——只是省一次打字，用户可在面板里改。
   - 保存、失败提示、`runAfter`、删除入口全部复用 `handleSave` / `TaskSheet` 现有逻辑，不新增分支。
   - `savepath` 不预填、不新增设置项：沿用面板既有默认行为，由用户在面板里选。
4. **降级**
   - `searchReady === false`（`App.tsx` 现有判定：cloudsaver 或 pansou 至少一个可用）时，页面显示引导卡 →「设置 → 搜索源」。
   - `mode: "embedded" | "remote"` 对前端透明：两者都走同一个 `/api/search`。
5. **API 客户端**
   - `lib/api/search.ts` 的 `searchShares` 增可选参数 `{verify, channels, plugins, cloud_types, refresh}`；旧调用点（任务面板）不传即保持今天的行为。

**验收**：
- `#/search` 可直接打开、刷新后保持；侧栏出现「盘搜」且激活态与其它页一致；移动端收起侧栏行为不变。
- 关键词回车出结果；打开「只显示有效链接」后失效项消失，并显示"已过滤 N 条"。
- 点「新建任务」→ 打开的就是任务页那个面板：只有 `shareurl` 与 `taskname` 被填好，其余字段与"任务页 → 新建任务"逐项对照**完全一致**（同一组件、同一默认值）；保存后任务出现在任务页，全程不触发第二次搜索。
- 对比测试：同一份 seed 用"任务页新建并手填"与"盘搜一键建"各建一次，两个任务的字段（除 taskname 可改）与运行结果一致。
- 未配置搜索源时页面显示引导卡，不抛错误。
- `cd web && pnpm test && pnpm build` 通过；手测三档：空关键词、0 结果、上游 502。

**量**：M（2 人日，前端为主）

**依赖**：`/api/search` 的扩展参数与 `verify` 过滤（3.6、3.7）先落地；`探查` 依赖 P1-4；`只显示有效` 依赖 P3-M3。若 P3 排期靠后，本页可先接 `mode: "remote"` 对现有 pansou 容器跑通，再切 embedded——UI 不用改。

## 实施分工（文件所有权）

多 agent 并行时唯一的安全线是**一个文件只有一个负责人**。下表是写作用域；不在表里的文件默认不许改，需要时在报告里提出，由 lead 统一处理。

### 硬性纪律

1. 只改自己写作用域内的文件；`poc/go.mod`、`poc/go.sum` 在 pansou 波次之前一律不碰，不新增第三方依赖。
2. 新路由一律加进 `poc/server/routes_extra.go` 的 `registerExtraRoutes()`，**不要**改 `server.go` 的 `routes()` 路由表（唯一例外：`dl-queue` 负责 `server.go` 里队列构造/恢复那一小段）。
3. 不 `git commit` / `git push`；不留 `.tmp-*`、不留调试打印、不留 `TODO` 空壳。
4. 现有 JSON 字段只增不改、语义不变；前端旧调用点不传新参数时必须保持今天的行为。
5. 每份改动都要带测试：Go 进对应包 `*_test.go`，前端进 `web/src/test/`。
6. 报告固定格式：**改了哪些文件 → 对应需求条目 → 怎么验的（命令 + 结果）→ 遗留与风险**。

### 波次

| 波 | 任务 | 写作用域 | 覆盖需求 |
| --- | --- | --- | --- |
| 1 | `dl-queue` | `server/download_queue.go`、`download_handlers.go`、`downloads_test.go`、新增 `download_persist.go`、`server.go`（仅队列构造/恢复段）、`cmd_serve.go` | P0-1、P0-2、P0-3（后端） |
| 1 | `task-consistency` | `quark/config.go`、`quark/config_test.go`、`server/download_collect.go`、`server/download_transfer.go`、`server/run_exec.go` | P0-4 |
| 1 | `share-batch` | `server/handlers_browse.go`、`handlers_files.go`、新增 `handlers_share_tree.go`、`handlers_batch.go`、`routes_extra.go`、`quark/client.go` | P1-4、P1-2（云端） |
| 1 | `search-adapter` | `source/search.go`、`source/search_test.go`、`server/handlers_search.go` | P2-3 |
| 1 | `web-frontend` | `web/src/**`（含 `lib/types.ts`、`App.tsx`、`components/layout/*`、新增 `features/SearchPage.tsx`） | 3.9、P0-3（UI）、P2-1（编辑器 UI 预留） |
| 2 | `notify-events` | `notify/*`、`server/run_exec.go`（波 1 落地后再动） | P1-3 |
| 2 | `mcp-tools` | `mcp/tools.go`、`mcp/*_test.go` | P0-3（MCP）、P1-2（MCP） |
| 2 | `episodes` | `quark/config.go`（波 1 后再动）、`quark/pipeline.go`、`server/handlers_tasks.go` | P2-1 |
| 3 | `pansou-embed` | `poc/third_party/pansou/**`、新增 `poc/pansoubridge/**`、`go.mod` | P3 M0–M3 |
| 3 | `mcp-links` | `mcp/tools.go`、`server/routes_extra.go` | P3 M4（`check_links`） |

### 统一测试命令

```bash
# Go：必须用 Linux toolchain（Windows 上 local.go 的 syscall.Statfs 不存在）
wsl -d Ubuntu -e bash -lc 'export PATH=$HOME/.local/go/bin:$PATH GOPROXY=https://goproxy.cn,direct GOTOOLCHAIN=local; cd /mnt/e/dev/quark-auto-save/poc && go build ./... && go test ./... -count=1'
# 前端
cd web && pnpm test && pnpm build
```

基线（本轮已确认）：Go 8 个包全绿、web 11 个用例全绿。

### lead 审查清单

逐条对需求原文的"验收"；`verify`/`refresh` 语义是否只增不改；队列去重是否覆盖 running 批次与跨任务；新路由是否走 `s.auth`；是否有 goroutine/文件句柄泄漏；错误信息是否中文且不泄露 cookie；是否越界改了别人的文件；测试是否真的执行过（看输出而不是描述）。

### 3.10 插件清单与产出（21 个）

编译进二进制的插件全集在 `poc/pansoubridge/plugins.go`（空导入集合 + `DefaultPlugins` 两处，字母序一一对应）。设置页「搜索源 → 内置参数 → 启用的插件」可逐个启停（写 `source.pansou.embedded.plugins`，空=全部；改完重启生效）。

| 分组 | 插件 |
| --- | --- |
| 夸克专用（原有 8） | `quark4k` `quarkres` `quarksoo` `quarktv` `huban` `panlian` `pan365` `weibo` |
| Tier 1（实测稳定出夸克链接，2026-12-13 接入） | `melost` `yingso` `yunso` `ikantv` `haitunsou` `meitizy` `erxiaopan` `aipan` |
| Tier 2（偶发产出，一并接入） | `duoduo` `jutoushe` `xiaoyu` `kkv` `susu` |

**产出实测**（上游全量构建 73 插件、`cloud_types=quark`、`src=plugin`，按 `merged_by_type.quark[].source` 归因；每个关键词只跑一次，数字是"夸克链接条数"）：

| 插件 | 黑镜 | 沧元图 | 凡人修仙传 | 庆余年 |
| --- | --- | --- | --- | --- |
| `melost` | 87 | 49 | 62 | 74 |
| `yingso` | – | 21 | 24 | 24 |
| `yunso` | – | 3 | 10 | 32 |
| `ikantv` | 1 | 4 | 12 | 4 |
| `haitunsou` | – | 5 | 10 | 6 |
| `meitizy` | 7 | 1 | 4 | 6 |
| `erxiaopan` | 8 | 1 | 2 | 4 |
| `aipan` | 1 | 1 | 3 | – |

“–” = 没进该次前 8 名（可能是个位数，不是确定为零）。同一轮里我们原有的 8 个插件产出为 0–2 条（`quark4k` 有一次直接失败），这是这次扩插件的主要依据。

**仍然不要加**：`diduan`/`gying`（cloudscraper + goja，单条 +15 MB）；`dygang`/`nyaa`/`thepiratebay` 是磁力站，对夸克转存没意义。

**加插件的成本**：13 个新插件让二进制从 12.24 MiB 涨到 13.16 MiB（+0.92 MiB）。改完要同时动 `plugins.go` 的两处名单并重编译；设置页只能开关已编译的插件。

## 附 A · 原清单 13 条 → 本文档映射

| 原条目 | 去向 |
| --- | --- |
| `GET /api/downloads` 可观测 | P0-3（有，补 ETA/明细/位次） |
| pause/resume/cancel/priority | pause/resume/cancel 已有，见 0.1；priority → P1-1 |
| 队列去重 | P0-1 |
| `verify:"hash"` | **驳回**，理由见 P0-4 |
| `verify:"name"/"size"` + `refresh` | P0-4 |
| ffprobe 入库 + `/api/media/index` | P2-2（改成 CLI + 只读索引） |
| 多源 media 实体 + 集号归一化 + `upgrade` | P2-1（episodes 过滤器 + 临时任务糖；实体不做） |
| `share/tree` + `share/summary` + subpath 统一 | P1-4 |
| 批量文件操作 | P1-2 |
| 告警 webhook | P1-3（渠道已有，补事件） |
| 模板语法 + `\1`/`$1` 校验 | 已有，见 0.1；仅补保存时校验（并入 P2-1 的 episodes 编辑器） |
| 搜索 adapter 解耦（pansou/网盘直搜/本地索引） | P2-3 |
| 内置 pansou + pancheck + `plugin.go:1007` panic | P3（3.1–3.8） |
| 侧栏「盘搜」页：手动搜索 + 从结果预填建任务（同一 `TaskSheet`，本次追加） | P3-3.9（并入 M4） |

## 附 B · 不做清单

1. `verify:"hash"`：分享列表无摘要，成本等同重下。
2. 多源 media 实体 / 媒体库：QAS 不是媒体管理器，`episodes` + 临时任务能拿到 90% 收益。
3. 移植 pancheck（Python 代理层）：只移植它的过滤行为。
4. 下载回调里跑 ffprobe：会拖住队列。
5. 把 pansou 的 JWT 认证一起内置：认证统一走 QAS。
6. 直接挂 pansou 的 gin 路由到 `/pansou/*` 做全兼容：内置目标是"我们自己用 + 暴露够用的 API"，全兼容是另一件事，等有外部客户端依赖再说。
7. 搜索专用的建任务表单／字段／后端接口：盘搜只做入口与预填，建任务永远是同一个 `TaskSheet` + `/api/tasks`（见 3.9）。
8. 从搜索结果预填 `savepath`、`runweek`、`enddate`、插件配置："普通新建"的默认值必须保持唯一一份。
9. 多选结果批量建任务：一次一个，批量容易建出一堆重复目录，等有真实需求再说。

## 附 C · 验收命令

```bash
# Go 侧
cd poc && go vet ./... && go test ./... -count=1
# 队列相关
cd poc && go test ./server -run 'Download|Queue' -race -count=1
# 前端
cd web && pnpm test && pnpm build
# 打包
bash poc/fnos/build.sh          # 产物 qas_<version>_x86.fpk，记录体积
```

## 附 D · 工期

| 块 | 量 |
| --- | --- |
| P0（4 条） | 3 人日 |
| P1（4 条） | 3–4 人日 |
| P2（3 条） | 3–4 人日 |
| P3 内置 pansou（M0–M5，含 3.9 盘搜页） | 8–11 人日 |
| 合计 | 17–22 人日 |

建议顺序：P0-1 → P0-3 → P0-2 → P0-4 → P1-3 → P3-M0/M1（工具链风险最大，越早暴露越好）→ 其余。
