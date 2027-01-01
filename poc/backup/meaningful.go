package backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"qas-poc/notify"
	"qas-poc/plugins"
	"qas-poc/quark"
	"qas-poc/source"
)

const defaultCrontab = "0 8,18,20 * * *"

// IsMeaningful reports whether raw contains user-owned data or a non-default
// setting. Installer defaults alone do not qualify a snapshot for auto-restore.
func IsMeaningful(raw []byte) bool {
	doc, ok := decodeDocument(raw)
	if !ok {
		return false
	}
	return documentMeaningful(doc)
}

// IsPristine reports whether a raw config written before ensureDefaults is an
// installation skeleton. Missing/empty config is pristine; malformed JSON is
// not, so a corrupt file is never silently replaced during startup.
func IsPristine(raw []byte) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	doc, ok := decodeDocument(raw)
	if !ok {
		return false
	}
	return !documentMeaningful(doc)
}

func decodeDocument(raw []byte) (map[string]json.RawMessage, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return nil, false
	}
	return doc, true
}

func documentMeaningful(doc map[string]json.RawMessage) bool {
	if value, ok := doc["cookie"]; ok && !cookieEmpty(value) {
		return true
	}
	if value, ok := doc["tasklist"]; ok {
		var tasks []json.RawMessage
		if json.Unmarshal(value, &tasks) == nil && len(tasks) > 0 {
			return true
		}
	}
	for key, value := range doc {
		switch key {
		case "cookie", "tasklist", "webui":
			continue
		case "magic_regex":
			if !defaultMagic(value) {
				return true
			}
		case "crontab":
			if !defaultString(value, defaultCrontab) {
				return true
			}
		case "plugins":
			if !defaultPlugins(value) {
				return true
			}
		case "source":
			if !defaultSources(value) {
				return true
			}
		case "push_config":
			if pushMeaningful(value) {
				return true
			}
		case "local_download":
			if !sectionEquals(value, map[string]any{"dir": "", "concurrency": 2, "min_free_gb": 5}) {
				return true
			}
		case "run_logs":
			if !sectionEquals(value, map[string]any{"keep": 20}) {
				return true
			}
		case "task_archive":
			if !sectionEquals(value, map[string]any{"auto_once": false}) {
				return true
			}
		case "network":
			if !sectionEquals(value, map[string]any{"listen_ipv6": false}) {
				return true
			}
		default:
			if rawMeaningful(value) {
				return true
			}
		}
	}
	return false
}

func defaultMagic(raw json.RawMessage) bool {
	rules, err := quark.ParseRules(raw)
	if err != nil || len(rules) != 2 {
		return false
	}
	expected := map[string]struct{ pattern, replace string }{
		"$TV": {
			pattern: `.*?([Ss]\d{1,2})?(?:[第EePpXx\.\-\_\( ]{1,2}|^)(\d{1,3})(?!\d).*?\.(mp4|mkv)`,
			replace: `\1E\2.\3`,
		},
		"$BLACK_WORD": {
			pattern: `^(?!.*纯享)(?!.*加更)(?!.*超前企划)(?!.*训练室)(?!.*蒸蒸日上).*`,
			replace: "",
		},
	}
	for _, rule := range rules {
		want, ok := expected[rule.Name]
		if !ok || rule.Pattern != want.pattern || rule.Replace != want.replace {
			return false
		}
		delete(expected, rule.Name)
	}
	return len(expected) == 0
}

func defaultString(raw json.RawMessage, expected string) bool {
	var text string
	return json.Unmarshal(raw, &text) == nil && text == expected
}

func defaultPlugins(raw json.RawMessage) bool {
	section, ok := decodeMap(raw)
	if !ok {
		return false
	}
	defaults := plugins.ConfigDefaults()
	for name, fields := range defaults {
		stored, present := section[name]
		if !present {
			continue
		}
		storedMap, ok := stored.(map[string]any)
		if !ok {
			return false
		}
		merged := make(map[string]any, len(fields))
		for key, value := range fields {
			merged[key] = value
		}
		for key, value := range storedMap {
			merged[key] = value
		}
		if !jsonEqual(merged, fields) {
			return false
		}
		delete(section, name)
	}
	for _, value := range section {
		if rawValueMeaningful(value) {
			return false
		}
	}
	return true
}

func defaultSources(raw json.RawMessage) bool {
	section, ok := decodeMap(raw)
	if !ok {
		return false
	}
	expected := sourceDefaults()
	merged := mergeMaps(expected, section)
	return jsonEqual(merged, expected)
}

