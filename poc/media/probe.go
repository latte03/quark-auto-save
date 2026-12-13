package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ErrFFprobeMissing 表示这台机器上找不到 ffprobe。CLI 见到它就打印固定文案并
// 以退出码 2 结束，绝不猜、也绝不写半成品索引。
var ErrFFprobeMissing = errors.New("未找到 ffprobe，请先安装 ffmpeg")

// probeTimeout 是单个文件的硬超时。NAS 上坏文件/掉盘的句柄能让 ffprobe 挂死，
// 不给上限就等于让整次扫描卡住。
const probeTimeout = 60 * time.Second

// 这些是变量而不是直接调用，测试要能把"假 ffprobe"塞进来（PATH 注入或
// 进程内替换都走这里），否则单测就得依赖真装的 ffmpeg。
var (
	lookFFprobe = exec.LookPath
	runFFprobe  = execFFprobe
)

// FFprobePath 返回可用的 ffprobe 路径；找不到时返回 ErrFFprobeMissing。
func FFprobePath() (string, error) {
	name, err := lookFFprobe("ffprobe")
	if err != nil {
		return "", ErrFFprobeMissing
	}
	return name, nil
}

// ffprobeArgs 是唯一一处拼 ffprobe 参数的地方。
func ffprobeArgs(path string) []string {
	return []string{"-v", "quiet", "-print_format", "json", "-show_streams", "-show_format", path}
}

func execFFprobe(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return out, fmt.Errorf("%w: %s", err, firstLine(message))
		}
		return out, err
	}
	return out, nil
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}

// probeInfo 是 ffprobe 输出里我们真正要的那几个字段。
type probeInfo struct {
	Duration   float64
	Width      int
	Height     int
	VideoCodec string
	Bitrate    int // kbps
	HDR        bool
}

// ProbeFile 对单个文件跑 ffprobe 并解析。ffprobe 不存在时返回
// ErrFFprobeMissing（扫描要整体中止）；文件本身探不出来时返回普通错误
// （调用方记在 Entry.Error 里，扫描继续）。
func ProbeFile(ctx context.Context, ffprobe, path string) (probeInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := runFFprobe(ctx, ffprobe, ffprobeArgs(path)...)
	if err != nil {
		return probeInfo{}, err
	}
	return parseProbeJSON(out)
}

// ffNumber 兼容 ffprobe 的坏习惯：数值字段有时是字符串（"duration":
// "123.450000"），有时是数字，探不出来时还可能是 "N/A" 或 null。解析失败
// 一律当 0，不让一个奇怪的字段废掉整个文件的记录。
type ffNumber float64

func (n *ffNumber) UnmarshalJSON(data []byte) error {
	text := strings.Trim(string(data), `"`)
	text = strings.TrimSpace(text)
	if text == "" || text == "null" || strings.EqualFold(text, "N/A") {
		*n = 0
		return nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		*n = 0
		return nil
	}
	*n = ffNumber(value)
	return nil
}

// ffSideData 只需要 side_data_type：HDR 元数据靠它认。
type ffSideData struct {
	SideDataType string `json:"side_data_type"`
}

type ffProbeOutput struct {
	Streams []struct {
		CodecType     string       `json:"codec_type"`
		CodecName     string       `json:"codec_name"`
		Width         ffNumber     `json:"width"`
		Height        ffNumber     `json:"height"`
		BitRate       ffNumber     `json:"bit_rate"`
		ColorTransfer string       `json:"color_transfer"`
		Duration      ffNumber     `json:"duration"`
		SideDataList  []ffSideData `json:"side_data_list"`
	} `json:"streams"`
	Format struct {
		Duration ffNumber `json:"duration"`
		BitRate  ffNumber `json:"bit_rate"`
	} `json:"format"`
}

// hdrSideDataHints 是 ffprobe 给 HDR 文件挂的 side_data 类型名（小写包含匹配）。
// HDR10 走 Mastering display / Content light level，杜比视界走 DOVI。
var hdrSideDataHints = []string{
	"hdr",                     // HDR10+ / HDR10 static metadata 之类
	"mastering display",       // HDR10
	"content light level",     // HDR10
	"dovi",                    // Dolby Vision
	"dolby vision",            // Dolby Vision（老版本命名）
	"hdr10+ dynamic metadata", // HDR10+
	"smpte2094",               // HDR10+ 的 ST 2094-40
}

func parseProbeJSON(data []byte) (probeInfo, error) {
	var output ffProbeOutput
	if err := json.Unmarshal(data, &output); err != nil {
		return probeInfo{}, fmt.Errorf("解析 ffprobe 输出失败: %w", err)
	}
	info := probeInfo{Duration: float64(output.Format.Duration)}
	video := -1
	for index, stream := range output.Streams {
		if strings.EqualFold(stream.CodecType, "video") {
			video = index
			break
		}
	}
	if video >= 0 {
		stream := output.Streams[video]
		info.VideoCodec = strings.ToLower(strings.TrimSpace(stream.CodecName))
		info.Width = int(stream.Width)
		info.Height = int(stream.Height)
		if info.Duration <= 0 {
			info.Duration = float64(stream.Duration)
		}
		info.Bitrate = kbpsFromBPS(float64(stream.BitRate))
		if info.Bitrate <= 0 {
			// 视频流没写码率（.ts 常见）时退回容器总码率。
			info.Bitrate = kbpsFromBPS(float64(output.Format.BitRate))
		}
		info.HDR = isHDR(stream.ColorTransfer, stream.SideDataList)
	}
	return info, nil
}

func kbpsFromBPS(bps float64) int {
	if bps <= 0 {
		return 0
	}
	return int(bps/1000 + 0.5)
}

func isHDR(colorTransfer string, sideData []ffSideData) bool {
	switch strings.ToLower(strings.TrimSpace(colorTransfer)) {
	case "smpte2084", "arib-std-b67": // PQ / HLG
		return true
	}
	for _, item := range sideData {
		name := strings.ToLower(item.SideDataType)
		for _, hint := range hdrSideDataHints {
			if strings.Contains(name, hint) {
				return true
			}
		}
	}
	return false
}
