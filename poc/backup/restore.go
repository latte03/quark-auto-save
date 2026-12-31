package backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Restore validates a listed internal/external snapshot, creates a full
// rollback snapshot of current, and returns the config bytes to install.
func Restore(opts Options, snap Snapshot, current []byte, redacted bool) ([]byte, error) {
	var dir string
	switch snap.Source {
	case SourceInternal:
		dir = InternalDir(opts.DataDir)
	case SourceExternal:
		dir = ExternalDir(opts.DownloadRoot)
		redacted = true
	default:
		return nil, fmt.Errorf("不支持的快照来源")
	}
	if dir == "" {
		return nil, fmt.Errorf("备份目录未配置")
	}
	if snap.Name == "" || filepath.Base(snap.Name) != snap.Name {
		return nil, fmt.Errorf("快照名称无效")
	}
	if snap.Source == SourceExternal {
		info, err := os.Stat(opts.DownloadRoot)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("下载目录不存在或不可用")
		}
	}
	path := filepath.Join(dir, snap.Name)
	if filepath.Dir(path) != filepath.Clean(dir) {
		return nil, fmt.Errorf("快照路径无效")
	}
	raw, err := readBounded(path)
	if err != nil {
		return nil, err
	}
	return restoreRaw(opts, raw, current, redacted || snap.Redacted, false)
}

// RestoreImport accepts validated JSON body bytes instead of a filesystem
// path, applies the same redacted restore rules, and creates a rollback first.
func RestoreImport(opts Options, raw, current []byte) ([]byte, error) {
	if len(raw) > MaxImportSize {
		return nil, fmt.Errorf("导入文件超过 2 MiB")
	}
	redacted, err := Redact(raw)
	if err != nil {
		return nil, err
	}
	return restoreRaw(opts, redacted, current, true, false)
}

func restoreRaw(opts Options, target, current []byte, redacted, alwaysKeepWebUI bool) ([]byte, error) {
	if err := validateBytes(target); err != nil {
		return nil, err
	}
	if redacted || alwaysKeepWebUI {
		merged, err := preserveProtected(target, current, alwaysKeepWebUI)
		if err != nil {
			return nil, err
		}
		target = merged
	}
	if err := validateBytes(target); err != nil {
		return nil, fmt.Errorf("恢复后的配置无效: %w", err)
	}
	if len(current) > 0 {
		if _, err := WriteInternal(opts, current); err != nil {
			return nil, fmt.Errorf("创建回退快照失败，已中止恢复: %w", err)
		}
	}
	return append([]byte(nil), target...), nil
}

func preserveProtected(target, current []byte, alwaysKeepWebUI bool) ([]byte, error) {
	var desired map[string]json.RawMessage
	if err := json.Unmarshal(target, &desired); err != nil {
		return nil, err
	}
	var existing map[string]json.RawMessage
	if len(bytes.TrimSpace(current)) > 0 {
		if err := json.Unmarshal(current, &existing); err != nil {
			existing = nil
		}
	}
	if existing != nil {
		if webui, ok := existing["webui"]; ok {
			desired["webui"] = append(json.RawMessage(nil), webui...)
		}
		if cookieEmpty(desired["cookie"]) {
			if cookie, ok := existing["cookie"]; ok {
				desired["cookie"] = append(json.RawMessage(nil), cookie...)
			}
		}
	}
	encoded, err := json.MarshalIndent(desired, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func cookieEmpty(raw json.RawMessage) bool {
	if len(bytes.TrimSpace(raw)) == 0 || isNull(raw) {
		return true
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				return false
			}
		}
		return true
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return strings.TrimSpace(single) == ""
	}
	return true
}

func readBounded(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("读取快照: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("不是配置文件")
	}
	if info.Size() > MaxConfigSize {
		return nil, fmt.Errorf("配置文件超过 8 MiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取快照: %w", err)
	}
	return raw, nil
}
