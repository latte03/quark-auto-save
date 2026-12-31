package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "probe":
		// 一个入口两种用法：-dir 是给媒体目录建离线索引（P2-2，只读查询用），
		// 否则还是原来的分享链接校验。
		if isMediaProbeArgs(os.Args[2:]) {
			cmdProbeMedia(os.Args[2:])
			return
		}
		cmdProbe(os.Args[2:])
	case "ls":
		cmdLs(os.Args[2:])
	case "save":
		cmdSave(os.Args[2:])
	case "rename":
		cmdRename(os.Args[2:])
	case "run":
		cmdRun(os.Args[2:])
	case "sign":
		cmdSign(os.Args[2:])
	case "notify-test":
		cmdNotifyTest(os.Args[2:])
	case "serve":
		cmdServe(os.Args[2:])
	case "backup":
		cmdBackup(os.Args[2:])
	case "dump":
		cmdDump(os.Args[2:])
	case "pansou":
		cmdPansou(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`qaspoc — 夸克接口与转存流水线 PoC

命令:
  probe    只读：校验分享链接并列出文件；加 -dir 则给媒体目录建离线索引
  ls       只读：列出网盘目录
  save     转存到指定目录（默认演练，加 -write 才执行）
  rename   重命名文件（必须加 -write）
  run      按配置执行任务与插件（默认演练，加 -write 才执行）
  sign     验证账号并领取每日空间
  notify-test 用 push_config 发送一条测试通知
  serve    启动 Web 控制台（REST + SSE + MCP HTTP 端点，托管前端构建产物）
  backup   立即创建内部完整快照和下载目录下的外置脱敏快照
  dump     把真实任务的分享与目标目录抓成离线夹具（只读）
  pansou   内置 pansou 诊断：health（插件/缓存/并发）、search -kw 关键词（真实搜索）

示例:
  go run . ls -cookie-file ~/Downloads/quark-cookie.txt -path /
  go run . probe -cookie-file ~/Downloads/quark-cookie.txt -share "https://pan.quark.cn/s/xxxx"
  go run . probe -dir /vol2/1000/影视/某剧 [-newer]   # 建索引，给 /api/media/index 只读查询
  go run . run -config ../config/quark_config.json -cookie-file ~/Downloads/quark-cookie.txt
  go run . run -tasks 1,综艺 -write
  go run . run -task '{"taskname":"临时","shareurl":"https://pan.quark.cn/s/xxxx","savepath":"/video/tv/临时"}'
  go run . sign -config ../config/quark_config.json -notify=false
  go run . notify-test -config ../config/quark_config.json
  go run . serve -config ../config/quark_config.json -addr 127.0.0.1:8710
  go run . backup -config ../config/quark_config.json -data ../data
  go run . dump -tasks 1,2 -out quark/testdata/real_tasks.json
  go run . pansou health
  go run . pansou search -kw '沧元图' -deep

插件可用 PLUGIN_FLAGS 环境变量排除，例如 PLUGIN_FLAGS=-alist,-aria2。
只读命令不需要 -write；save/rename/run 产生的文件不会被删除。
`)
}
