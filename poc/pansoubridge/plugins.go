package pansoubridge

// 这个文件是"裁剪"的唯一落点：pansou 的插件靠各自包的 init() 自注册，
// **不导入即不注册、也不参与编译**，所以下面这份空导入集合就是二进制的插件全集。
//
// 选型标准：只留夸克/UC 链接占比高的源（QAS 的主线就是夸克转存）。现在的 21 个是
// 按"上游全量构建跑同一批关键词、只看 merged_by_type.quark 的产出"实测选的，
// 不是按站点名气选的：
//
//	Tier1（有稳定 quark 产出）：
//	  melost     87/49/62/74 条（四个关键词，绝对主力）
//	  yingso yunso ikantv haitunsou meitizy erxiaopan aipan
//	Tier2（补充覆盖，量小但偶尔能补上别人没有的）：
//	  duoduo jutoushe xiaoyu kkv susu
//	老班底（保留）：quark4k quarkres quarksoo quarktv huban panlian pan365 weibo
//
// 为什么保留 weibo / panlian / pan365：它们各有硬伤——weibo、panlian 需要登录态，
// pan365 常年 403——但这不是"删掉"的理由：白名单可以在「设置 → 搜索源」里关，
// 删掉则是把这个能力从二进制里彻底拿掉（用户拿回来要重新出包）。留着，让配置决定。
//
// 体积：8 个插件那一版是 12.24 MiB（docs/qas-next.md 的 P3 记录），这一版 21 个的
// 实测值记在同一个 P3 段。换插件请先量体积与产出，别按站点名气加。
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
// 两份名单按同一个字母序排列，TestDefaultPluginsMatchCompiled 会守住"一一对应"。
import (
	_ "pansou/plugin/aipan"
	_ "pansou/plugin/duoduo"
	_ "pansou/plugin/erxiaopan"
	_ "pansou/plugin/haitunsou"
	_ "pansou/plugin/huban"
	_ "pansou/plugin/ikantv"
	_ "pansou/plugin/jutoushe"
	_ "pansou/plugin/kkv"
	_ "pansou/plugin/meitizy"
	_ "pansou/plugin/melost"
	_ "pansou/plugin/pan365"
	_ "pansou/plugin/panlian"
	_ "pansou/plugin/quark4k"
	_ "pansou/plugin/quarkres"
	_ "pansou/plugin/quarksoo"
	_ "pansou/plugin/quarktv"
	_ "pansou/plugin/susu"
	_ "pansou/plugin/weibo"
	_ "pansou/plugin/xiaoyu"
	_ "pansou/plugin/yingso"
	_ "pansou/plugin/yunso"
)

// DefaultPlugins 是默认白名单（与上面导入集合一一对应，名字即插件自注册的 Name()）。
//
// 上游"不设置 ENABLED_PLUGINS 就一个插件都不注册"（spike §4.2），所以内置模式必须
// 显式给这份名单；名字写错不会报错，只会安静地少一个源——Init 会把交集差算进
// HealthInfo.Missing 并打一行告警。
//
// 这份名单**等于**二进制可启用的全集（21 个），所以配置里 embedded.plugins 留空
// 在语义上就是"全部可用"。用户在设置里勾掉几个，只是把这里的子集发给 Init。
var DefaultPlugins = []string{
	"aipan",
	"duoduo",
	"erxiaopan",
	"haitunsou",
	"huban",
	"ikantv",
	"jutoushe",
	"kkv",
	"meitizy",
	"melost",
	"pan365",
	"panlian",
	"quark4k",
	"quarkres",
	"quarksoo",
	"quarktv",
	"susu",
	"weibo",
	"xiaoyu",
	"yingso",
	"yunso",
}
