package backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"qas-poc/notify"
	"qas-poc/plugins"
)

var safeRootFields = map[string]bool{
	"tasklist": true, "magic_regex": true, "crontab": true,
	"local_download": true, "run_logs": true, "task_archive": true,
	"network": true,
}

const (
	fieldSecret = "secret"
	fieldURL    = "url"
	fieldSafe   = "safe"
)

// pushKeyKinds is deliberately exhaustive. The coverage test checks it against
// notify.KnownConfigKeys so a newly added channel must be classified here.
var pushKeyKinds = map[string]string{
	"HITOKOTO":  fieldSafe,
	"BARK_PUSH": fieldSecret, "BARK_ARCHIVE": fieldSafe,
	"BARK_GROUP": fieldSafe, "BARK_SOUND": fieldSafe,
	"BARK_ICON": fieldURL, "BARK_LEVEL": fieldSafe, "BARK_URL": fieldURL,
	"CONSOLE":       fieldSafe,
	"DD_BOT_SECRET": fieldSecret, "DD_BOT_TOKEN": fieldSecret,
	"FSKEY":     fieldSecret,
	"GOBOT_URL": fieldURL, "GOBOT_QQ": fieldSafe, "GOBOT_TOKEN": fieldSecret,
	"GOTIFY_URL": fieldURL, "GOTIFY_TOKEN": fieldSecret, "GOTIFY_PRIORITY": fieldSafe,
	"IGOT_PUSH_KEY": fieldSecret, "PUSH_KEY": fieldSecret,
	"DEER_KEY": fieldSecret, "DEER_URL": fieldURL,
	"CHAT_URL": fieldURL, "CHAT_TOKEN": fieldSecret,
	"PUSH_PLUS_TOKEN": fieldSecret, "PUSH_PLUS_USER": fieldSafe,
	"PUSH_PLUS_TEMPLATE": fieldSafe, "PUSH_PLUS_CHANNEL": fieldSafe,
	"PUSH_PLUS_WEBHOOK": fieldURL, "PUSH_PLUS_CALLBACKURL": fieldURL,
	"PUSH_PLUS_TO":      fieldSafe,
	"WE_PLUS_BOT_TOKEN": fieldSecret, "WE_PLUS_BOT_RECEIVER": fieldSafe,
	"WE_PLUS_BOT_VERSION": fieldSafe,
	"QMSG_KEY":            fieldSecret, "QMSG_TYPE": fieldSafe,
	"QYWX_ORIGIN": fieldURL, "QYWX_AM": fieldSecret, "QYWX_KEY": fieldSecret,
	"TG_BOT_TOKEN": fieldSecret, "TG_USER_ID": fieldSafe,
	"TG_API_HOST": fieldURL, "TG_PROXY_AUTH": fieldSecret,
	"TG_PROXY_HOST": fieldSafe, "TG_PROXY_PORT": fieldSafe,
	"AIBOTK_KEY": fieldSecret, "AIBOTK_TYPE": fieldSafe, "AIBOTK_NAME": fieldSafe,
	"SMTP_SERVER": fieldSafe, "SMTP_SSL": fieldSafe, "SMTP_EMAIL": fieldSafe,
	"SMTP_PASSWORD": fieldSecret, "SMTP_NAME": fieldSafe,
	"SMTP_EMAIL_TO": fieldSafe, "SMTP_NAME_TO": fieldSafe,
	"PUSHME_KEY": fieldSecret, "PUSHME_URL": fieldURL,
	"CHRONOCAT_QQ": fieldSafe, "CHRONOCAT_TOKEN": fieldSecret, "CHRONOCAT_URL": fieldURL,
	"DODO_BOTTOKEN": fieldSecret, "DODO_BOTID": fieldSafe,
	"DODO_LANDSOURCEID": fieldSafe, "DODO_SOURCEID": fieldSafe,
	"WEBHOOK_URL": fieldSecret, "WEBHOOK_BODY": fieldSecret,
	"WEBHOOK_HEADERS": fieldSecret, "WEBHOOK_METHOD": fieldSafe,
	"WEBHOOK_CONTENT_TYPE": fieldSafe,
	"NTFY_URL":             fieldSecret, "NTFY_TOPIC": fieldSecret, "NTFY_PRIORITY": fieldSafe,
	"NTFY_TOKEN": fieldSecret, "NTFY_USERNAME": fieldSecret,
	"NTFY_PASSWORD": fieldSecret, "NTFY_ACTIONS": fieldSecret,
	"WXPUSHER_APP_TOKEN": fieldSecret, "WXPUSHER_TOPIC_IDS": fieldSafe,
	"WXPUSHER_UIDS":     fieldSafe,
	"QUARK_SIGN_NOTIFY": fieldSafe, "QUARK_RUN_NOTIFY": fieldSafe,
	notify.SuccessDigestMinutesKey: fieldSafe,
}

