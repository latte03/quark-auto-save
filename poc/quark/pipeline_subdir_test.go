package quark

import (
	"bytes"
	"strings"
	"testing"
)

// 分享把每一季放进子目录时，顶层一个文件都匹配不到。任务应该照实报 0 文件，
// 但必须带上"文件在子目录里"的提示，并把子目录名与 fid 写清楚（用户据此把
// 分享链接带上 #/list/share/<fid>-<名字>，或改用 startfid）。
func TestSaveTaskHintsSubdirectoriesWhenTopLevelHasNoFiles(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{
			"0": {
				{FID: "dir-season1", FileName: "第 1 季 - 火旺", Dir: true},
				{FID: "dir-season2", FileName: "第 2 季 - 火旺", Dir: true},
				{FID: "dir-ost", FileName: "OST", Dir: true},
				{FID: "dir-extra", FileName: "花絮", Dir: true},
			},
		},
		dest: map[string][]ShareFile{"/video/tv/火旺": {}},
	}
	runner := NewRunner(api, nil)
	var out bytes.Buffer
	runner.Out = &out

	tree, err := runner.DoSaveTask(&Task{
		TaskName: "火旺",
		ShareURL: "https://pan.quark.cn/s/abcdef",
		SavePath: "/video/tv/火旺",
		Pattern:  `^(.+)\.(mp4|mkv)$`,
		Replace:  "{TASKNAME}/$1",
	})
	if err != nil {
		t.Fatalf("DoSaveTask: %v", err)
	}
	if tree != nil {
		t.Fatalf("子目录-only 的分享不该产生转存树，得到 %+v", tree)
	}
	log := out.String()
	for _, want := range []string{
		"分享顶层只有子目录",
		"第 1 季 - 火旺、第 2 季 - 火旺、OST",
		"等 4 个",
		// 分享 id 要真填进去，用户能直接复制这条链接去改任务。
		"https://pan.quark.cn/s/abcdef#/list/share/dir-season1-第 1 季 - 火旺",
		"startfid 指到 dir-season1",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("日志缺少 %q：\n%s", want, log)
		}
	}
}

// 顶层有文件可转存时不该冒出子目录提示（否则每次追更成功都多一行噪声）。
func TestSaveTaskHasNoSubdirHintWhenTopLevelFilesMatch(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{
			"0": {
				{FID: "f1", FileName: "火旺.S01E01.2160p.mkv"},
				{FID: "dir-ost", FileName: "OST", Dir: true},
			},
		},
		dest: map[string][]ShareFile{"/video/tv/火旺": {}},
	}
	runner := NewRunner(api, nil)
	var out bytes.Buffer
	runner.Out = &out

	tree, err := runner.DoSaveTask(&Task{
		TaskName: "火旺",
		ShareURL: "https://pan.quark.cn/s/abcdef",
		SavePath: "/video/tv/火旺",
		Pattern:  `^(.+)\.(mp4|mkv)$`,
		Replace:  "{TASKNAME}/$1",
	})
	if err != nil {
		t.Fatalf("DoSaveTask: %v", err)
	}
	if tree == nil || tree.Size() == 0 {
		t.Fatalf("顶层有文件时应该转存，得到 %+v", tree)
	}
	if log := out.String(); strings.Contains(log, "分享顶层只有子目录") {
		t.Fatalf("不该出现子目录提示：\n%s", log)
	}
}

// 配了 update_subdir 的任务 0 文件，提示要说"正则没匹配上"，而不是让用户去加
// subpath（他早就配过了）。
func TestSaveTaskSubdirHintMentionsUpdateSubdir(t *testing.T) {
	api := &fakeAPI{
		share: map[string][]ShareFile{
			"0": {
				{FID: "dir-season1", FileName: "第 1 季 - 火旺", Dir: true},
				{FID: "dir-season2", FileName: "第 2 季 - 火旺", Dir: true},
			},
		},
		dest: map[string][]ShareFile{"/video/tv/火旺": {}},
	}
	runner := NewRunner(api, nil)
	var out bytes.Buffer
	runner.Out = &out

	if _, err := runner.DoSaveTask(&Task{
		TaskName:     "火旺",
		ShareURL:     "https://pan.quark.cn/s/abcdef",
		SavePath:     "/video/tv/火旺",
		Pattern:      `^(.+)\.(mp4|mkv)$`,
		Replace:      "{TASKNAME}/$1",
		UpdateSubdir: `^Season (\d+)$`,
	}); err != nil {
		t.Fatalf("DoSaveTask: %v", err)
	}
	log := out.String()
	for _, want := range []string{"update_subdir", "https://pan.quark.cn/s/abcdef#/list/share/dir-season1-"} {
		if !strings.Contains(log, want) {
			t.Fatalf("提示缺少 %q：\n%s", want, log)
		}
	}
}

// 提示里的链接必须是能直接粘贴的：分享 id 取自任务自己的 shareurl，只有实在
// 解析不出来（前面的 DoSaveTask 早就报错了）才退回占位符。
func TestShareSubdirURLUsesRealShareID(t *testing.T) {
	dir := SharePath{FID: "fid1", Name: "第 1 季"}
	cases := map[string]string{
		"https://pan.quark.cn/s/2463d5445e8d":        "https://pan.quark.cn/s/2463d5445e8d#/list/share/fid1-第 1 季",
		"https://pan.quark.cn/s/abc123?pwd=8888":     "https://pan.quark.cn/s/abc123#/list/share/fid1-第 1 季",
		"https://pan.quark.cn/s/abc#/list/share/x-y": "https://pan.quark.cn/s/abc#/list/share/fid1-第 1 季",
		"不是分享链接":                                     "https://pan.quark.cn/s/<id>#/list/share/fid1-第 1 季",
	}
	for shareurl, want := range cases {
		if got := shareSubdirURL(&Task{ShareURL: shareurl}, dir); got != want {
			t.Fatalf("shareSubdirURL(%q) = %q，期望 %q", shareurl, got, want)
		}
	}
}