func sourceDefaults() map[string]any {
	embedded := map[string]any{
		"plugins": make([]any, 0), "channels": make([]any, 0),
		"proxy_url": "", "cache_max_size_mb": 64,
		"outbound_concurrency": 8, "background_workers": 8,
		"background_tasks": 32, "batch_timeout_seconds": 20,
		"plugin_timeout_seconds": 10, "async_response_timeout_seconds": 8,
	}
	return map[string]any{
		"cloudsaver": map[string]any{
			"enable": false, "server": "", "username": "",
			"password": "", "token": "",
		},
		"pansou": map[string]any{
			"enable": false, "server": "", "mode": source.PanSouModeAuto,
			"embedded": embedded,
		},
		"xiageba": map[string]any{
			"enable": false, "server": source.DefaultXiagebaServer,
		},
	}
}

func mergeMaps(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range patch {
		if next, ok := value.(map[string]any); ok {
			if current, ok := out[key].(map[string]any); ok {
				out[key] = mergeMaps(current, next)
				continue
			}
		}
		out[key] = value
	}
	return out
}

func pushMeaningful(raw json.RawMessage) bool {
	section, ok := decodeMap(raw)
	if !ok {
		return rawMeaningful(raw)
	}
	for key, value := range section {
		if key == "events" {
			if rawValueMeaningful(value) {
				return true
			}
			continue
		}
		if key == "QUARK_RUN_NOTIFY" || key == "QUARK_SIGN_NOTIFY" || key == notify.SuccessDigestMinutesKey {
			return true
		}
		if rawValueMeaningful(value) {
			return true
		}
	}
	return false
}

func sectionEquals(raw json.RawMessage, expected map[string]any) bool {
	section, ok := decodeMap(raw)
	if !ok {
		return false
	}
	return jsonEqual(mergeMaps(expected, section), expected)
}

func decodeMap(raw json.RawMessage) (map[string]any, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || isNull(raw) {
		return map[string]any{}, true
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value map[string]any
	if err := decoder.Decode(&value); err != nil || value == nil {
		return nil, false
	}
	return value, true
}

func rawMeaningful(raw json.RawMessage) bool {
	value, ok := decodeAny(raw)
	return ok && rawValueMeaningful(value)
}

func decodeAny(raw json.RawMessage) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	return value, true
}

func rawValueMeaningful(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(typed) != ""
	case bool:
		return typed
	case json.Number:
		return typed.String() != "" && typed.String() != "0"
	case float64:
		return typed != 0
	case []any:
		for _, item := range typed {
			if rawValueMeaningful(item) {
				return true
			}
		}
		return false
	case map[string]any:
		for _, item := range typed {
			if rawValueMeaningful(item) {
				return true
			}
		}
		return false
	default:
		return !reflect.ValueOf(value).IsZero()
	}
}

func jsonEqual(left, right any) bool {
	a, err := json.Marshal(left)
	if err != nil {
		return false
	}
	b, err := json.Marshal(right)
	return err == nil && bytes.Equal(a, b)
}

func internalBackupDirs(opts Options, extra []string) []string {
	out := make([]string, 0, len(extra)+1)
	if dir := InternalDir(opts.DataDir); dir != "" {
		out = append(out, dir)
	}
	for _, dir := range extra {
		if dir == "" {
			continue
		}
		duplicate := false
		for _, existing := range out {
			if sameCleanPath(existing, dir) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			out = append(out, dir)
		}
	}
	return out
}

func sameCleanPath(left, right string) bool {
	return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
}

// FindRestorable returns the newest valid non-default internal snapshot from
// the current or explicitly supplied legacy data directories.
func FindRestorable(opts Options, extraInternalDirs []string) (Snapshot, bool) {
	var candidates []Snapshot
	for _, dir := range internalBackupDirs(opts, extraInternalDirs) {
		candidates = append(candidates, listDir(dir, SourceInternal)...)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].Name > candidates[j].Name
		}
		return candidates[i].CreatedAt.After(candidates[j].CreatedAt)
	})
	for _, candidate := range candidates {
		if !candidate.Valid || candidate.Redacted {
			continue
		}
		raw, err := readBounded(candidate.Path)
		if err == nil && IsMeaningful(raw) {
			return candidate, true
		}
	}
	return Snapshot{}, false
}

// AutoRestore restores the newest meaningful full snapshot only when the
// current raw config is still an installer skeleton. The current WebUI stays
// authoritative; an empty snapshot cookie also retains the current binding.
func AutoRestore(opts Options, current []byte, extraInternalDirs []string) ([]byte, Snapshot, bool, error) {
	if !IsPristine(current) {
		return current, Snapshot{}, false, nil
	}
	candidate, ok := FindRestorable(opts, extraInternalDirs)
	if !ok {
		return current, Snapshot{}, false, nil
	}
	raw, err := readBounded(candidate.Path)
	if err != nil {
		return current, Snapshot{}, false, err
	}
	restored, err := restoreRaw(opts, raw, current, false, true)
	if err != nil {
		return current, candidate, false, fmt.Errorf("自动接回 %s: %w", candidate.Name, err)
	}
	return restored, candidate, true, nil
}