var pluginFieldKinds = map[string]string{
	"global_enable": fieldSafe, "max_concurrent": fieldSafe,
	"webhook": fieldURL, "strmtask": fieldSafe, "xlist_path_fix": fieldSafe,
	"url": fieldURL, "token": fieldSecret, "storage_id": fieldSafe,
	"cookie": fieldSecret, "config_id": fieldSafe,
	"strm_save_dir": fieldSafe, "strm_replace_host": fieldURL,
	"quark_storage_id": fieldSafe, "save_storage_id": fieldSafe,
	"tv_mode": fieldSafe, "host_port": fieldSafe, "secret": fieldSecret,
	"dir": fieldSafe,
}

// Redact removes credentials using the explicit QAS config schema. Unknown
// root keys, channels, sources, plugins, and nested fields are dropped.
func Redact(raw []byte) ([]byte, error) {
	if err := validateBytes(raw); err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make(map[string]any)
	for key, value := range doc {
		switch key {
		case "cookie":
			out[key] = make([]string, 0)
		case "webui":
			section, err := decodeObject(value)
			if err != nil {
				return nil, fmt.Errorf("webui: %w", err)
			}
			out[key] = redactWebUI(section)
		case "push_config":
			section, err := decodeObject(value)
			if err != nil {
				return nil, fmt.Errorf("push_config: %w", err)
			}
			out[key] = redactPush(section)
		case "source":
			section, err := decodeObject(value)
			if err != nil {
				return nil, fmt.Errorf("source: %w", err)
			}
			out[key] = redactSources(section)
		case "plugins":
			section, err := decodeObject(value)
			if err != nil {
				return nil, fmt.Errorf("plugins: %w", err)
			}
			out[key] = redactPlugins(section)
		default:
			if safeRootFields[key] {
				out[key] = value
			}
		}
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func decodeObject(raw json.RawMessage) (map[string]any, error) {
	if isNull(raw) {
		return map[string]any{}, nil
	}
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if value == nil {
		value = map[string]any{}
	}
	return value, nil
}

func redactWebUI(section map[string]any) map[string]any {
	out := make(map[string]any)
	if username, ok := section["username"].(string); ok {
		out["username"] = username
	}
	if _, ok := section["password"]; ok {
		out["password"] = ""
	}
	return out
}

func redactPush(section map[string]any) map[string]any {
	out := make(map[string]any)
	known := make(map[string]bool)
	for _, key := range notify.KnownConfigKeys() {
		known[key] = true
	}
	for key, value := range section {
		switch {
		case key == "events":
			if events, ok := safeEvents(value); ok {
				out[key] = events
			}
		case !known[key]:
			continue
		default:
			switch pushKeyKinds[key] {
			case fieldSecret:
				out[key] = ""
			case fieldURL:
				if text, ok := value.(string); ok {
					out[key] = sanitizeURL(text)
				} else {
					out[key] = ""
				}
			case fieldSafe:
				if safeScalar(value) {
					out[key] = value
				}
			}
		}
	}
	return out
}

func safeEvents(value any) (any, bool) {
	known := make(map[string]bool)
	for _, name := range notify.EventNames() {
		known[name] = true
	}
	clean := func(items []string) []string {
		out := make([]string, 0, len(items))
		seen := make(map[string]bool)
		for _, name := range items {
			name = strings.TrimSpace(name)
			if known[name] && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
		return out
	}
	switch typed := value.(type) {
	case string:
		return strings.Join(clean(strings.Split(typed, ",")), ","), true
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return nil, false
			}
			items = append(items, text)
		}
		return clean(items), true
	default:
		return nil, false
	}
}

func redactSources(section map[string]any) map[string]any {
	out := make(map[string]any)
	if value, ok := section["cloudsaver"].(map[string]any); ok {
		cloud := make(map[string]any)
		copyBool(cloud, value, "enable")
		copyURL(cloud, value, "server")
		copyURLList(cloud, value, "servers")
		copyString(cloud, value, "username")
		if _, exists := value["password"]; exists {
			cloud["password"] = ""
		}
		if _, exists := value["token"]; exists {
			cloud["token"] = ""
		}
		out["cloudsaver"] = cloud
	}
	if value, ok := section["pansou"].(map[string]any); ok {
		pansou := make(map[string]any)
		copyBool(pansou, value, "enable")
		copyURL(pansou, value, "server")
		copyURLList(pansou, value, "servers")
		copyString(pansou, value, "mode")
		if embedded, ok := value["embedded"].(map[string]any); ok {
			pansou["embedded"] = redactPanSouEmbedded(embedded)
		}
		out["pansou"] = pansou
	}
	if value, ok := section["xiageba"].(map[string]any); ok {
		xiageba := make(map[string]any)
		copyBool(xiageba, value, "enable")
		copyURL(xiageba, value, "server")
		out["xiageba"] = xiageba
	}
	return out
}

func redactPanSouEmbedded(section map[string]any) map[string]any {
	out := make(map[string]any)
	copyStringList(out, section, "plugins")
	copyStringList(out, section, "channels")
	copyURL(out, section, "proxy_url")
	for _, key := range []string{
		"cache_max_size_mb", "outbound_concurrency", "background_workers",
		"background_tasks", "batch_timeout_seconds", "plugin_timeout_seconds",
		"async_response_timeout_seconds",
	} {
		if value, ok := section[key]; ok && safeNumber(value) {
			out[key] = value
		}
	}
	return out
}

func redactPlugins(section map[string]any) map[string]any {
	out := make(map[string]any)
	for name, fields := range plugins.ConfigDefaults() {
		value, ok := section[name].(map[string]any)
		if !ok {
			continue
		}
		clean := make(map[string]any)
		for field := range fields {
			current, present := value[field]
			if !present {
				continue
			}
			switch pluginFieldKinds[field] {
			case fieldSecret:
				clean[field] = ""
			case fieldURL:
				if text, ok := current.(string); ok {
					clean[field] = sanitizeURL(text)
				} else {
					clean[field] = ""
				}
			case fieldSafe:
				if safeScalar(current) {
					clean[field] = current
				}
			}
		}
		out[name] = clean
	}
	return out
}

func copyBool(out, in map[string]any, key string) {
	if value, ok := in[key].(bool); ok {
		out[key] = value
	}
}

func copyString(out, in map[string]any, key string) {
	if value, ok := in[key].(string); ok {
		out[key] = value
	}
}

func copyURL(out, in map[string]any, key string) {
	if value, ok := in[key].(string); ok {
		out[key] = sanitizeURL(value)
	}
}

func copyURLList(out, in map[string]any, key string) {
	items, ok := in[key].([]any)
	if !ok {
		return
	}
	clean := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			clean = append(clean, sanitizeURL(text))
		}
	}
	out[key] = clean
}

func copyStringList(out, in map[string]any, key string) {
	items, ok := in[key].([]any)
	if !ok {
		return
	}
	clean := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			clean = append(clean, text)
		}
	}
	out[key] = clean
}

func safeScalar(value any) bool {
	switch value.(type) {
	case nil, string, bool, json.Number, float64:
		return true
	default:
		return false
	}
}

func safeNumber(value any) bool {
	switch value.(type) {
	case json.Number, float64:
		return true
	default:
		return false
	}
}

// sanitizeURL keeps a non-secret endpoint shape while removing userinfo,
// query strings, and fragments that frequently carry bearer credentials.
func sanitizeURL(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return ""
	}
	if parsed.Scheme == "" && parsed.Host == "" {
		// Bare host:port values are common in this config, but a query, fragment,
		// or userinfo in an otherwise bare value is never preserved.
		if strings.ContainsAny(text, "@?#") {
			return ""
		}
		return text
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String()
}
