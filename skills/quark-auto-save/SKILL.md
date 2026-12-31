---
name: quark-auto-save
description: 通过 HTTP API 管理 QAS 控制台（夸克自动转存 / quark-auto-save）：新增与修改追更任务、判断一次性还是订阅、修复失效分享链接、立即运行并跟日志、整理网盘文件。触发词：夸克转存、夸克订阅、auto-save、pan.quark.cn 链接、QAS 任务。
metadata:
  openclaw:
    emoji: "💾"
    homepage: "https://github.com/latte03/quark-auto-save"
    requires:
      env:
        - QAS_BASE_URL
        - QAS_TOKEN
      anyBins:
        - python3
    primaryEnv: QAS_TOKEN
---

# QAS 控制台

QAS 是一个自托管的夸克网盘转存服务：一个**任务** = 一个分享链接 + 保存路径 + 命名规则 + 运行时刻，按排程把新文件转存到网盘目录，并可触发本地下载与媒体库刷新。本技能通过它的 HTTP API 操作，不碰服务器上的文件。

## 前置

| 变量 | 说明 |
| --- | --- |
| `QAS_BASE_URL` | 必填，例如 `http://192.168.1.10:8710`（fnOS 应用的固定端口） |
| `QAS_TOKEN` | 推荐。服务端 API token，`GET /api/config` 里的 `api_token`（控制台「设置 → 外部接入」也会展示） |
| `QAS_USER` / `QAS_PASSWORD` | 没有 token 时用 WebUI 账号登录（会话只在本次调用内有效） |

脚本：`python3 {baseDir}/scripts/qas_client.py <命令>`，仅用标准库，无需安装依赖。

如果 agent 支持 MCP（Claude Code、Cursor 等），也可以不装脚本，直接接入 `http://<host>:8710/mcp` + API token（Streamable HTTP），见项目 README 的「外部 Agent 接入」。

## 命令

```bash
python3 qas_client.py status                      # 任务数 / 失效数 / 当前运行
python3 qas_client.py tasks                       # 任务列表（精简字段）
python3 qas_client.py tasks --json                # 完整字段
python3 qas_client.py task "任务名"                # 单任务完整字段
python3 qas_client.py magic                       # 魔法规则：id / 名称 / 正则
python3 qas_client.py share "<shareurl>"          # 分享内容 + 命中/改名/已存在预览
python3 qas_client.py validate "<shareurl>"       # 链接是否还能打开
python3 qas_client.py add '{"taskname": "...", ...}' [--run --write]
python3 qas_client.py update "任务名" '{"savepath": "/new/path"}'
python3 qas_client.py rm "任务名" --yes
python3 qas_client.py archive "任务名" [--undo]   # 归档 / 取消归档（只读保留，不删任务）
python3 qas_client.py run "任务名" [--write] [--wait]
python3 qas_client.py run --all [--write]
python3 qas_client.py run --payload @task.json [--write --wait]   # 临时任务，不入库
python3 qas_client.py browse "/影视/剧集"
python3 qas_client.py search "关键词" [--deep] [--cloud-types quark,uc,aliyun,mobile,guangya]
python3 qas_client.py resolve <result_id> [--disk-type quark]   # 下歌吧候选按需取真实链接
python3 qas_client.py runs --limit 5
python3 qas_client.py log <run_id> [--tail 40]    # 已结束的运行
python3 qas_client.py watch <run_id>              # 跟随运行中的日志
python3 qas_client.py sign [--wait]               # 全部账号签到
python3 qas_client.py mkdir "/影视/新目录"
python3 qas_client.py rename "/影视/a.mkv" "b.mkv"
python3 qas_client.py rm-file "/影视/a.mkv" --yes
python3 qas_client.py config [--full]             # 配置（永不输出 cookie / token）
python3 qas_client.py config-set '{"run_logs": {"keep": 30}}'
python3 qas_client.py notify-test | downloads | session
```

JSON 参数都可写成 `@文件路径`。

## 任务字段

```json
{
  "taskname": "示例剧集",
  "shareurl": "https://pan.quark.cn/s/abc123",
  "savepath": "/影视/剧集/示例剧集",
  "magic_id": "m3f2a1b0",
  "pattern": "",
  "replace": "",
  "runweek": [1, 2, 3, 4, 5, 6, 7],
  "runtime": ["20:00", "22:30"],
  "mode": "once",
  "enddate": "",
  "update_subdir": "",
  "ignore_extension": false,
  "download_only": false,
  "disabled": false,
  "local_download": { "enable": true, "dir": "/vol1/1000/media/tv" },
  "addition": { "emby": { "enable": true, "server": "http://emby:8096", "apikey": "..." } }
}
```

