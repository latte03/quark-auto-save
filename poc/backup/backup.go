package backup

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"qas-poc/atomicfile"
)

const nameTimeLayout = "20060102-150405-000"

var snapshotMu sync.Mutex

// Run validates the live config and writes a full internal snapshot plus a
// redacted external snapshot when a real download root is configured.
func Run(opts Options) (Result, error) {
	raw, err := os.ReadFile(opts.ConfigPath)
	if err != nil {
		return Result{}, fmt.Errorf("读取配置: %w", err)
	}
	if err := validateBytes(raw); err != nil {
		return Result{}, err
	}
	result := Result{}
	internal, err := WriteInternal(opts, raw)
	result.Snapshots = append(result.Snapshots, internal.Snapshots...)
	result.Written = append(result.Written, internal.Written...)
	result.Skipped = append(result.Skipped, internal.Skipped...)
	if err != nil {
		return result, err
	}
	external, err := WriteExternal(opts, raw)
	result.Snapshots = append(result.Snapshots, external.Snapshots...)
	result.Written = append(result.Written, external.Written...)
	result.Skipped = append(result.Skipped, external.Skipped...)
	return result, err
}

// WriteInternal stores the complete, unredacted config bytes in the internal
// rolling directory. It is used by Store before atomically replacing config.
func WriteInternal(opts Options, raw []byte) (Result, error) {
	if err := validateBytes(raw); err != nil {
		return Result{}, err
	}
	dir := InternalDir(opts.DataDir)
	if dir == "" {
		return Result{}, errors.New("未指定数据目录")
	}
	return writeToDir(dir, SourceInternal, false, raw)
}

// WriteExternal stores a schema-redacted copy below the configured download
// root. A missing root is a skip, not an instruction to create directories on
// an arbitrary disk.
func WriteExternal(opts Options, raw []byte) (Result, error) {
	if err := validateBytes(raw); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(opts.DownloadRoot) == "" {
		var skipped []string
		skipped = append(skipped, "外置备份跳过：未配置默认下载目录")
		return Result{Skipped: skipped}, nil
	}
	if opts.DownloadRootCheck != nil {
		if err := opts.DownloadRootCheck(opts.DownloadRoot); err != nil {
			var skipped []string
			skipped = append(skipped, "外置备份跳过："+err.Error())
			return Result{Skipped: skipped}, nil
		}
	}
	info, err := os.Stat(opts.DownloadRoot)
	if err != nil || !info.IsDir() {
		var skipped []string
		skipped = append(skipped, "外置备份跳过：默认下载目录不存在或不可用")
		return Result{Skipped: skipped}, nil
	}
	redacted, err := Redact(raw)
	if err != nil {
		return Result{}, fmt.Errorf("脱敏配置: %w", err)
	}
	return writeToDir(ExternalDir(opts.DownloadRoot), SourceExternal, true, redacted)
}

func writeToDir(dir, source string, redacted bool, raw []byte) (Result, error) {
	snapshotMu.Lock()
	defer snapshotMu.Unlock()
	if err := ensurePrivateDir(dir); err != nil {
		return Result{}, err
	}
	if sameAsLatest(dir, raw) {
		var skipped []string
		skipped = append(skipped, source+" 快照与最新内容相同")
		return Result{Skipped: skipped}, nil
	}
	now := time.Now()
	path, err := writeUniqueSnapshot(dir, source, redacted, now, raw)
	if err != nil {
		return Result{}, err
	}
	snapshot := Snapshot{
		Source: source, Name: filepath.Base(path), Path: path,
		Size: int64(len(raw)), CreatedAt: now.Truncate(time.Millisecond),
		Redacted: redacted, Valid: true,
	}
	if err := rotate(dir); err != nil {
		var written []string
		written = append(written, path)
		return Result{Snapshots: []Snapshot{snapshot}, Written: written}, err
	}
	var written []string
	written = append(written, path)
	return Result{Snapshots: []Snapshot{snapshot}, Written: written}, nil
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建备份目录: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("设置备份目录权限: %w", err)
	}
	return nil
}

