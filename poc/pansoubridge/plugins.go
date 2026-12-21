package pansoubridge

// 这个文件是"裁剪"的唯一落点：pansou 的插件靠各自包的 init() 自注册，
// **不导入即不注册、也不参与编译**，所以下面这份空导入集合就是二进制的插件全集。
//
// 2026-12-21 扩源：从 21 个（按夸克产出人工挑的子集）扩到上游 main.go 的全部
// 可编译插件——75 个减去 diduan / gying 两个 cloudscraper 依赖 = 73 个。
// 早期 21 个的实测产出记录保留在私有文档仓：melost 是绝对主力，yingso/yunso/
// ikantv/haitunsou/meitizy/erxiaopan/aipan 稳定有 quark 产出，duoduo/jutoushe/
// xiaoyu/kkv/susu 是小量补充，quark4k/quarkres/quarksoo/quarktv/huban/panlian/
// pan365/weibo 是老班底。
//
// 扩到全量后个别源可能没产出或有硬伤（weibo/panlian 需要登录态、pan365 常年 403），
// 这不是删掉的理由：白名单可以在「设置 → 搜索源」里逐个关，删掉则是把能力从二进制
// 里彻底拿掉（用户拿回来要重新出包）。默认全启用，让配置决定。
//
// 体积（spike §4 实测）：21 个插件时二进制约 13.16 MiB（-s -w），73 个为 14.39 MiB
// （约 +1.2 MiB）；空闲 RSS 从 ~19 MB 涨到 ~25.8 MB（tier78）。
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
	_ "pansou/plugin/488run"
	_ "pansou/plugin/5266ys"
	_ "pansou/plugin/aipan"
	_ "pansou/plugin/btbtlb"
	_ "pansou/plugin/buerchen"
	_ "pansou/plugin/cldi"
	_ "pansou/plugin/clmao"
	_ "pansou/plugin/clxiong"
	_ "pansou/plugin/cyg"
	_ "pansou/plugin/djgou"
	_ "pansou/plugin/duanjuw"
	_ "pansou/plugin/duoduo"
	_ "pansou/plugin/dy4k"
	_ "pansou/plugin/dygang"
	_ "pansou/plugin/dyyj"
	_ "pansou/plugin/dyyjpro"
	_ "pansou/plugin/erxiaopan"
	_ "pansou/plugin/feikuai"
	_ "pansou/plugin/gaoqing888"
	_ "pansou/plugin/haitunsou"
	_ "pansou/plugin/hdmoli"
	_ "pansou/plugin/hjzhencai"
	_ "pansou/plugin/huban"
	_ "pansou/plugin/hunhepan"
	_ "pansou/plugin/ikantv"
	_ "pansou/plugin/jsnoteclub"
	_ "pansou/plugin/jutoushe"
	_ "pansou/plugin/kkv"
	_ "pansou/plugin/kpkuang"
	_ "pansou/plugin/labi"
	_ "pansou/plugin/leso"
	_ "pansou/plugin/libvio"
	_ "pansou/plugin/lingjisp"
	_ "pansou/plugin/lou1"
	_ "pansou/plugin/meitizy"
	_ "pansou/plugin/melost"
	_ "pansou/plugin/miosou"
	_ "pansou/plugin/muou"
	_ "pansou/plugin/nsgame"
	_ "pansou/plugin/nyaa"
	_ "pansou/plugin/ouge"
	_ "pansou/plugin/pan365"
	_ "pansou/plugin/panlian"
	_ "pansou/plugin/pansearch"
	_ "pansou/plugin/qiwei"
	_ "pansou/plugin/qqpd"
	_ "pansou/plugin/quark4k"
	_ "pansou/plugin/quarkres"
	_ "pansou/plugin/quarksoo"
	_ "pansou/plugin/quarktv"
	_ "pansou/plugin/rrbt"
	_ "pansou/plugin/shandian"
	_ "pansou/plugin/sopanya"
	_ "pansou/plugin/sousou"
	_ "pansou/plugin/susu"
	_ "pansou/plugin/thepiratebay"
	_ "pansou/plugin/ting77"
	_ "pansou/plugin/u3c3"
	_ "pansou/plugin/wanou"
	_ "pansou/plugin/weibo"
	_ "pansou/plugin/woniu"
	_ "pansou/plugin/xb6v"
	_ "pansou/plugin/xdpan"
	_ "pansou/plugin/xiaokupan"
	_ "pansou/plugin/xiaoyu"
	_ "pansou/plugin/xiaozhang"
	_ "pansou/plugin/yingso"
	_ "pansou/plugin/yulinshufa"
	_ "pansou/plugin/yunso"
	_ "pansou/plugin/yunsou"
	_ "pansou/plugin/zhizhen"
	_ "pansou/plugin/zlxapp"
	_ "pansou/plugin/zxzj"
)

// DefaultPlugins 是默认白名单（与上面导入集合一一对应，名字即插件自注册的 Name()）。
//
// 上游"不设置 ENABLED_PLUGINS 就一个插件都不注册"（spike §4.2），所以内置模式必须
// 显式给这份名单；名字写错不会报错，只会安静地少一个源——Init 会把交集差算进
// HealthInfo.Missing 并打一行告警。
//
// 这份名单**等于**二进制可启用的全集（73 个），所以配置里 embedded.plugins 留空
// 在语义上就是"全部可用"。用户在设置里勾掉几个，只是把这里的子集发给 Init。
var DefaultPlugins = []string{
	"488run",
	"5266ys",
	"aipan",
	"btbtlb",
	"buerchen",
	"cldi",
	"clmao",
	"clxiong",
	"cyg",
	"djgou",
	"duanjuw",
	"duoduo",
	"dy4k",
	"dygang",
	"dyyj",
	"dyyjpro",
	"erxiaopan",
	"feikuai",
	"gaoqing888",
	"haitunsou",
	"hdmoli",
	"hjzhencai",
	"huban",
	"hunhepan",
	"ikantv",
	"jsnoteclub",
	"jutoushe",
	"kkv",
	"kpkuang",
	"labi",
	"leso",
	"libvio",
	"lingjisp",
	"lou1",
	"meitizy",
	"melost",
	"miosou",
	"muou",
	"nsgame",
	"nyaa",
	"ouge",
	"pan365",
	"panlian",
	"pansearch",
	"qiwei",
	"qqpd",
	"quark4k",
	"quarkres",
	"quarksoo",
	"quarktv",
	"rrbt",
	"shandian",
	"sopanya",
	"sousou",
	"susu",
	"thepiratebay",
	"ting77",
	"u3c3",
	"wanou",
	"weibo",
	"woniu",
	"xb6v",
	"xdpan",
	"xiaokupan",
	"xiaoyu",
	"xiaozhang",
	"yingso",
	"yulinshufa",
	"yunso",
	"yunsou",
	"zhizhen",
	"zlxapp",
	"zxzj",
}