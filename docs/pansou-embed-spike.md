# P3 spike 报告：pansou 内置可行性（task-9）

> 工作目录：`poc/.tmp-pansou-spike/`（只在这里动手，本仓库 `poc/go.mod`、`poc/go.sum` 与 `poc/` 下既有源码**一字未改**，也未 git commit）
> 环境：WSL2 Ubuntu + `/home/agan/.local/go` = **go1.27.5 linux/amd64**，`GOPROXY=https://goproxy.cn,direct`
> 上游：`https://github.com/fish2018/pansou` HEAD `221665fb2c9279f22af4684ea2d8c0c331eac1cc`（2026-10-12，"新增插件488run"）

**一句话结论：方案 A（vendor + 进程内）可行，可以进 M1。** 工具链耦合已经彻底解掉（在 go1.27.5 上 `go build ./...` 全绿），`panic: close of closed channel` 有稳定复现器并已用 `sync.Once` 修掉，体积代价比预期小得多：**白名单 8 个插件时整个嵌入二进制 11.4 MiB（`-s -w`）**，全量才 25.3 MiB；真正的体积大头不是"插件多"，而是 `diduan`/`gying` 两个插件拉进来的 cloudscraper(goja)，单这两条 ≈ 15 MB。

---

## 0. 目录里有什么

| 路径 | 内容 |
| --- | --- |
| `pansou/` | 上游副本（已改 4 个文件 + 加 1 个测试，见 §5 的 `git status`） |
| `baseline/` | 改动前的原始文件：`json.go.orig`、`adapter.go.orig`、`plugin.go.orig`、`plugin.go.fixed`、`main.go.orig`。可直接 `diff` 复核 |
| `build-metrics.sh` | 三档裁剪 + 冷/热构建耗时 + 体积，一键复跑（会临时改副本的 `main.go`，跑完还原） |
| `plugin-size-scan.sh` | 逐插件体积贡献扫描（0 空导入基线 + 每次只加一个插件） |
| `embedtest/` | **进程内嵌入最小验证**：`require pansou v0.0.0` + `replace pansou => ../pansou`，起 `/api/health` |
| `embedtest-mvs/` | 依赖版本合并验证：模拟 QAS 的 `regexp2 v1.12.0` 与 pansou(goja) 的 `v1.11.4` 撞车 |
| `logs/` | `build-metrics.txt`、`plugin-size-scan.tsv`、三档 health JSON、embedtest 日志、env 名单 |
| `bin/` | **已删**（260 MB，按 AGENTS.md 判据"一条命令可重建"）。重跑 `bash build-metrics.sh all` 即恢复 |

---

## 1. clone（步骤 1）

- `git clone --depth 1` 6.5s 完成；107 个 `.go` 目录、`plugin/` 下 **113 个插件目录**。
- `main.go` 里 **75 个生效的空导入 + 3 个被注释掉**（`erxiao`、`jupansou`、`qupanshe`）——`docs/qas-next.md` 3.1 写的"78 个"其实是这三行加起来的总行数，真正参与编译的是 **75** 个。这点影响裁剪口径，记一下。
- `go.mod`：`module pansou`、`go 1.25.0`；直接依赖 gin 1.9.1、bytedance/sonic 1.14.0、bbolt 1.4.0、goquery 1.8.1、golang-jwt、cloudscraper（内置 goja）。

---

## 2. 工具链解耦（步骤 2）：方案 (b) 通过，不需要锁 go1.25

### 2.1 失败原文（原版，go1.27.5）

```
$ go build ./...
# github.com/bytedance/sonic/internal/rt
/home/agan/go/pkg/mod/github.com/bytedance/sonic@v1.14.0/internal/rt/stubs.go:33:22: undefined: GoMapIterator
/home/agan/go/pkg/mod/github.com/bytedance/sonic@v1.14.0/internal/rt/stubs.go:36:54: undefined: GoMapIterator
```

