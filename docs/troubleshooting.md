# 排错：三个「看起来像 bug」的现象

> 记录来源：2026-12-13 用户实测反馈（0.5.3 上架后）。三条都在 0.5.4 修完，改的是
> 提示与状态码，不改变任何默认行为（索引路径规则、鉴权口径、转存是否递归都没动）。

## 1. `qas probe` 写了索引，`/api/media/index` 仍报「索引不存在」

**症状**：在普通 shell 里跑 `qas probe -dir /vol2/1000/影视`，索引落到
`/vol1/@appdata/deepseek.harness/media-index/`，而 API 只读
`/vol1/@appdata/qas-console/media-index/`。

**原因**：`TRIM_PKGVAR` 是 fnOS **按应用**注入的环境变量。在别的应用的 shell（或
别的应用拉起的子进程）里跑 probe，它会指向那个应用的 `@appdata`，probe 就照着写了。
两个目录算出来的 `<root-hash>.json` 文件名一样，所以看起来"文件名对、目录不对"。

**现在的行为**：

- probe 摘要前固定打一行 `数据目录 <dir>（来源 …）`，来源取值
  `-appdata` / `QAS_APPDATA` / `TRIM_PKGVAR` / `serve -data` / 用户缓存目录 / 临时目录；
- `-json` 时这行与警告走 stderr，JSON 里额外有 `appdata`、`appdata_from`；
- `TRIM_PKGVAR` 指向的不是 `qas`/`qas-*` 目录时，多打一条 ⚠ 警告，直接给出
  `-appdata <serve 的 -data 目录>` 的修法；
- `/api/media/index` 的 404 文案里带服务端数据目录、`-appdata` 用法与索引文件全路径。

**处理**：

```bash
qas probe -dir /vol2/1000/影视 -appdata /vol1/@appdata/qas-console
# 或 QAS_APPDATA=/vol1/@appdata/qas-console qas probe -dir …
```

## 2. 服务刚重启时工具回 `{"message":"未登录","success":false}`

**症状**：重启后几十秒内 `search_shares`、`pause_download` 之类的调用偶发失败，之后自愈。

**原因**：这三件事原来都压在同一句"未登录"上——请求没带凭据、凭据不匹配、
配置里的 WebUI 账号还没就绪。用户没法判断该改客户端配置还是该等。

**现在的行为**（`poc/server/auth.go`）：

| 情况 | 状态码 | 文案 |
| --- | --- | --- |
| 配置里还没有 WebUI 账号密码（初始化中） | `503` + `Retry-After: 5` | 服务正在初始化：配置里还没有 WebUI 账号密码，请稍后重试 |
| 请求完全没带凭据 | `401` | 未登录：请求没有带凭据（`Authorization: Bearer <token>`，或先 `POST /api/login` 拿会话 Cookie） |
| 带了凭据但不匹配 | `401` | 凭证无效：API token 与本机 WebUI 账号不匹配（改过 WebUI 密码后需要在客户端更新 token，会话过期请重新登录） |

**处理**：看到 503 就等几秒重试；看到「没有带凭据」是客户端没配 header；看到
「凭证无效」按提示更新 token（`设置 → 外部接入` 里能看到当前值）。

## 3. 对分享顶层跑 `run_tasks`，结果「0 文件待转存」

**症状**：分享把正片放在 `第 1 季 - xxx/` 这类子目录里，任务顶层匹配到 0 个文件，
日志只有一句"没有新的转存任务"。

**原因**：pattern 匹配的是**文件名**，子目录名匹配不上就被整棵跳过（这是既有行为，
不自动递归：递归会让保存路径、集号过滤和去重规则全部变得不可预期）。

**现在的行为**：0 文件且顶层存在未匹配的子目录时，运行日志多一条提示——

```
提示：分享顶层只有子目录（第 1 季 - 2160p WEB-DL H265 DDP 2.0），本次 0 个文件可转存；
文件在子目录里，请把分享链接带上子目录
（https://pan.quark.cn/s/2463d5445e8d#/list/share/229b9813486a4bbd89b1bbd081411bd4-第 1 季 - 2160p WEB-DL H265 DDP 2.0）
或把任务 startfid 指到 229b9813486a4bbd89b1bbd081411bd4，再跑一次
```

分享 id 取自任务自己的 `shareurl`（0.5.5 起填真值，此前是 `<id>` 占位符），
所以整条链接与 fid 都能直接复制去改任务。

配了 `update_subdir` 的任务另有文案，提示"正则没匹配上顶层子目录"，避免让用户去
加他早就配过的东西。

**处理**：三选一——分享链接带 `#/list/share/<fid>-<名字>`；任务里填 `startfid`；
或用 `update_subdir` 走子目录追更。三条都不会改变顶层转存的默认语义。
