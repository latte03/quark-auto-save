package pansoubridge

// 这个文件是"裁剪"的唯一落点：pansou 的插件靠各自包的 init() 自注册，
// **不导入即不注册、也不参与编译**，所以下面这份空导入集合就是二进制的插件全集。
//
// 选型标准：只留夸克/UC 链接占比高的源（QAS 的主线就是夸克转存），
// 8 个足够覆盖"新剧/4K/聚合搜索"，体积代价 ~0.4 MiB（spike §4 实测）。
//
// **不要加 diduan / gying**：这两个都 import github.com/Advik-B/cloudscraper
// （内置 goja JS 引擎），实测单条 +15 MB（spike §4.1：全量 35.4 MiB → 去这两条
// 20.8 MiB）。要加的话先做一次体积预算评估。
//
// **不要用 -tags sonic 构建**：vendor 里的 util/json 已换成标准库，但那个 tag 会把
// bytedance/sonic 拉回编译图，go ≥1.26 上 sonic v1.14.0 直接编不过
// （undefined: GoMapIterator，spike §2.4 复现过）。
//
// 白名单变更要同步两处：这里的导入集合 + DefaultPlugins（顺序即注册顺序）。
import (
	_ "pansou/plugin/huban"
	_ "pansou/plugin/pan365"
	_ "pansou/plugin/panlian"
	_ "pansou/plugin/quark4k"
	_ "pansou/plugin/quarkres"
	_ "pansou/plugin/quarksoo"
	_ "pansou/plugin/quarktv"
	_ "pansou/plugin/weibo"
)

// DefaultPlugins 是默认白名单（与上面导入集合一一对应，名字即插件自注册的 Name()）。
//
// 上游"不设置 ENABLED_PLUGINS 就一个插件都不注册"（spike §4.2），所以内置模式必须
// 显式给这份名单；名字写错不会报错，只会安静地少一个源——Init 会把交集差算进
// HealthInfo.Missing 并打一行告警。
var DefaultPlugins = []string{
	"quark4k",
	"quarkres",
	"quarksoo",
	"quarktv",
	"panlian",
	"pan365",
	"huban",
	"weibo",
}
