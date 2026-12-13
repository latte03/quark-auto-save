package media

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 单测绝不依赖真的 ffprobe（这台机器/CI 上可能根本没有）。两条路子都用上了：
//
//  1. PATH 注入：把一个"假 ffprobe"放进临时目录并顶到 PATH 最前面，走真实的
//     exec.Command 路径（intent 就是验这条）：这里假 ffprobe 是**测试二进制自
//     己**的一份拷贝，靠环境变量分流到 fakeFFprobeMain —— Windows 上跑 .bat 是
//     不行的（CreateProcess 起不了批处理），拷 .exe 才两边都通。
//  2. 进程内替换：runFFprobe 换成闭包，用来精确断言并发上限。
const (
	fakeFFprobeHelperEnv = "QAS_TEST_FAKE_FFPROBE_HELPER"
	fakeFFprobeLogEnv    = "QAS_TEST_FAKE_FFPROBE_LOG"
)

// TestMain 在子进程里扮演 ffprobe，在正常进程里跑测试。
func TestMain(m *testing.M) {
	if os.Getenv(fakeFFprobeHelperEnv) == "1" {
		os.Exit(fakeFFprobeMain(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeFFprobeMain 按文件名里的标记造出不同的 ffprobe 输出，好让测试断言
// "不同 mtime/码率的文件都进了索引"，也能造出失败与 HDR。
//
//	名字含 low     → 400 kbps
//	名字含 4k      → 8000 kbps
//	名字含 hdr     → smpte2084 + Mastering display metadata
//	名字含 broken  → 退出码 1（模拟坏文件）
//	名字含 garbage → 输出不是 JSON
func fakeFFprobeMain(args []string) int {
	if len(args) == 0 {
		return 2
	}
	target := args[len(args)-1]
	if logPath := os.Getenv(fakeFFprobeLogEnv); logPath != "" {
		file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = file.WriteString(filepath.Base(target) + "\n")
			_ = file.Close()
		}
	}
	base := strings.ToLower(filepath.Base(target))
	switch {
	case strings.Contains(base, "broken"):
		fmt.Fprintln(os.Stderr, "fake ffprobe: invalid data found when processing input")
		return 1
	case strings.Contains(base, "garbage"):
		fmt.Println("这不是 JSON")
		return 0
	}

	bitrate := 2000
	switch {
	case strings.Contains(base, "low"):
		bitrate = 400
	case strings.Contains(base, "4k"):
		bitrate = 8000
	}
	hdr := strings.Contains(base, "hdr")

	sideData := []map[string]string{}
	transfer := "bt709"
	if hdr {
		transfer = "smpte2084"
		sideData = append(sideData, map[string]string{"side_data_type": "Mastering display metadata"})
	}
	payload := map[string]any{
		"streams": []map[string]any{{
			"codec_type":     "video",
			"codec_name":     "hevc",
			"width":          3840,
			"height":         2160,
			"bit_rate":       strconv.Itoa(bitrate * 1000),
			"color_transfer": transfer,
			"side_data_list": sideData,
		}},
		"format": map[string]any{
			"duration": "1200.000000",
			"bit_rate": strconv.Itoa(bitrate * 3000),
		},
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 1
	}
	fmt.Println(string(encoded))
	return 0
}

// installFakeFFprobeOnPath 把测试二进制拷成 PATH 首位的 ffprobe，返回该目录。
// 调用方要 t.Setenv 之后再用，函数内部已经做完了。
func installFakeFFprobeOnPath(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("取测试二进制路径失败: %v", err)
	}
	dir := t.TempDir()
	name := "ffprobe"
	if strings.EqualFold(filepath.Ext(executable), ".exe") {
		name = "ffprobe.exe"
	}
	target := filepath.Join(dir, name)
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatalf("读测试二进制失败: %v", err)
	}
	if err := os.WriteFile(target, data, 0o755); err != nil {
		t.Fatalf("写假 ffprobe 失败: %v", err)
	}
	t.Setenv(fakeFFprobeHelperEnv, "1")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// withoutFFprobe 把 PATH 指向一个空目录：任何 exec 都会失败，模拟"没装 ffmpeg"。
func withoutFFprobe(t *testing.T) {
	t.Helper()
	empty := t.TempDir()
	t.Setenv("PATH", empty)
}

func TestFFprobeArgsShape(t *testing.T) {
	args := ffprobeArgs("/vol2/a.mkv")
	want := []string{"-v", "quiet", "-print_format", "json", "-show_streams", "-show_format", "/vol2/a.mkv"}
	if len(args) != len(want) {
		t.Fatalf("args = %v, want %v", args, want)
	}
	for index := range want {
		if args[index] != want[index] {
			t.Fatalf("args[%d] = %q, want %q", index, args[index], want[index])
		}
	}
}

func TestParseProbeJSON(t *testing.T) {
	// 形状照着真 ffprobe -print_format json 的输出（字段都是字符串，视频流
	// 码率给的是 bps）。
	sdr := []byte(`{
	  "streams": [
	    {"codec_type": "audio", "codec_name": "aac"},
	    {"codec_type": "video", "codec_name": "h264", "width": 1920, "height": 1080,
	     "bit_rate": "4500000", "color_transfer": "bt709", "side_data_list": []}
	  ],
	  "format": {"duration": "1500.500000", "bit_rate": "5000000"}
	}`)
	info, err := parseProbeJSON(sdr)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if info.VideoCodec != "h264" || info.Width != 1920 || info.Height != 1080 {
		t.Fatalf("stream fields = %+v", info)
	}
	if info.Bitrate != 4500 {
		t.Fatalf("bitrate = %d, want 4500 kbps（视频流优先）", info.Bitrate)
	}
	if info.Duration != 1500.5 || info.HDR {
		t.Fatalf("duration/hdr = %v/%v", info.Duration, info.HDR)
	}

	// HDR10：PQ transfer + Mastering display side data。
	hdr := []byte(`{
	  "streams": [{"codec_type": "video", "codec_name": "hevc", "width": 3840, "height": 2160,
	    "color_transfer": "smpte2084",
	    "side_data_list": [{"side_data_type": "Mastering display metadata"},
	                       {"side_data_type": "Content light level metadata"}]}],
	  "format": {"duration": "60.0", "bit_rate": "20000000"}
	}`)
	info, err = parseProbeJSON(hdr)
	if err != nil {
		t.Fatalf("parse hdr: %v", err)
	}
	if !info.HDR {
		t.Fatal("smpte2084 + mastering display 应该判成 HDR")
	}
	if info.Bitrate != 20000 {
		t.Fatalf("没有视频流码率时要退回容器总码率，got %d", info.Bitrate)
	}

	// HLG 与杜比视界 side data 也算 HDR。
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"hlg", `{"streams":[{"codec_type":"video","color_transfer":"arib-std-b67"}]}`, true},
		{"dovi", `{"streams":[{"codec_type":"video","side_data_list":[{"side_data_type":"DOVI configuration record"}]}]}`, true},
		{"sdr", `{"streams":[{"codec_type":"video","color_transfer":"bt2020_10"}]}`, false},
	} {
		info, err := parseProbeJSON([]byte(tc.body))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if info.HDR != tc.want {
			t.Fatalf("%s: hdr = %v, want %v", tc.name, info.HDR, tc.want)
		}
	}

	// "N/A"/null/垃圾数值不能把整条记录废掉。
	messy := []byte(`{"streams":[{"codec_type":"video","width":"N/A","height":null,"bit_rate":"N/A"}],
	  "format":{"duration":"N/A"}}`)
	info, err = parseProbeJSON(messy)
	if err != nil {
		t.Fatalf("messy parse: %v", err)
	}
	if info.Width != 0 || info.Height != 0 || info.Bitrate != 0 || info.Duration != 0 {
		t.Fatalf("N/A 应解析成 0，got %+v", info)
	}

	if _, err := parseProbeJSON([]byte("not json")); err == nil {
		t.Fatal("非 JSON 输出必须报错")
	}
}

