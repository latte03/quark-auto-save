// Package media 负责离线媒体索引：`qas probe --dir` 生成、`/api/media/index`
// 只读查询。
//
// 这个包是索引路径的唯一真相来源：CLI 和 HTTP API 都必须走 Locate/IndexPath，
// 不许在别处再拼一遍目录或 hash —— 两边算出来的文件名必须逐字相同，否则 API
// 会一直回"索引不存在"，而 CLI 明明刚写完。
//
// 索引本身是纯文件产物：写完就不再变，API 只读不写，probe 永远不会发生在
// 下载回调里（下载热路径只认已有索引，见 docs/qas-next.md P2-2）。
package media

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SchemaVersion 是索引文件的格式版本。字段语义变了就 +1；读到的版本不认识时
// 当成"索引不存在"处理 —— 宁可让用户重跑一次 probe，也不要拿旧字段猜码率。
const SchemaVersion = 1

// DefaultExtensions 是默认当媒体处理的扩展名（都带前导点，小写）。
func DefaultExtensions() []string {
	return []string{".mkv", ".mp4", ".ts", ".m4v", ".mov", ".avi", ".webm", ".flv"}
}

// ErrUnsupportedSchema 表示索引文件的 schema 与当前代码不兼容。
var ErrUnsupportedSchema = errors.New("索引格式版本不支持")