与 `docs/qas-next.md` 3.1 记录一致（go1.27 移走了 sonic 1.14.0 依赖的 runtime 内部结构）。

### 2.2 改法：只动 `util/json` 两个文件，业务代码零改动

`util/json/json.go` + `util/json/adapter.go` 改成纯 `encoding/json`，并逐项对齐原 sonic 配置：

| 原 sonic 配置 | stdlib 等价做法 |
| --- | --- |
| `UseNumber: true` | 所有 Decode 路径先 `Decoder.UseNumber()`（`encoding/json` 没有"Unmarshal 同时 UseNumber"的开关，所以 `Unmarshal` 用 `NewDecoder(bytes.NewReader(data))+UseNumber()+Decode`） |
| `EscapeHTML: true` | stdlib 默认即转义 `< > &` |
| `SortMapKeys: false` | stdlib 总是给 map key 排序；只影响输出字节顺序，反序列化侧无差别 |

**踩到的第一个坑（写进上游 patch 必需）**：`adapter.go` 里有**包级** `NewDecoder`/`NewEncoder`，被 6 处调用点直接引用（`dyyj`、`jsnoteclub`、`mikuclub`、`sdso`、`nsgame`、`jupansou`），另有 `util/cache/utils.go` 用 `json.API.NewEncoder/NewDecoder`。所以替换时必须**同时保留包级函数和 `API` 这个入口对象**，我第一次只保留了方法，`go build` 报：

```
# pansou/plugin/dyyj
plugin/dyyj/dyyj.go:429:21: undefined: utiljson.NewDecoder
...（同样 5 处）
```

补齐后（`API` 由 `sonic.Config` 换成本包内的 `codec` 空结构体）编译通过。

### 2.3 结果

- `go build ./...` **OK**（go1.27.5，冷 11.2s 含下载，热 6.3s）。
- `go test ./util/json/` **ok 0.98s**：上游自带的 `TestUseNumberKeepsPrecisionInMap`、`TestNumberWithUseNumberConfig`、`TestRawMessageUnmarshal`、`TestEncoderDecoderRoundTrip` 全过，说明 `UseNumber`/`RawMessage`/`Encoder-Decoder` 语义没丢；`TestNoDirectEncodingJSONOutsideWrapper` 这条"业务代码不许直接 import encoding/json"的机械守卫也仍然通过（我把 stdlib 导入全部集中在 `adapter.go`，正好是白名单里允许的文件）。
- `go mod tidy` 后：`bytedance/sonic` 从直接依赖降为间接依赖（**只有 gin 的 `//go:build sonic && avx` 分支才 import 它**），`go.sum` **一个字节都没变**（diff 0 行）。
- `go list -deps ./... | grep bytedance` → **0**：sonic 在默认构建里根本不参与编译。

### 2.4 反证：唯一还能踩回来的坑

```
$ go build -tags "sonic avx" .
# github.com/bytedance/sonic/internal/rt
.../sonic@v1.14.0/internal/rt/stubs.go:33:22: undefined: GoMapIterator
```

**风险条目**：QAS 侧任何构建脚本都不许加 `-tags sonic` / `-tags "sonic avx"`，否则工具链耦合立刻回来。建议在 `poc/fnos/build.sh` 加一行注释锁死。

**结论**：方案 (b) 通过，(a)（锁 `GOTOOLCHAIN=go1.25.x`）不需要了。

---

## 3. panic 修复（步骤 3）：`close of closed channel`

### 3.1 定位

两处 `defer` 对同一个 `doneChan` 做"select 判空 + close"（非原子）：

- 搜索 goroutine：`plugin/plugin.go:1003-1009`
- 超时/取消后补跑：`completeSearchInBackground` 的 `:1137-1143`，由 `:1059` 的 `go p.completeSearchInBackground(..., doneChan, ...)` 拉起

