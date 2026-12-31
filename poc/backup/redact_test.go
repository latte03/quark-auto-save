package backup

import (
	"encoding/json"
	"strings"
	"testing"

	"qas-poc/notify"
	"qas-poc/plugins"
)

func TestRedactionSchemaCoversAllChannelsAndPlugins(t *testing.T) {
	for _, key := range notify.KnownConfigKeys() {
		kind, ok := pushKeyKinds[key]
		if !ok || (kind != fieldSecret && kind != fieldURL && kind != fieldSafe) {
			t.Errorf("notification key %s has no explicit redaction classification", key)
		}
	}
	for plugin, fields := range plugins.ConfigDefaults() {
		for field := range fields {
			kind, ok := pluginFieldKinds[field]
			if !ok || (kind != fieldSecret && kind != fieldURL && kind != fieldSafe) {
				t.Errorf("plugin %s field %s has no explicit redaction classification", plugin, field)
			}
		}
	}
}

func TestRedactRemovesSchemaSecretsAndUnknownStructures(t *testing.T) {
	const marker = "TOP_SECRET_MARKER"
	push := make(map[string]any)
	for _, key := range notify.KnownConfigKeys() {
		switch pushKeyKinds[key] {
		case fieldSecret:
			push[key] = marker
		case fieldURL:
			push[key] = "https://user:" + marker + "@example.com/base?token=" + marker + "#" + marker
		default:
			push[key] = "safe"
		}
	}
	push["events"] = []any{"download_done", "unknown-event", "download_done"}
	push["UNKNOWN_CHANNEL"] = marker

	pluginSections := make(map[string]any)
	for plugin, fields := range plugins.ConfigDefaults() {
		section := make(map[string]any)
		for field := range fields {
			switch pluginFieldKinds[field] {
			case fieldSecret:
				section[field] = marker
			case fieldURL:
				section[field] = "https://user:" + marker + "@example.com/base?token=" + marker
			default:
				section[field] = "safe"
			}
		}
		section["UNKNOWN_FIELD"] = marker
		pluginSections[plugin] = section
	}
	pluginSections["future_plugin"] = map[string]any{"token": marker}

	doc := map[string]any{
		"cookie":      "a=" + marker,
		"webui":       map[string]any{"username": "admin", "password": marker, "unknown": marker},
		"push_config": push, "plugins": pluginSections,
		"source": map[string]any{
			"cloudsaver": map[string]any{
				"enable": true, "server": "https://user:" + marker + "@cs.example/base?token=" + marker,
				"servers":  []any{"https://user:" + marker + "@cs2.example/base?token=" + marker},
				"username": "alice", "password": marker, "token": marker, "unknown": marker,
			},
			"pansou": map[string]any{
				"enable": true, "server": "https://ps.example/base?token=" + marker,
				"mode": "remote", "embedded": map[string]any{
					"proxy_url": "http://user:" + marker + "@proxy.example:8080?token=" + marker,
					"plugins":   []any{"plugin"},
					"unknown":   marker,
				},
			},
			"xiageba":       map[string]any{"enable": true, "server": "https://xb.example/?token=" + marker},
			"future_source": map[string]any{"token": marker},
		},
		"tasklist": []any{map[string]any{
			"taskname": "keep-me", "shareurl": "https://example.com/share?pwd=SHARE_CODE",
		}},
		"magic_regex": []any{map[string]any{"name": "custom", "pattern": "x", "replace": "y"}},
		"future_root": map[string]any{"token": marker},
	}
	raw := mustJSON(t, doc)
	redacted, err := Redact(raw)
	if err != nil {
		t.Fatal(err)
	}
	text := string(redacted)
	if strings.Contains(text, marker) {
		t.Fatalf("redacted config leaked schema marker:\n%s", text)
	}
	if strings.Contains(text, `"***"`) {
		t.Fatal("redaction must blank or drop secrets, not use a star placeholder")
	}
	if !strings.Contains(text, "SHARE_CODE") || !strings.Contains(text, "keep-me") {
		t.Fatal("user task content must be retained")
	}
	if strings.Contains(text, "future_source") || strings.Contains(text, "future_plugin") ||
		strings.Contains(text, "UNKNOWN_CHANNEL") || strings.Contains(text, "future_root") {
		t.Fatal("unknown schema structures must be dropped")
	}
	var out map[string]any
	if err := json.Unmarshal(redacted, &out); err != nil {
		t.Fatal(err)
	}
	cookie, ok := out["cookie"].([]any)
	if !ok || len(cookie) != 0 {
		t.Fatalf("cookie = %#v, want []", out["cookie"])
	}
	webui := out["webui"].(map[string]any)
	if webui["password"] != "" || webui["username"] != "admin" {
		t.Fatalf("webui = %#v", webui)
	}
}