// Entry 是索引里的一条媒体文件记录。
//
// Bitrate 单位是 kbps（视频流码率优先，缺了才用容器总码率，再缺才按
// 文件大小/时长估算），Duration 单位是秒。Error 非空表示 ffprobe 对这个
// 文件失败了：条目保留（这样 total 还能反映目录现状），但码率统计跳过它。
type Entry struct {
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	MTime      time.Time `json:"mtime"`
	Duration   float64   `json:"duration"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	VideoCodec string    `json:"video_codec"`
	Bitrate    int       `json:"bitrate"`
	HDR        bool      `json:"hdr"`
	Error      string    `json:"error,omitempty"`
}

// Index 是一个媒体根目录的完整索引快照。
type Index struct {
	Schema      int       `json:"schema"`
	Root        string    `json:"root"`
	GeneratedAt time.Time `json:"generated_at"`
	Entries     []Entry   `json:"entries"`
}

// Find 按绝对路径查一条记录。
func (i *Index) Find(path string) (Entry, bool) {
	if i == nil {
		return Entry{}, false
	}
	for _, entry := range i.Entries {
		if entry.Path == path {
			return entry, true
		}
	}
	return Entry{}, false
}

// CanonicalRoot 把用户给的目录规范成索引键：绝对路径 + Clean + 解析软链。
//
// CLI 与 API 都调用它，所以 "/vol2/a" "/vol2/a/" "./a"（在同一 CWD 下）拿到
// 的是同一个索引文件。目录此刻不存在也不报错（EvalSymlinks 失败就退回绝对
// 路径），索引照样能建出来，等挂载回来再重跑 probe 即可。
func CanonicalRoot(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("目录不能为空")
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	absolute = filepath.Clean(absolute)
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		absolute = resolved
	}
	return absolute, nil
}

// RootKey 是根目录的短 hash，用作索引文件名。
func RootKey(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:])[:16]
}

// IndexPath 返回某个已规范的根目录对应的索引文件路径。
func IndexPath(appdata, root string) string {
	return filepath.Join(appdata, "media-index", RootKey(root)+".json")
}

// Locate 是 CLI 与 API 共用的唯一入口：给数据目录 + 媒体目录，返回索引文件。
func Locate(appdata, dir string) (string, error) {
	root, err := CanonicalRoot(dir)
	if err != nil {
		return "", err
	}
	return IndexPath(appdata, root), nil
}

// AppdataOrigin 说明数据目录是从哪一项解析出来的。CLI 把它打印出来，用户才
// 能看出 probe 与 serve 用的是不是同一个目录（TRIM_PKGVAR 是 fnOS 按应用注入
// 的，在别的应用的 shell 里跑 probe 会被带到那个应用的数据目录去）。
type AppdataOrigin string

const (
	OriginOverride  AppdataOrigin = "-appdata"
	OriginEnvQAS    AppdataOrigin = "QAS_APPDATA"
	OriginEnvTrim   AppdataOrigin = "TRIM_PKGVAR"
	OriginServer    AppdataOrigin = "serve -data"
	OriginUserCache AppdataOrigin = "用户缓存目录"
	OriginTemp      AppdataOrigin = "临时目录"
)

// AppdataLocation 是 AppdataDirDetail 的结果：目录 + 来源 + 命中的环境变量值。
type AppdataLocation struct {
	Dir      string
	Origin   AppdataOrigin
	EnvValue string
}

// AppdataDir 解析数据目录，取值顺序见 AppdataDirDetail。
func AppdataDir(override string, fallbacks ...string) string {
	return AppdataDirDetail(override, fallbacks...).Dir
}

// AppdataDirDetail 与 AppdataDir 同序，但额外报出「从哪来的」：
// 显式值 > QAS_APPDATA > TRIM_PKGVAR > fallbacks（服务端把自己的 dataDir
// 传进来，这样 API 读到的就是 CLI 写的那份）> 用户缓存目录 > 临时目录。
func AppdataDirDetail(override string, fallbacks ...string) AppdataLocation {
	if dir := strings.TrimSpace(override); dir != "" {
		return AppdataLocation{Dir: dir, Origin: OriginOverride}
	}
	for _, item := range []struct {
		key    string
		origin AppdataOrigin
	}{
		{"QAS_APPDATA", OriginEnvQAS},
		{"TRIM_PKGVAR", OriginEnvTrim},
	} {
		if dir := strings.TrimSpace(os.Getenv(item.key)); dir != "" {
			return AppdataLocation{Dir: dir, Origin: item.origin, EnvValue: dir}
		}
	}
	for _, dir := range fallbacks {
		if dir = strings.TrimSpace(dir); dir != "" {
			return AppdataLocation{Dir: dir, Origin: OriginServer}
		}
	}
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return AppdataLocation{Dir: filepath.Join(dir, "qas"), Origin: OriginUserCache}
	}
	return AppdataLocation{Dir: filepath.Join(os.TempDir(), "qas"), Origin: OriginTemp}
}

// LooksLikeQASAppdata 判断某个数据目录是不是本应用自己的（@appdata 下叫
// qas / qas-xxx）。只用来在 CLI 里给一条提示：TRIM_PKGVAR 指向别的应用的
// 目录时，probe 写的索引 serve 读不到。
func LooksLikeQASAppdata(dir string) bool {
	base := filepath.Base(filepath.Clean(strings.TrimSpace(dir)))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return false
	}
	return base == "qas" || strings.HasPrefix(base, "qas-")
}

// NormalizeExtensions 把 `-match mkv,mp4` 这种写法规整成带点小写的集合。
func NormalizeExtensions(raw []string) []string {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			ext := strings.ToLower(strings.TrimSpace(part))
			if ext == "" {
				continue
			}
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			if seen[ext] {
				continue
			}
			seen[ext] = true
			out = append(out, ext)
		}
	}
	sort.Strings(out)
	return out
}

// IsMediaFile 判定一个文件名是否要 probe：隐藏文件与下载中的 .part 一律不要。
func IsMediaFile(name string, exts []string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".part") {
		return false
	}
	ext := filepath.Ext(lower)
	for _, want := range exts {
		if ext == want {
			return true
		}
	}
	return false
}

// Load 读一份索引。文件不存在时返回的错误满足 os.IsNotExist。
func Load(path string) (*Index, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var index Index
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("解析索引 %s 失败: %w", path, err)
	}
	if index.Schema != SchemaVersion {
		return nil, fmt.Errorf("%w：%s 是 schema=%d，当前需要 schema=%d", ErrUnsupportedSchema, path, index.Schema, SchemaVersion)
	}
	// 空目录建出来的索引在 JSON 里是 []，但手写/老版本文件可能是 null：
	// 统一成空 slice，调用方就不用区分这两种情况。
	if index.Entries == nil {
		index.Entries = []Entry{}
	}
	return &index, nil
}

// Save 落盘索引：先写同目录的隐藏临时文件，Sync 后 rename 覆盖。
//
// 这样断电/被 kill 的结果只有两种：旧索引完好，或者新索引完整 —— 不会出现
// "文件在、但内容截断"这种最难排查的中间态。
func Save(path string, index *Index) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	payload := *index
	payload.Schema = SchemaVersion
	// 空索引也要写成 "entries": []，不要写成 null —— 前端/脚本按数组读更省事。
	payload.Entries = make([]Entry, len(index.Entries))
	copy(payload.Entries, index.Entries)
	sort.Slice(payload.Entries, func(i, j int) bool { return payload.Entries[i].Path < payload.Entries[j].Path })
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	temp, err := os.CreateTemp(dir, ".media-index-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	// CreateTemp 建的是 0600。索引不是机密（就一堆片源码率），而且 CLI 可能是
	// root/cron 跑的、控制台是普通用户跑的：放宽到 0644，免得 API 读不到自己的
	// 索引还报得含含糊糊。
	if err := temp.Chmod(0o644); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}