补充事实：在 `AsyncSearchWithResult` 里 `doneChan` **没有任何读者**（只有两个写者各关它一次），所以它就是个"收尾标记"；`AsyncSearch`（:705）那条路径是互斥的（select 只走一支），不会双 close。

### 3.2 修法（`sync.Once`，副本里 33 行 diff）

```go
doneChan := make(chan struct{})
var doneOnce sync.Once
closeDone := func() { doneOnce.Do(func() { close(doneChan) }) }

go func() { defer closeDone() ... }()                       // 原 1003-1009
go p.completeSearchInBackground(..., closeDone, ext)        // 原 1059
// completeSearchInBackground(..., closeDone func(), ext) { defer closeDone() ... }  // 原 1137-1143
```

选 `sync.Once` 而不是 `context.WithCancel` 的理由：改动面最小（不动调用方语义、不动 `select <-doneChan` 的写法），也保留"两个 goroutine 都会尝试收尾"的原意。

### 3.3 复现器：`plugin/plugin_done_race_test.go`（新增，无需真网络）

设计要点（第一版踩过的坑都记在文件注释里）：

- 用 **ext 里的 ctx 取消**（`AsyncSearchWithResult:1123`）代替等 4s 响应超时——两条支路走的是同一个 `pending()`，语义等价，但一轮只要几微秒；
- 用**双人门**：两路 `searchFunc` 都阻塞在同一个 gate 上，由**第三个** goroutine 在两路都到齐后同时放行。让第二路自己关 gate 不行——它关完就继续跑，几乎总是先到 `close`，另一路醒来只看到"已关闭"，撞不上（实测 40 次单轮 0 次 panic）；
- 用例不 set/restore `config.AppConfig`：上游"配置是全局变量 + 后台 goroutine 懒读"会让 `-race` 报一条与本 bug 无关的 data race（我第一版就撞了，cleanup 写 vs 6000+ 号 goroutine 读 `pluginClientTimeouts`）。

实测：

| 版本 | 命令 | 结果 |
| --- | --- | --- |
| 修后 | `go test -race -run 'DoneChanCloseRace\|CompleteSearchInBackgroundStillFillsCache' -count=3 ./plugin/` | **ok 1.298s**（3000 轮 ×3 全绿） |
| 修前 | 同上 `-race`，3 个独立进程 | **3/3 panic** |
| 修前 | 同上去掉 `-race`，3 个独立进程 | **2/3 panic** |

panic 原文（修前）：

```
panic: close of closed channel

goroutine 221 [running]:
pansou/plugin.(*BaseAsyncPlugin).completeSearchInBackground.func1()
	.../plugin/plugin.go:1141 +0x3f
pansou/plugin.(*BaseAsyncPlugin).completeSearchInBackground(...)
	.../plugin/plugin.go:1169 +0x50a
created by pansou/plugin.(*BaseAsyncPlugin).AsyncSearchWithResult.func2 in goroutine 8
	.../plugin/plugin.go:1059 +0x2da
FAIL	pansou/plugin	0.025s
```

第二个用例 `TestCompleteSearchInBackgroundStillFillsCache` 守语义：取消/超时后返回 `"处理中，后台继续..."`，后台补跑把插件级缓存写成 `Complete=true` 且含 2 条结果——证明 `sync.Once` 收尾没破坏"后台补齐"。

### 3.4 顺带发现的上游小 bug（不是我们这次要修的，但建议一起补）

`pending()` 里是**先 `go completeSearchInBackground(...)` 再 `apiResponseCache.Store(Complete:false)`**（:1059 在 :1062 之前）。后台如果毫秒级就完成（例如缓存友好的快源），两次 `Store` 的顺序会反过来，`Complete=false` 覆盖掉 `Complete=true`。修复就是把那条 `Store` 挪到 `go` 之前。我在写测试时被它咬到（等待"缓存变完整"偶发超时），记录下来供 M1 顺手处理。

---

## 4. 插件裁剪三档（步骤 4）：体积/耗时/health 实测

