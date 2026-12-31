package backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"qas-poc/quark"
)

var recognizedTopLevel = map[string]bool{
	"tasklist": true, "webui": true, "magic_regex": true,
	"crontab": true, "cookie": true, "plugins": true,
	"source": true, "push_config": true,
}

// Validate checks that path is a bounded, structurally valid QAS config.
func Validate(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取快照: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("不是配置文件")
	}
	if info.Size() > MaxConfigSize {
		return fmt.Errorf("配置文件超过 8 MiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取快照: %w", err)
	}
	return validateBytes(raw)
}

// ValidateBytes performs the same validation on in-memory import data.
func ValidateBytes(raw []byte) error {
	return validateBytes(raw)
}

func validateBytes(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return fmt.Errorf("空文件")
	}
	if len(raw) > MaxConfigSize {
		return fmt.Errorf("配置文件超过 8 MiB")
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return fmt.Errorf("不是 JSON")
	}
	found := false
	for key := range recognizedTopLevel {
		if _, ok := doc[key]; ok {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("不是 QAS 配置")
	}
	if value, ok := doc["tasklist"]; ok {
		var tasks []quark.Task
		if err := json.Unmarshal(value, &tasks); err != nil {
			return fmt.Errorf("tasklist 解析失败: %w", err)
		}
	}
	if value, ok := doc["cookie"]; ok && !isNull(value) {
		var list []string
		var single string
		if json.Unmarshal(value, &list) != nil && json.Unmarshal(value, &single) != nil {
			return fmt.Errorf("cookie 必须是字符串或字符串数组")
		}
	}
	if value, ok := doc["magic_regex"]; ok {
		if _, err := quark.ParseRules(value); err != nil {
			return fmt.Errorf("magic_regex 解析失败: %w", err)
		}
	}
	var objectKeys []string
	objectKeys = append(objectKeys,
		"webui", "plugins", "source", "push_config",
		"local_download", "run_logs", "task_archive", "network",
	)
	for _, key := range objectKeys {
		value, ok := doc[key]
		if !ok || isNull(value) {
			continue
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(value, &object); err != nil || object == nil {
			return fmt.Errorf("%s 必须是对象", key)
		}
	}
	if value, ok := doc["crontab"]; ok && !isNull(value) {
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return fmt.Errorf("crontab 必须是字符串")
		}
	}
	return nil
}

func isNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}
