# Vendor：pansou（进程内嵌入版）

本目录是上游 [fish2018/pansou](https://github.com/fish2018/pansou) 的**源码副本**，为了让 QAS 在
自己的进程里直接调用 pansou 的搜索/校验（方案 A，见 `docs/qas-next.md` §3.2 与
`docs/pansou-embed-spike.md`）。它不是 `go mod vendor` 的产物，而是手工拷入 + 打补丁；
`poc/go.mod` 用 `require pansou v0.0.0` + `replace pansou => ./third_party/pansou` 把它接进来。

| 项 | 值 |
| --- | --- |
| 上游 | `https://github.com/fish2018/pansou` |
| commit | `221665fb2c9279f22af4684ea2d8c0c331eac1cc`（2026-10-12，"新增插件488run"） |
| 许可 | MIT。上游 `LICENSE` 原样保留在本目录；分发本仓库的二进制/源码时须保留该许可与版权声明 |
| 拷入规模 | 283 个文件（268 个 `.go`，123 个插件目录），3.9 MB |
| 模块名 | 上游 `go.mod` 的 `module pansou`（无域名）。只能本地 `replace`，发布/多机复用要 fork 改模块名 |

## 1. 拷入时去掉的内容

`.git/`、`.github/`、`bin/`、`audit/`（上游的安全审计测试，依赖它自己的测试夹具组织方式）、
`docs/`、`Dockerfile`、`docker-compose.yml`、`.dockerignore`、`.gitignore`，以及除根目录
`README.md` 之外的全部 `*.md`（插件目录里的 `html结构分析.md` 之类都是站点解析笔记，不是源码；
需要时按 §5 的方式重新 clone 即可）。

保留 `go.sum`：本目录同时是一个可独立构建的模块，"重新出现在 CI 里单独跑上游测试"这条
回归路径（§5）依赖它。主模块 `poc` 的依赖解析不会读它。

## 2. 为什么 vendor 而不是跑容器/子进程

一次编译一个二进制、无端口无进程、check 与 search 共享同一套缓存、bug 能在手里改。
代价是依赖面扩大（`poc/go.mod` 从 2 个依赖变 ~40 个，`go.sum` 133 行）与跟随上游 diff 的义务。
**gin 1.9.1 躲不掉**：`plugin/plugin.go` 为了 `PluginWithWebHandler` 直接 import gin。

## 3. 补丁清单（9 条，全部改动都在这里）

每处改动在代码里都带 `[QAS vendor patch n/8]`（前 8 条）或 `[QAS vendor patch 9/9]`（第 9 条）标记，`grep -rn "QAS vendor patch" --include=*.go .` 可全量定位。
行号是**打完补丁之后**本副本里的行号。

| # | 文件:行 | 改了什么 | 为什么必须改 |
| --- | --- | --- | --- |
| 1/8 | `util/json/json.go:3-31` | 删掉 `sonic.Config/Froze` 配置入口，`var API` 改成本包内的 `codec` 空结构体；包级 `Marshal/Unmarshal/MarshalString/UnmarshalString/MarshalIndent` 签名不变，实现转到 adapter.go | sonic v1.14.0 依赖 runtime 内部结构 `GoMapIterator`，go ≥1.26 已移除 → 在 go1.27.5 上**整个 pansou 编不过**（`sonic@v1.14.0/internal/rt/stubs.go:33: undefined: GoMapIterator`）。上游业务代码一律走 `pansou/util/json`，所以换这两个文件即可解耦，插件业务代码零改动 |
| 2/8 | `util/json/adapter.go:1-127` | 用 `encoding/json` 实现：`Decoder`/`Encoder` 改成指针别名，`NewDecoder` 一律 `UseNumber()`（对齐 `UseNumber:true`）；`Unmarshal` 走 Decoder 以便同样开启 `UseNumber`；新增 `escapeRawControlChars`，把 JSON 字符串里**未转义**的控制字符补成 `\u00XX` | ① `UseNumber`/`EscapeHTML` 语义必须保持（上游有 `TestUseNumberKeepsPrecisionInMap` 等用例）。② 标准库比 sonic 严：sonic 解码器不校验转义，"字符串里混裸换行"它也收。上游 `plugin/haitunsou` 正依赖这点（它把页面里 JS 单引号串的 `\n` 还原成真换行再当 JSON 解），不补这一步该插件的用例会红 |
| 3/8 | `plugin/plugin.go:1000-1012、1076、1142-1148` | `AsyncSearchWithResult` 里给 `doneChan` 加 `sync.Once` 收口 `closeDone func()`；`completeSearchInBackground` 的入参 `doneChan chan struct{}` → `closeDone func()`，两处 `defer` 都改调它 | 原代码两个 goroutine 各自"`select` 判空 + `close`"，非原子 → 偶发 `panic: close of closed channel`（本次复现：随机 3 个进程里 1 个 panic；详见 `docs/pansou-embed-spike.md` §3）。`doneChan` 在此函数内无读者，只是收尾标记 |
| 4/8 | `plugin/plugin.go:1060-1076`（`pending()`） | 把 `apiResponseCache.Store(..., Complete:false)` 挪到 `go completeSearchInBackground(...)` **之前** | 上游既有小 bug（不是你改吐出来的）：后台若毫秒级完成，两次 `Store` 会颠倒，`Complete=false` 覆盖掉 `Complete=true`，那条"已完成"的结果永远停在"处理中" |
| 5/8 | `config/config.go:160-181` | 新增 `func ApplyOverrides(func(*Config))`：`AppConfig == nil` 时先 `Init()`，然后让宿主整段覆盖字段 | 给"进程内嵌入"一个显式契约。不改上游也能做到（init 之后直接改 `config.AppConfig` 的字段即可），但把覆盖收敛到一处，M2 从 `config.json` 注入时不易漏字段 |
| 6/8 | `plugin/weibo/weibo.go:452`、`plugin/panlian/panlian.go:751`、`plugin/qqpd/qqpd.go:542`、`plugin/woniu/woniu.go:168`、`plugin/gying/gying.go:787` | 这 5 个插件的 `Initialize()` 里，存储目录来源从"只读 `os.Getenv("CACHE_PATH")`、缺省 `./cache`"改成"**先读 `config.AppConfig.CachePath`**，再退回环境变量，再退回 `./cache`" | 这 5 处绕过了 config，直接读通用环境名 `CACHE_PATH`，并 `MkdirAll` 出 `<CACHE_PATH>/<plugin>_users`。嵌入后 `os.Getenv` 拿到的是宿主启动脚本的全局 export，而宿主显式指定的落点只在 `config.AppConfig` 里 → 不修就会在仓库里/在错误位置生成目录（本次实测复现过：`./cache/weibo_users` 与被污染的 `/tmp/...` 都被创建）。当前白名单只用 weibo/panlian，另外 3 个也一并修掉，免得以后加插件时再踩 |
| 7/8 | `service/check_service.go:66-84`（`NewCheckService`） | 校验状态库（bbolt）路径从写死的 `filepath.Join(".", "cache", "check_cache.db")` 改成跟随 `config.AppConfig.CachePath`，为空才退回原值 | 与 6/8 同类：`./cache` 在 fpk 里是 mount 点，不可靠；不修则内置后任何一次 `NewCheckService` 都会在当前目录造出 `./cache/check_cache.db`（实测复现过） |
| 8/8 | `config/config.go:24-32`（新增 `EnvProxyDisabled` 字段）、`util/http_util.go:109-116`（`describeProxy`）、`util/http_util.go:232-258`（`ProxyFuncForTransport`）、`util/http_util.go:260-295`（`applyProxyFunc` + 新增 `envProxyDisabled`/`proxyFuncForHost`） | 加一个"未配置 ProxyURL = 直连"的开关：`config.EnvProxyDisabled` 为 true 时，`applyProxyFunc`/`ProxyFuncForTransport` 不再把选择器接到 `http.ProxyFromEnvironment`，而是返回恒 nil；`ProxyFuncForTransport` 同时改成**请求时**才解析代理；启动日志的 `describeProxy` 同步改为"直连（宿主已禁用环境变量代理）" | **代理是"清空 config 字段"关不掉的东西**：`http.ProxyFromEnvironment` 读进程环境变量（且按 env 缓存），所以嵌入方把 `ProxyURL/HTTPProxyURL/HTTPSProxyURL/NoProxy` 全清空后，fpk 只要全局 export 了 `HTTP_PROXY`，内置搜索仍会全部走那个代理。三个入口（DefaultTransport、共享 client、50 多个插件自建的 Transport）只能从 `proxyFuncForHost` 这一个落点统一接管；`describeProxy` 不改就会打出"代理=标准环境变量"这种与实际 selector 自相矛盾的行。**延迟解析是必需的**：那 50 多个插件在各自包 `init()`（`config.Init` 之前）就调用 `ProxyFuncForTransport()` 把返回值装进 `Transport.Proxy`，函数若在调用当时定案，该 Transport 会永远认环境变量——实测 `quarktv` 在死代理 `HTTP_PROXY=127.0.0.1:9` 下 602ms 立刻失败，改成请求时解析后同一条用例 4.7s 正常返回 2 条结果。副作用：代理解析失败从"打日志 + 退回环境变量代理"改为把错误返回调用方（配置错误显式失败，而不是悄悄换一条出口）。bridge 侧再用 `pansoubridge/proxy.go` 把已装好的两个对象（DefaultTransport / 共享 client）重钉一遍，并让 `Health()` 探实际 selector 报值 |
| 9/9 | `service/search_service.go:1292-1315`（`mergeResultsByType`） | 生成 `orderedLinks` 时用 `seenOrdered` map 记录已加入 URL，替代对 `orderedLinks` 的线性查重（O(L²)→O(L)）；同时把 result 级且与 link 无关的插件查询、`source` 计算、Telegram 正文小写匹配提到链接循环外，保留首次出现顺序、`linkTypeMap` 首次 Type 归属与逐 link 标题/关键词过滤 | QAS 每次内置搜索/缓存命中都会走这里；大结果集下 `orderedLinks` 的二次遍历占 CPU，且同一 result 的所有链接重复做插件查找与 `ToLower`。输出与排序完全不变，只去掉重复工作 |

**新增文件（非上游）**：

| 文件 | 作用 |
| --- | --- |
| `plugin/plugin_done_race_test.go` | 补丁 3/8 + 4/8 的回归门：双人门复现两路同时收尾（`-race` 下更易触发），并守住"超时后后台补跑仍写完整缓存"。上游没有对应用例，升级后重跑它就是回归门 |
| `util/json/adapter_qas_test.go` | 补丁 2/8 的守卫：合法输入不被改写、裸换行能被修好且能解出原文、字符串边界外的空白不被误转义 |
| `service/merge_results_test.go` | 补丁 9/9 的回归与基准：首次出现顺序、较新时间覆盖、Type 首次归属、cloudTypes 过滤，以及标题/正文/插件 SkipServiceFilter 过滤语义 |

## 4. 两条硬规矩

1. **不要用 `-tags sonic` / `-tags "sonic avx"` 构建**（`poc/fnos/build.sh`、CI、本地命令都一样）。
   那个 tag 会把 `bytedance/sonic` 重新拉回编译图，在 go ≥1.26 上直接编不过。
   默认构建里 sonic 不参与编译：`cd poc && go list -deps ./... | grep bytedance` → 0 行。
   `go.sum` 里仍有 sonic 的条目（gin 的 go.mod 要求它），那只是模块图，不是编译图。
2. **插件裁剪只由 `poc/pansoubridge/plugins.go` 的空导入集合决定**，与上游 `main.go` 无关。
   当前白名单 8 个：`quark4k`、`quarkres`、`quarksoo`、`quarktv`、`panlian`、`pan365`、`huban`、`weibo`。
   **不要加 `diduan`、`gying`**：这两条 import `github.com/Advik-B/cloudscraper`（内置 goja JS 引擎），
   实测单条 +15 MB（全量 35.4 MiB → 去这两条 20.8 MiB）。真要加，先做一次体积预算评估。
   同一份清单在 `poc/pansoubridge/plugins.go` 的 `DefaultPlugins` 里有一份，改一处就要改两处。

## 5. 复跑 / 重放（升级上游时照这个走）

```bash
# 1) 取上游源码到临时目录（别在仓库里 git clone）
cd /tmp && rm -rf pansou-src
git clone --depth 1 https://github.com/fish2018/pansou pansou-src
cd pansou-src && git fetch --depth 1 origin <新 commit> && git checkout <新 commit>

# 2) 按 §1 的规则拷进来
dest=/path/to/quark-auto-save/poc/third_party/pansou
rsync -a --exclude ".git/" --exclude ".github/" --exclude "bin/" --exclude "audit/" \
  --exclude "docs/" --exclude "Dockerfile" --exclude "docker-compose.yml" \
  --exclude ".dockerignore" --exclude ".gitignore" ./ "$dest/"
find "$dest" -name "*.md" ! -path "$dest/README.md" -delete

# 3) 重放 §3 的 8 条补丁（代码里搜 "QAS vendor patch" 即可对照；新补丁沿用同一编号风格）

# 4) 验收（go1.27.5 / linux，GOTOOLCHAIN=local）
export PATH=$HOME/.local/go/bin:$PATH GOPROXY=https://goproxy.cn,direct GOTOOLCHAIN=local
cd "$dest" && go build ./... && go test ./... -count=1        # 上游全量用例（含本目录新增的回归门）
cd /path/to/quark-auto-save/poc && go build ./... && go vet ./... && go test ./... -count=1
```

升级时值得先看的三个点：
- `util/json` 的 `Decoder/Encoder` 是否改回值类型（标准库是 `*Decoder`/`*Encoder`）。
- `plugin/plugin.go` 的 `AsyncSearchWithResult`/`completeSearchInBackground` 是否被重写（补丁 3/8 的落点）。
- 新版本是否又有插件在 `Initialize()` 里直接读 `CACHE_PATH`（`grep -rn 'CACHE_PATH' plugin/`）。
- 代理是否仍在 `proxyFuncForHost` 这一个落点收口（补丁 8/8）：`grep -n "proxyFuncForHost\|ProxyFromEnvironment" util/http_util.go`，
  期望 `ProxyFromEnvironment` **只剩**在 `BuildProxyFunc` 的环境变量分支里，且被 `EnvProxyDisabled` 短路。
  这条最容易在"上游重写了 util/http_util.go"时静默丢回环境变量代理上。
  另外必须确认 `ProxyFuncForTransport()` 仍是**延迟解析**（函数体里才读 `config.AppConfig`）：
  否则 `quarktv`/`huban` 这类在包 `init()` 里建 Transport 的插件会把环境变量代理重新带回来，
  回归门是 `pansoubridge` 的 `TestProxySelectorCreatedBeforeInitStaysDirect`。

## 6. 我们欠上游的（潜在 PR 清单）

1. `plugin/plugin.go` 的 `doneChan` 双 close（补丁 3/8）——真 bug，建议直接 PR。
2. `pending()` 里 `Store(Complete:false)` 与 `go completeSearchInBackground` 的顺序（补丁 4/8）——真 bug。
3. 5 个插件绕过 config 直接读 `CACHE_PATH`（补丁 6/8）——真 bug（独立部署时改了 `CACHE_PATH`，账号库还留在 `./cache`）。
4. `service/check_service.go` 的校验库写死 `./cache`（补丁 7/8）——同上。
5. `plugin/haitunsou` 会把 JS 字符串里的 `\n` 还原成裸换行再当 JSON 解（只有 sonic 能收）——潜在 PR：
   在 `decodeJSSingleQuotedString` 里直接产出合法 JSON 文本，而不是靠我们这层 `escapeRawControlChars` 兜着。
6. `config.Init()` 无条件 `debug.SetGCPercent(50)`（默认值不是 Go 的 100）且 `OPTIMIZE_MEMORY` 默认开——
   对独立进程无所谓，对"被嵌入"是进程级副作用。建议上游把 GC 设置做成可关（`GC_SETTING_ENABLED=0`），
   我们这边先在 `pansoubridge.Init` 里快照/恢复。
7. 上游 `go.mod` 模块名是裸 `pansou`（无域名），无法被 `go get`，"内置"只能本地 `replace`。
   若上游愿意改成 `github.com/fish2018/pansou`，我们这边就能去掉 `replace`。
8. **代理选择藏在 `http.ProxyFromEnvironment` 里，嵌入方无法只靠 config 关闭**（补丁 8/8）。
   `util.BuildProxyFunc` 在"没配 ProxyURL"时返回的是 `http.ProxyFromEnvironment`，它读的是
   进程环境变量（`HTTP_PROXY/HTTPS_PROXY/NO_PROXY/ALL_PROXY`，且按 env 缓存一次）。这意味着：
   (a) 宿主把 `config.Config` 里的四个代理字段全部清空**不代表直连**；
   (b) 只要上层进程里有全局 `export HTTP_PROXY`，内嵌的 pansou 就会整体走那个代理；
   (c) 一个进程里只要先有一次请求触发过 `ProxyFromEnvironment`，之后再改环境变量也不生效。
   建议上游把"代理来源"显式化：`config.ProxyDisabled`（或 `ProxyMode: none|env|explicit`），
   让"直连"成为一种可表达的状态，而不是"没配置"的副作用。我们这边先加
   `config.EnvProxyDisabled` 并把这个开关接到 `proxyFuncForHost` 这一个落点（见补丁 8/8）。

## 7. 与我们相关但不属于本目录的语义差异

`encoding/json` 与 sonic 的可观察差异（都记在补丁 1/8、2/8 的注释里）：

- map key 顺序：标准库总是排序，sonic 按原顺序。只影响输出字节序，反序列化无差别。
- 尾部垃圾：`Unmarshal` 现在走 `Decoder.Decode`，输入末尾的垃圾数据不再报错（只读第一个值）。
  上游调用点都以整块响应体为输入，未发现依赖该检查的地方。
- 转义宽容度：已用 `escapeRawControlChars` 补齐到 sonic 的水平（见补丁 2/8）。