条件：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0`，go1.27.5；"冷构建"= 先 `go clean -cache`；"热构建"= 依赖已在 cache；`-s -w(-static)` 是 `poc/fnos` 出包同款 `-ldflags="-s -w -extldflags '-static'"`。

| 档 | 生效空导入 | 默认体积 | `-s -w` 体积 | 冷构建 | 热构建 |
| --- | --- | --- | --- | --- | --- |
| 0（纯核心，参考基线） | 0 | 16,852,002 B (16.07 MiB) | — | — | — |
| **3 个**（quark4k/quarkres/quarksoo） | 3 | 17,015,717 B (16.23 MiB) | **11,702,432 B (11.16 MiB)** | 8.45 s | 1.54 s |
| **8 个**（+quarktv/pan365/hjzhencai/huban/erxiaopan） | 8 | 17,376,674 B (16.57 MiB) | **11,960,480 B (11.41 MiB)** | 7.60 s | 1.16 s |
| 73 个（全量 − diduan − gying） | 73 | 21,823,652 B (20.81 MiB) | 15,093,920 B (14.39 MiB) | 同量级 | 同量级 |
| **全量**（= 上游 main.go） | 75 | 37,129,382 B (35.41 MiB) | 26,513,568 B (25.29 MiB) | 9.63 s | 1.29 s |

（`docs/qas-next.md` 3.1 记的 38.6 MB 是旧 HEAD 的；本 HEAD 全量 35.41 MiB。）

### 4.1 关键发现：体积大头是 cloudscraper，不是"插件数量"

逐插件扫描（`plugin-size-scan.sh`，基线 16,852,002 B）：

- 大多数插件只占 **57 KB ~ 416 KB**（中位数 ≈120 KB；最大的 `panlian` 416 KB、`yulinshufa` 310 KB、`woniu` 293 KB、`weibo` 262 KB）；
- **`diduan` 单独 +14,868,878 B、`gying` 单独 +15,136,248 B** —— 两者都 import `github.com/Advik-B/cloudscraper`（即 goja JS 引擎）。全量里只有这两个插件（在 75 个导入集合内）会拉它，所以：
  - **去掉 diduan + gying：37,129,382 → 21,823,652 B，直接省 15.3 MB（−41%）；`-s -w` 后 26.5 → 15.1 MiB。**
- `erxiao`/`jupansou`/`qupanshe` delta = 0（它们在 `main.go` 里被注释掉，本就不参与）。

### 4.2 `/api/health` 实跑（三档都验了）

`CACHE_PATH=…/run-cache PORT=18888 ./bin/pansou-<tier> &` + `curl -s -m 2 -m 3 http://127.0.0.1:18888/api/health`：

| 档 | HTTP | 启动→首次 200 | 空闲 RSS | `ENABLED_PLUGINS=quark4k,quarksoo,weibo` 时 |
| --- | --- | --- | --- | --- |
| tier3 | **200** | ≈500 ms | 15,884 kB | `plugins_enabled=true`，`plugin_count=2`（weibo 不在二进制里，过滤掉且不报错） |
| tier8 | **200** | ≈500 ms | 16,196 kB | `plugin_count=2`（同上） |
| tier78 | **200** | ≈750 ms | 25,784 kB | `plugin_count=3`（三个都注册了） |

**两个必须记住的行为**（M1/M2 会直接踩）：

1. `ENABLED_PLUGINS` **不设**时上游一个插件都不注册（`RegisterGlobalPluginsWithFilter(nil)` 直接 return），所以 `/api/health` 的 `plugin_total=0`、搜索也只有 TG 频道。**内置时必须显式给白名单**，否则"裁剪"和"没配"在 UI 上长得一模一样。
2. 裁剪不会报错，只会"安静地少几个候选"。白名单里写了二进制里没导入的插件，行为是"未找到指定插件"日志 + 少一个源，不会 fail fast——bridge 里最好自己做一次交集校验并打日志。