func sameAsLatest(dir string, raw []byte) bool {
	files := snapshotFiles(dir)
	sort.SliceStable(files, func(i, j int) bool {
		leftInfo, _ := files[i].Info()
		rightInfo, _ := files[j].Info()
		var left, right time.Time
		if leftInfo != nil {
			left = leftInfo.ModTime()
		}
		if rightInfo != nil {
			right = rightInfo.ModTime()
		}
		if left.Equal(right) {
			return files[i].Name() > files[j].Name()
		}
		return left.After(right)
	})
	if len(files) == 0 {
		return false
	}
	latest, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	return err == nil && bytes.Equal(latest, raw)
}

func writeUniqueSnapshot(dir, source string, redacted bool, now time.Time, raw []byte) (string, error) {
	suffix := ""
	if redacted {
		suffix = "-redacted"
	}
	base := "config-" + now.Format(nameTimeLayout)
	for attempt := 0; attempt < 16; attempt++ {
		name := base + suffix + ".json"
		if attempt > 0 {
			var nonce [4]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return "", fmt.Errorf("生成快照文件名: %w", err)
			}
			name = base + "-" + hex.EncodeToString(nonce[:]) + suffix + ".json"
		}
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if err := atomicfile.Write(path, raw, 0o600); err != nil {
			return "", fmt.Errorf("写入%s快照: %w", source, err)
		}
		return path, nil
	}
	return "", errors.New("无法生成不冲突的快照文件名")
}

func rotate(dir string) error {
	files := snapshotFiles(dir)
	sort.SliceStable(files, func(i, j int) bool {
		left, right := createdFromName(files[i].Name()), createdFromName(files[j].Name())
		if left.Equal(right) {
			leftInfo, _ := files[i].Info()
			rightInfo, _ := files[j].Info()
			if leftInfo != nil {
				left = leftInfo.ModTime()
			}
			if rightInfo != nil {
				right = rightInfo.ModTime()
			}
		}
		if left.Equal(right) {
			return files[i].Name() > files[j].Name()
		}
		return left.After(right)
	})
	for _, entry := range files[min(Keep, len(files)):] {
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("清理旧快照 %s: %w", entry.Name(), err)
		}
	}
	return nil
}

func snapshotFiles(dir string) []os.DirEntry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]os.DirEntry, 0, len(entries))
	for _, entry := range entries {
		// Only regular snapshot files participate in listing/restore. Symlinks
		// are never followed into the private backup directory.
		if entry.Type().IsRegular() && isSnapshotName(entry.Name()) {
			out = append(out, entry)
		}
	}
	return out
}

func isSnapshotName(name string) bool {
	if !strings.HasPrefix(name, "config-") || !strings.HasSuffix(name, ".json") {
		return false
	}
	if strings.Contains(filepath.Base(name), string(filepath.Separator)) {
		return false
	}
	return true
}

func createdFromName(name string) time.Time {
	trimmed := strings.TrimPrefix(name, "config-")
	if len(trimmed) >= len(nameTimeLayout) {
		if parsed, err := time.ParseInLocation(nameTimeLayout, trimmed[:len(nameTimeLayout)], time.Local); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

// List returns internal and configured external snapshots newest first. File
// contents are never included in the returned metadata.
func List(opts Options) []Snapshot {
	var out []Snapshot
	out = append(out, listDir(InternalDir(opts.DataDir), SourceInternal)...)
	if root := strings.TrimSpace(opts.DownloadRoot); root != "" {
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			out = append(out, listDir(ExternalDir(root), SourceExternal)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			if out[i].Source == out[j].Source {
				return out[i].Name > out[j].Name
			}
			return out[i].Source < out[j].Source
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func listDir(dir, source string) []Snapshot {
	if dir == "" {
		return nil
	}
	entries := snapshotFiles(dir)
	out := make([]Snapshot, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		snapshot := Snapshot{
			Source: source, Name: entry.Name(), Path: filepath.Join(dir, entry.Name()),
			Size: info.Size(), CreatedAt: createdFromName(entry.Name()),
			Redacted: strings.HasSuffix(strings.TrimSuffix(entry.Name(), ".json"), "-redacted"),
		}
		if snapshot.CreatedAt.IsZero() {
			snapshot.CreatedAt = info.ModTime()
		}
		err = Validate(snapshot.Path)
		snapshot.Valid = err == nil
		if err != nil {
			snapshot.Reason = err.Error()
		}
		out = append(out, snapshot)
	}
	return out
}

func joinPath(parts ...string) string {
	return filepath.Join(parts...)
}