func TestProbeFileWithFakeFFprobeOnPath(t *testing.T) {
	installFakeFFprobeOnPath(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "low-hdr.mkv")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ffprobe, err := FFprobePath()
	if err != nil {
		t.Fatalf("假 ffprobe 没在 PATH 上: %v", err)
	}
	info, err := ProbeFile(context.Background(), ffprobe, target)
	if err != nil {
		t.Fatalf("ProbeFile: %v", err)
	}
	if info.Bitrate != 400 || !info.HDR || info.Width != 3840 || info.Height != 2160 {
		t.Fatalf("probe = %+v", info)
	}
	if info.Duration != 1200 {
		t.Fatalf("duration = %v", info.Duration)
	}

	broken := filepath.Join(dir, "broken.mkv")
	if err := os.WriteFile(broken, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ProbeFile(context.Background(), ffprobe, broken); err == nil {
		t.Fatal("假 ffprobe 退出码 1 必须变成错误")
	} else if !strings.Contains(err.Error(), "invalid data") {
		t.Fatalf("错误里应带上 ffprobe 的 stderr 首行，got %q", err.Error())
	}
}

func TestFFprobePathMissing(t *testing.T) {
	withoutFFprobe(t)
	if _, err := FFprobePath(); err != ErrFFprobeMissing {
		t.Fatalf("err = %v, want ErrFFprobeMissing", err)
	}
}

func TestNumOrStringParsesRealShapes(t *testing.T) {
	var parsed ffNumber
	for _, raw := range []string{`"123.5"`, `456`, `"N/A"`, `null`, `""`, `"junk"`} {
		if err := parsed.UnmarshalJSON([]byte(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	if err := parsed.UnmarshalJSON([]byte(`"123.5"`)); err != nil || float64(parsed) != 123.5 {
		t.Fatalf("字符串数值解析 = %v, %v", float64(parsed), err)
	}
	if err := parsed.UnmarshalJSON([]byte(`456`)); err != nil || float64(parsed) != 456 {
		t.Fatalf("裸数值解析 = %v, %v", float64(parsed), err)
	}
}

func TestKbpsFromBPS(t *testing.T) {
	cases := map[float64]int{0: 0, -1: 0, 1_000: 1, 4_500_000: 4500, 123_400: 123}
	for bps, want := range cases {
		if got := kbpsFromBPS(bps); got != want {
			t.Fatalf("kbpsFromBPS(%v) = %d, want %d", bps, got, want)
		}
	}
}

func TestFirstLine(t *testing.T) {
	if got := firstLine("a\nb"); got != "a" {
		t.Fatalf("firstLine = %q", got)
	}
	if got := firstLine("  single  "); got != "single" {
		t.Fatalf("firstLine trim = %q", got)
	}
}

func TestProbeTimeoutIsBounded(t *testing.T) {
	// 防回归：单文件探活必须有上限，否则 NAS 上一个坏句柄能卡死整次扫描。
	if probeTimeout <= 0 || probeTimeout > 10*time.Minute {
		t.Fatalf("probeTimeout = %v，应该在 (0, 10m] 内", probeTimeout)
	}
}