---

## 5. 内置最小改动清单（步骤 5）

### 5.1 `require pansou v0.0.0` + `replace pansou => ./third_party/pansou`：**可行，已实测**

`embedtest/`（`module embedtest`，`go 1.25.0`，`require pansou v0.0.0` + `replace pansou => ../pansou`）→ `go mod tidy && go build` 通过，**16,952,963 B**，跑起来 `/api/health` = **200**，`plugin_count=2`，空闲 RSS 14,368 kB，缓存目录落在 `EMBED_APPDATA/pansou-cache`。

注意点：
- 模块名无域名，`replace` 只对本地构建有效（fpk 在本机构建，够用）；要发布/多机复用就得 fork 改模块名（3.3-1 的判断成立）。
- 一旦 `poc/go.mod` 加上这个 `replace`，`poc/go.sum` 会一次性涨进 ~40 个模块（gin、bbolt、goquery、goja、validator、protobuf…）。这就是"pansou 波次"对 `poc/go.mod/go.sum` 的唯一一次合法改动。
- **gin 躲不掉**：`plugin/plugin.go` 为了 `PluginWithWebHandler` 直接 import gin，所以即使 bridge 不挂 `api.SetupRouter`，gin 也会进依赖（gin 的 sonic 代码只在 `sonic && avx` tag 下编译，见 §2.4）。

### 5.2 依赖版本合并（MVS）：**无冲突，已实测**

QAS `poc/go.mod` 现在只有 `dlclark/regexp2 v1.12.0` + `robfig/cron/v3`，`go 1.26.5`。pansou 经 goja 间接要 `regexp2 v1.11.4`，MVS 会取 **v1.12.0**。`embedtest-mvs/` 故意导入依赖 cloudscraper 的 `gying` 插件 + 显式 `require regexp2 v1.12.0`：**编译通过（29,833,103 B）且能跑**（打印"已注册插件 2 个"）。

### 5.3 要改上游哪几个文件/函数（最小集）

| # | 文件 / 函数 | 改什么 | 必要性 | 状态 |
| --- | --- | --- | --- | --- |
| 1 | `util/json/json.go`（`API`、`Marshal/Unmarshal/MarshalString/UnmarshalString/MarshalIndent`）<br>`util/json/adapter.go`（`Decoder/Encoder/RawMessage/Number`、`NewDecoder/NewEncoder`、`API.NewDecoder/NewEncoder`） | sonic → `encoding/json`，`UseNumber` 走 Decoder；**保留包级 `NewDecoder/NewEncoder`** | 必须（工具链解耦） | ✅ 副本已改，`go build ./...` 全绿 |
| 2 | `plugin/plugin.go`：`AsyncSearchWithResult`(:996-1010)、`completeSearchInBackground`(:1129-1143) | `doneChan` 加 `sync.Once` → `closeDone`，后者签名 `doneChan chan struct{}` → `closeDone func()` | 必须（panic） | ✅ 副本已改 + 新测试 |
| 3 | `plugin/plugin.go`：`pending()`(:1057-1077) | 把 `apiResponseCache.Store(Complete:false)` 挪到 `go completeSearchInBackground` **之前** | 建议（上游既有小 bug，见 §3.4） | ⬜ M1 顺手做 |
| 4 | `config/config.go` | 加导出入口，例如 `func ApplyOverrides(f func(*Config)) { if AppConfig == nil { Init() }; f(AppConfig) }`（≈10 行） | 建议（不是必须） | ⬜ M1 |
| 5 | `main.go` | **不用改**。裁剪由 bridge 自己的空导入集合决定，与上游 `main.go` 无关（这也是为什么不要 fork 整个 main） | 无 | — |