- **必填**：`taskname`、`shareurl`、`savepath`（不能是 `/`）；`download_only` 任务例外，见下。
- **追更任务**：传 `watch` 对象后 `shareurl` 可以为空，不再执行魔法正则与插件。`watch.title`、年份、季、别名用于主体匹配，`watch.keywords` 只扩展搜索。默认 `auto_save=false`：定时运行只预览，手动运行或开启 `auto_save` 才转存。示例：
  ```json
  {"taskname":"天赋","savepath":"/自动追更/天赋","watch":{"kind":"tv","year":"2026","season":1,"skip_units":"1-5","auto_save":false}}
  ```
  服务端会生成只读 `id` 并把最近结果作为只读 `watch_state` 返回；更新任务时保留 `id`，不要把 `watch_state` 写回。
- `shareurl`：`https://pan.quark.cn/s/{id}`，带子目录时用 `#/list/share/{fid}`。
- `runtime`：`HH:MM` 列表，**任务自己的运行时刻**；没有全局排程。
- `runweek`：`1`=周一 … `7`=周日；缺省视为每天。
- `mode`：留空 = 定时追更；`once` = 仅执行一次。一次性任务跑完会保留在列表里并标记完成（`once_done_at` 由服务端写，不要手工设置），「运行全部」会跳过它们；改动其内容后重新变为待执行。
- `enddate`：`YYYY-MM-DD` 截止日期（含当天），过了日期任务停止运行。
- `download_only`：`true` 时为**仅下载任务**：`savepath` 变为网盘**源目录**（必须已存在），`shareurl` 留空，魔法正则与插件不参与；每次运行递归扫描源目录，把云端有、本地缺的文件下载到 `local_download.dir`（必须开启）。适合把手动转存好或其他途径进入网盘的文件自动落到 NAS。
- `disabled`：`true` 时停用任务——不参与定时调度与「运行全部」，但仍可手动指定运行；停用任务的 `status` 显示为 `paused`。
- `archived_at`：由归档接口（`archive` 命令）写入，**不要手工设置**。非空表示任务**已归档**：从默认列表隐藏、退出调度与「运行全部」，且**只读**——编辑（`update`）与运行（`run`）都会被服务端拒绝；先 `archive "任务名" --undo` 取消归档才能恢复可编辑/可运行。归档只保留任务与历史，不删除文件；对应 `status` 为 `archived`。若服务端开启 `task_archive.auto_once`（见配置一节），一次性任务成功完成后会自动写入 `archived_at`。
- 任务列表里的 `status`：`tracking`（追更中）/ `waiting`（今天不在运行日）/ `once`（待执行的一次性）/ `once_done`（已完成的一次性）/ `banned`（分享失效）/ `done`（过了截止日）/ `paused`（已停用）/ `archived`（已归档）。`archived` 优先级最高：任务同时被停用、失效或已完成时，归档后也显示 `archived`。`index`、`next_run`、`next_run_at`、`latest`、`progress`、`magic_name` 都是服务端派生的显示字段，回传任务时不要带上。
- `magic_id` + `pattern`/`replace`：二选一。用规则时只填 `magic_id`，`pattern` 留空；`pattern` 里写裸正则（不是规则名）。改名规则只改 `name`，不会影响任务。
- `update_subdir`：只追某个子目录（如 `S02`）；`ignore_extension`：判断「已存在」时忽略扩展名。
- `local_download`：任务级本地下载开关、目录与 `overwrite`（同名覆盖，默认关），目录需在管理员已授权范围内。开启后每次运行做两次增量：先转存网盘里新增的文件，再扫描保存目录，把云端有、本地没有的文件补下载。一次性任务要等下载队列跑完才会标记完成。
- `addition`：插件块，键见下。

### 魔法变量（写进 `replace`）

| 变量 | 含义 |
| --- | --- |
| `{TASKNAME}` | 任务名 |
| `{I}` | 组内序号（01、02…） |
| `{EXT}` | 扩展名 |
| `{CHINESE}` | 中文片段 |
| `{DATE}` / `{YEAR}` | 日期参数 / 年份 |
| `{S}` / `{SXX}` | 季号（1 / S01） |
| `{E}` | 集号 |
| `{PART}` | 上中下 / 一二三 |
| `{VER}` | 版本（如「国语版」） |

没有匹配到变量的文件不会被转存——先用 `share` 看 `renamed` 是否符合预期，再落库。

### 插件（`addition` 的键）

`emby`、`plex`、`fnv`（飞牛影视 v1）、`fnv_refresh_v2`（v2）、`alist`、`alist_strm_gen`、`alist_strm`、`alist_sync`、`aria2`、`auto_unarchive`、`smartstrm`。各插件字段见 `tasks --json` 里的 `task_plugins_default`，不要凭空编字段。

## 工作流

### 1. 从分享链接建任务

