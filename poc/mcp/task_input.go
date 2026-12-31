package mcp

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// derivedTaskKeys are computed by the console for display or lookup and must
// never be sent back when merging a task patch.
var derivedTaskKeys = map[string]bool{
	"index":       true,
	"status":      true,
	"latest":      true,
	"next_run":    true,
	"next_run_at": true,
	"progress":    true,
	"magic_name":  true,
	"watch_state": true,
}

// normalizeTaskFields accepts the shapes MCP clients commonly produce for
// task arrays. Some clients stringify nested array elements (["1", "2"]) or
// flatten an array into a comma/space separated string ("1,2"); both are
// converted back to the JSON types the console expects.
func normalizeTaskFields(task map[string]any) error {
	if raw, ok := task["runweek"]; ok {
		if raw == nil {
			delete(task, "runweek")
		} else {
			days, err := coerceRunWeek(raw)
			if err != nil {
				return err
			}
			task["runweek"] = days
		}
	}
	if raw, ok := task["runtime"]; ok {
		if raw == nil {
			delete(task, "runtime")
		} else {
			times, err := coerceRunTimes(raw)
			if err != nil {
				return err
			}
			task["runtime"] = times
		}
	}
	return nil
}

func coerceRunWeek(value any) ([]int, error) {
	items, err := flattenArrayValue(value)
	if err != nil {
		return nil, fmt.Errorf("runweek 格式无效: %w", err)
	}
	out := make([]int, 0, len(items))
	seen := map[int]bool{}
	for _, item := range items {
		day, err := runWeekDay(item)
		if err != nil {
			return nil, err
		}
		if !seen[day] {
			seen[day] = true
			out = append(out, day)
		}
	}
	return out, nil
}

func runWeekDay(value any) (int, error) {
	var day int
	switch typed := value.(type) {
	case float64:
		if typed != float64(int(typed)) {
			return 0, fmt.Errorf("runweek 只支持 1 到 7 的整数，收到 %v", value)
		}
		day = int(typed)
	case int:
		day = typed
	case int64:
		day = int(typed)
	case json.Number:
		parsed, err := strconv.Atoi(string(typed))
		if err != nil {
			return 0, fmt.Errorf("runweek 只支持 1 到 7 的整数，收到 %v", value)
		}
		day = parsed
	case string:
		text := trimScalarString(typed)
		parsed, err := strconv.Atoi(text)
		if err != nil {
			return 0, fmt.Errorf("runweek 只支持 1 到 7 的整数，收到 %q", typed)
		}
		day = parsed
	default:
		return 0, fmt.Errorf("runweek 只支持 1 到 7 的整数，收到 %T", value)
	}
	if day < 1 || day > 7 {
		return 0, fmt.Errorf("runweek 只支持 1 到 7 的整数，收到 %d", day)
	}
	return day, nil
}

func coerceRunTimes(value any) ([]string, error) {
	items, err := flattenArrayValue(value)
	if err != nil {
		return nil, fmt.Errorf("runtime 格式无效: %w", err)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			if text := trimScalarString(typed); text != "" {
				out = append(out, text)
			}
		case json.Number:
			out = append(out, string(typed))
		case float64:
			out = append(out, strconv.FormatFloat(typed, 'f', -1, 64))
		default:
			return nil, fmt.Errorf("runtime 的元素必须是 HH:MM 字符串，收到 %T", item)
		}
	}
	return out, nil
}

// flattenArrayValue turns an array or a stringified array into a flat list of
// scalar elements. JSON arrays, bracketed lists, and comma/space separated
// strings are all accepted; nested lists are flattened recursively.
func flattenArrayValue(value any) ([]any, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				nested, err := flattenArrayValue(text)
				if err != nil {
					return nil, err
				}
				out = append(out, nested...)
				continue
			}
			out = append(out, item)
		}
		return out, nil
	case []string:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return flattenArrayValue(out)
	case []int:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out, nil
	case string:
		text := trimScalarString(typed)
		if text == "" {
			return nil, nil
		}
		if strings.HasPrefix(text, "[") {
			var decoded []any
			if err := json.Unmarshal([]byte(text), &decoded); err == nil {
				return flattenArrayValue(decoded)
			}
			text = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(text, "["), "]"))
		}
		parts := strings.FieldsFunc(text, func(r rune) bool {
			return r == ',' || unicode.IsSpace(r)
		})
		out := make([]any, 0, len(parts))
		for _, part := range parts {
			if trimmed := trimScalarString(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, nil
	default:
		return []any{value}, nil
	}
}

func trimScalarString(value string) string {
	text := strings.TrimSpace(value)
	if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
		var unquoted string
		if err := json.Unmarshal([]byte(text), &unquoted); err == nil {
			return strings.TrimSpace(unquoted)
		}
		return strings.TrimSpace(text[1 : len(text)-1])
	}
	if len(text) >= 2 && text[0] == '\'' && text[len(text)-1] == '\'' {
		return strings.TrimSpace(text[1 : len(text)-1])
	}
	return text
}

// mergeTaskPatch combines a caller's partial task with the current task from
// the console. Only fields present in the patch change; omitted fields keep
// their persisted values. Server-managed derived fields are not echoed back,
// and archived_at is deliberately left to the explicit archive endpoint.
func mergeTaskPatch(current, patch map[string]any) map[string]any {
	merged := make(map[string]any, len(current)+len(patch))
	for key, value := range current {
		if derivedTaskKeys[key] || key == "archived_at" {
			continue
		}
		merged[key] = value
	}
	for key, value := range patch {
		if derivedTaskKeys[key] || value == nil {
			continue
		}
		merged[key] = value
	}
	// Task IDs are server-owned after creation. A partial update must keep the
	// persisted value so a caller cannot rewrite the state key by accident.
	if id, exists := current["id"]; exists && id != nil {
		merged["id"] = id
	} else {
		delete(merged, "id")
	}
	return merged
}