关于 #4：**不改上游也能做到**——`config.Init()` 之后、`service.NewSearchService()` 之前直接改 `config.AppConfig` 的字段就生效。已实测：`CachePath`、`CacheMaxSizeMB`、`AuthEnabled`、`AsyncMaxBackgroundWorkers/Tasks`、`Port`、`OutboundMaxConcurrency` 全部是普通字段，而 `NewEnhancedTwoLevelCache()` 与 `cache.NewDelayedBatchWriteManager()` 都是在**调用时**才读 `config.AppConfig.CachePath`。加 `ApplyOverrides` 的价值是"把覆盖集中成一个契约"，方便 M2 从 QAS 的 `config.json` 注入。

### 5.4 环境变量隔离：QAS 与 pansou **零重名**，但仍建议加覆盖层

- pansou 读 **107 个** `os.Getenv` 名字，QAS 读 **12 个**（`CONFIG_PATH`、`WEBUI_*`、`QUARK_*`、`TRIM_*`、`PLUGIN_FLAGS`…），**交集为空**（`logs/pansou-env.txt` / `logs/qas-env.txt`）。
- 但 pansou 读的是一批**通用名**：`PORT`、`PROXY`、`HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`（含小写）、`CACHE_PATH`、`CACHE_MAX_SIZE`、`AUTH_ENABLED`、`CHANNELS`、`CONCURRENCY`、`GOMEMLIMIT`、`OUTBOUND_MAX_CONCURRENCY`、`ENABLED_PLUGINS`。实测（`logs/embedtest.log`）：
  ```
  PORT=19999 CACHE_PATH=…/leaked-cache AUTH_ENABLED=true PROXY=http://127.0.0.1:7890 ENABLED_PLUGINS=quark4k,quarksoo,weibo
  → [bridge] config.Init 读到的环境变量结果: Port="19999" CachePath="…/leaked-cache" AuthEnabled=true ProxyURL="http://127.0.0.1:7890" EnabledPlugins=[quark4k quarksoo weibo]
  ```
  即：**fpk 启动脚本里任何全局 `export` 都会被 pansou 悄悄吃掉**。现在的 QAS 不设这些名字所以安全，但这是"以后加环境变量就可能踩"的雷。对策按优先级：
  1. **首选**：不调用 `config.Init()`，改为 `config.ApplyOverrides(...)`（#4）或"`Init()` 之后立刻整字段覆盖"（已验证可行）；
  2. 如果暂时不想改上游：bridge 里在 `Init()` 之后把关键字段全部显式覆盖一遍，并在 bridge 里写一行注释说明"不要依赖 env"；
  3. 绝不要在 bridge 里 `os.Setenv`（会在 QAS 进程里污染全局，且 pansou 的包 `init()` 早于 main 执行，Setenv 来不及）。

### 5.5 缓存目录：`./cache` 必须指到 appdata（已验证改法）

- 默认 `getCachePath()` = `filepath.Abs("./cache")`（`config/config.go:294`），fpk 里 cwd 不可靠。
- **改法**：`config.Init()` 之后 `config.AppConfig.CachePath = appdata + "/pansou-cache"`（`CacheMaxSizeMB` 默认 100 一并压到 64 或按配置）。
- 实测落点：`embed-appdata/pansou-cache` 被创建；`./cache` **没有**被创建；泄漏的 `CACHE_PATH=…/leaked-cache` **没有**被创建。✔
- 另有两个运行期也会 `MkdirAll` 的地方：`service/adaptive_concurrency.go:145`、`service/check_service.go:1153`（check 的状态缓存文件），跟着 `CachePath` 走，无需单独处理。

### 5.6 初始化顺序（照上游 `main.initApp` 复刻，已验证）