1. `validate "<shareurl>"`：`ok=false` 就换链接。
2. `share "<shareurl>"`：看标题、目录结构、文件量；压缩包单文件时优先选它并配合 `auto_unarchive`。
3. 与已有任务对齐习惯：`tasks --json` 看同类任务的 `savepath` / `magic_id` / `runtime`，新的保存路径和命名要与之一致。
4. 需要改名时先验证：`share "<shareurl>" --task '{"taskname":"...","magic_id":"..."}'`，确认 `renamed` 列正是想要的最终文件名。
5. 落库：`add '{...}'`。订阅型再加 `--run --write` 跑首轮（不加 `--write` 只演练）。

### 2. 定时追更还是只跑一次

- 连载、会更新 → 不设 `mode`，给 `runtime`（通常与同类任务一致）。
- 完结合集、单部电影 → `"mode": "once"`，`add` 时直接 `--run --write`。
- 一次性任务跑完后会变成 `once_done`：**不用删**，用 `archive "任务名"` 收进「已归档」（只读保留，以后想改/重跑先 `--undo`）；或设置 `task_archive.auto_once` 让它完成后自动归档。
- 拿不准就问一句：完结/连载决定它会不会长期占一条排程。

### 3. 修复失效链接

1. `tasks` 里 `status` 为 `banned`（即 `shareurl_ban` 非空）的优先处理。
2. `browse "<savepath>"` 看已存文件名与最新集号。
3. `search "<任务名>"` 找候选，逐个 `share` 验证：格式要与已有文件一致（`mkv` 对 `mkv`），集号要覆盖到已有最新集之后。
   如果候选来自下歌吧（`resolve_required=true` 且只有 `result_id`），先 `resolve <result_id>` 换出真实分享链接，再执行 `share`；只解析用户选中的候选，避免消耗 15 次/分钟的取链额度。
4. `update "任务名" '{"shareurl":"<新链接>","pattern":"","magic_id":"..."}'`——需要保持命名一致时再调规则。
5. `run "任务名" --write --wait`，看日志确认新增集数。

### 4. 网盘已有目录同步到本地

用户想把网盘里**已有目录**（手动转存好、或其他途径进入网盘的文件）自动下载到 NAS，且不想填分享链接时：

1. `add '{"taskname":"...","savepath":"/网盘/源目录","download_only":true,"local_download":{"enable":true,"dir":"/vol1/1000/media/..."},"runtime":["08:00"]}'`
2. `run "任务名" --wait`（演练默认）：日志会列出「将下载 N 个文件」，先核对清单。
3. 确认后再 `--write` 真正下载。文件名保持网盘原名；一次性同步完可把 `mode` 设为 `once`。

### 5. 运行与排错

- 一次只能跑一轮：`status` 的 `active_run` 非空时先 `watch` 它，或等结束。
- 跟日志：`run ... --wait`；历史：`runs` → `log <id> --tail 40`。
- 转存失败先看日志里的分享链接与正则报错，再决定改链接还是改规则。

### 6. 配置

可写键：`cookie`、`crontab`、`push_config`、`plugins`、`magic_regex`、`source`、`local_download`、`run_logs`、`task_archive`。`cookie` 一律不通过 CLI 写（脚本会拒绝），扫码登录在控制台做。

- `task_archive`：`{"auto_once": true}` 表示一次性任务成功完成后自动归档（默认 `false`）。
- `source`：搜索源。`pansou.mode` 为 `auto` / `embedded` / `remote`：`remote` 时搜索请求（含 `search` 命令）走远程 PanSou 实例；`embedded` 只用进程内置 pansou；`auto` 内置优先、内置不可用且配置了远程实例时降级到远程（内置已编译 **73 个源**，默认全启用；用 `pansou.embedded.plugins` 白名单裁剪，改完需重启服务端才生效）。`cloudsaver` 的账号/Token 按现有结构填写即可。`xiageba` 是默认关闭的第三方搜索源：支持 quark / baidu / xunlei / guangya / mobile / uc / aliyun，搜索只返回候选元数据，取真实链接要通过 `resolve` 或 MCP `resolve_search_result` 按需调用；该站限流为搜索 30 次/分钟、取链 15 次/分钟，关键词会发送给第三方站点，只适合个人低频使用。

## 输出

- `OK` 或 `OK <单行 JSON>`：成功；列表类命令已做字段裁剪，`--json` 才是全量。
- `ERROR: 原因`：失败，命令以非 0 退出。
- `log` / `watch`：先一行 JSON 摘要，随后逐行日志。

## 边界

- 默认演练：不写 `--write` 不会真的转存；`rm` / `rm-file` 必须显式 `--yes`。
- 不要打印或回显 cookie、`api_token`、推送密钥；需要凭据时让用户在控制台操作。
- 不要改 `webui` 密码，也不要直接删服务器上的配置文件。
- 删除任务不会删除已转存的文件；删除网盘文件是进回收站，仍属破坏性操作，先说明再执行。