```go
config.Init()                                  // 或 ApplyOverrides；此刻 AppConfig 就绪
// … 紧接着覆盖：CachePath / CacheMaxSizeMB / AuthEnabled=false / AsyncMaxBackgroundWorkers=8 /
//    AsyncMaxBackgroundTasks=32 / OutboundMaxConcurrency=8~16 / DefaultChannels / EnabledPlugins
util.InitHTTPClient()                          // 插件共用的 HTTP 连接池（读 ProxyURL）
wm, _ := cache.NewDelayedBatchWriteManager(); wm.Initialize()
service.SetGlobalCacheWriteManager(wm)         // 必须在 NewSearchService 之前
plugin.InitAsyncPluginSystem()                 // 幂等；其实插件包 init 里的构造函数已经触发过
pm := plugin.NewPluginManager()
pm.RegisterGlobalPluginsWithFilter(cfg.EnabledPlugins)   // 白名单过滤
svc := service.NewSearchService(pm)             // 这里才惰性建两级缓存（读 CachePath）
// 之后：svc.Search(...) / service.NewCheckService().CheckWithProxy(...)
// 可选：api.SetupRouter(svc) —— 不建议，见风险 R7
// 可选：service.StartTGReachabilityProbe() —— 想要 TG 频道再开（会周期打 t.me）
```

顺序敏感点（都实测过）：
- `service/search_service.go:94 init()` 只有在 `config.AppConfig != nil` 时才建缓存 → 包 init 阶段恒为 nil，所以**真正的缓存在 `NewSearchService` 里惰性创建**；配置必须在它之前就绪。
- `plugin` 的构造函数在**各插件包的 `init()`** 里跑，早于 `config.Init()`；上游已经把超时/缓存 TTL/工作池改成"调用时解析"（见 `pluginClientTimeouts`、`ensureBackgroundWorkerPool` 的注释），所以我们不需要替它提前塞配置——但也**不要**在 `config.Init()` 之前调用任何 `service.New*`。
- `cache.NewDelayedBatchWriteManager()` 必须在 `SetGlobalCacheWriteManager` 之前；`NewSearchService` 里会拿 wm 去 `SetMainCacheUpdater`。

---

## 6. 风险清单（给 M1 决策用）

| # | 风险 | 实测/依据 | 处置 |
| --- | --- | --- | --- |
| R1 | 体积 | 8 插件档 +11.4 MiB、3 插件档 +11.2 MiB（`-s -w`）；全量 +25.3 MiB。QAS 现 12.8 MB → 合计 ≈24–28 MB | **不是问题**，fpk <60MB 目标轻松达标。想要全量也可以接受，除非在意 15 MB 的 cloudscraper |
| R2 | cloudscraper(goja) 15.3 MB | diduan/gying 是唯一入口（75 导入集合内） | 决定：`diduan`/`gying` 要不要？不要就省 15.3 MB（全量 35.4→20.8 MiB） |
| R3 | 常驻内存 | 空闲 RSS：tier3 15.9 MB / tier8 16.2 MB / tier78 25.8 MB（bridge 14.4 MB）；插件在**包 init 阶段全部构造**，所以导入多少就吃多少 | 白名单越短越好；M5 记录"常驻内存增量" |
| R4 | `-tags sonic` 雷 | §2.4 已在 go1.27 上重现 | 构建脚本写死禁用，最好加注释 |
| R5 | 白名单变更不失效主缓存 | `util/cache/cache_key.go:59 init()` 用 `plugin.GetRegisteredPlugins()` 预算 `allPluginsHash`，而 import 图是 `main/bridge → api → service → util/cache` 先于插件子包 init，所以这个 hash 实质上是"空列表"常量 | 内置后若要按白名单失效缓存，bridge 自己在 key 里加一个白名单版本号（`qas-pl-v1`） |
| R6 | 默认不配白名单 = 零插件 | §4.2 | bridge 里把"白名单为空"当成配置错误直接报错/告警，别静默 |
| R7 | 不要暴露 pansou 自己的 HTTP/JWT | `AUTH_ENABLED` 默认 false 但代码里仍有一套 `/api/auth/*` | `AuthEnabled` 强制 false，且**不挂** `api.SetupRouter`，直接调 `SearchService`（省一层 JSON 与端口） |
| R8 | 并发/上行 | `OutboundMaxConcurrency` 默认 **128**、`AsyncMaxBackgroundWorkers` 默认 `GOMAXPROCS×5`、`AsyncMaxBackgroundTasks` 默认 `workers×5` | 内置必须覆盖成 8–16 / 8 / 32 档，否则一次搜索打满家里上行 |
| R9 | 上游升级 | 我们的改动集中在 3 处（util/json 2 文件 + plugin.go 一处），`git diff --stat` 是 4 文件 +91/−57 | fork 保存 patch；升级时 `git apply` 后重跑 §3.3 的 `-race` 用例（它同时是回归门） |
| R10 | 依赖面扩大 | `poc/go.mod` 从 2 个依赖变 ~40 个（gin 1.9.1 是 2023 年的版本），`go.sum` 大幅增长；MVS 已实测 `regexp2 v1.12.0` 兼容 goja | 接受（方案 A 的固有代价）；如哪天要干净，就换方案 B sidecar |
| R11 | TG 频道默认开启 | `CHANNELS` 默认 `["tgsearchers7"]`，`StartTGReachabilityProbe()` 会周期打 `t.me` | 内置时显式决定：`DefaultChannels` 置空（只用插件）或保留并接受探测流量 |

---

## 7. 复核 / 复跑命令

```bash
# 1) 工具链解耦 + panic 回归（约 10s）
wsl -d Ubuntu -e bash -lc 'export PATH=$HOME/.local/go/bin:$PATH GOPROXY=https://goproxy.cn,direct; \
  cd /mnt/e/dev/quark-auto-save/poc/.tmp-pansou-spike/pansou && \
  go build ./... && go test -race -run "DoneChanCloseRace|CompleteSearchInBackgroundStillFillsCache" -count=1 ./plugin/'

# 2) 三档体积/耗时（约 30s，重建 bin/）
cd poc/.tmp-pansou-spike && bash build-metrics.sh all

# 3) 逐插件体积表（约 2.7min）
cd poc/.tmp-pansou-spike && bash plugin-size-scan.sh

# 4) 进程内嵌入冒烟（replace + init 顺序 + health）
cd poc/.tmp-pansou-spike/embedtest && \
  EMBED_APPDATA=$PWD/embed-appdata ENABLED_PLUGINS=quark4k,quarksoo go run . &   # 然后 curl :18890/api/health

# 5) 复现原始 panic（把副本换成原始 plugin.go，跑同一用例）
cd poc/.tmp-pansou-spike && cp baseline/plugin.go.orig pansou/plugin/plugin.go && \
  (cd pansou && go test -race -run DoneChanCloseRace -count=1 ./plugin/) ; \
  cp baseline/plugin.go.fixed pansou/plugin/plugin.go    # 记得还原
```

---

## 8. 给 M1 的建议

1. **GO**。M0（工具链 + 源码落位 + `go build ./...`）实际已经完成大半：`util/json` 换 stdlib 与 `plugin.go` 的 panic 修复都可直接搬进 `third_party/pansou`，`go.mod/go.sum` 的加入时机按原计划放在 pansou 波次。
2. **白名单先走 8 个档**（11.4 MiB / RSS 16 MB），`diduan`/`gying` 默认**不要**（省 15.3 MB）；确实需要那两站再单开一次"体积预算评估"。
3. bridge 只做四件事：`Init(cfg)`（含 §5.6 顺序 + 覆盖）、`Search(ctx, kw, opts)`、`Check(ctx, items)`，以及"白名单与导入集合的交集校验 + 明确日志"。
4. 不要挂 `api.SetupRouter`；`AuthEnabled=false`；`OutboundMaxConcurrency` 与工作池按 NAS 档位压。
5. 把 §3.3 的 `-race` 用例一起 vendor 进 `third_party/pansou/plugin/`，它同时承担"上游升级后 panic 不复活"的回归门。
