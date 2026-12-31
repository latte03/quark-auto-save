package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactedRestoreKeepsCurrentLoginAndCookie(t *testing.T) {
	opts := Options{DataDir: t.TempDir()}
	externalRoot := t.TempDir()
	opts.DownloadRoot = externalRoot
	old := map[string]any{
		"tasklist": []any{map[string]any{
			"taskname": "restored-task", "shareurl": "https://example.com/old", "savepath": "/old",
		}},
		"webui":  map[string]any{"username": "old-user", "password": "OLD_PASSWORD_VALUE"},
		"cookie": "old=FAKE_OLD_COOKIE",
		"source": map[string]any{"cloudsaver": map[string]any{
			"enable": true, "server": "https://new-source.example", "token": "OLD_SOURCE_TOKEN",
		}},
		"push_config": map[string]any{"FSKEY": "OLD_PUSH_SECRET"},
		"plugins": map[string]any{"alist": map[string]any{
			"url": "https://new-alist.example", "token": "OLD_PLUGIN_TOKEN", "storage_id": "s1",
		}},
	}
	if _, err := WriteExternal(opts, mustJSON(t, old)); err != nil {
		t.Fatal(err)
	}
	var snap Snapshot
	for _, item := range List(opts) {
		if item.Source == SourceExternal {
			snap = item
			break
		}
	}
	if snap.Name == "" {
		t.Fatal("external snapshot not listed")
	}
	current := map[string]any{
		"tasklist": []any{map[string]any{
			"taskname": "current-task", "shareurl": "https://example.com/current", "savepath": "/current",
		}},
		"webui":       map[string]any{"username": "current-user", "password": "CURRENT_PASSWORD"},
		"cookie":      "current=FAKE_CURRENT_COOKIE",
		"source":      map[string]any{"cloudsaver": map[string]any{"token": "CURRENT_SOURCE_TOKEN"}},
		"push_config": map[string]any{"FSKEY": "CURRENT_PUSH_SECRET"},
		"plugins":     map[string]any{"alist": map[string]any{"token": "CURRENT_PLUGIN_TOKEN"}},
	}
	currentRaw := mustJSON(t, current)
	restored, err := Restore(opts, snap, currentRaw, true)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(restored, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(restored), "restored-task") {
		t.Fatal("restored task missing")
	}
	webui := out["webui"].(map[string]any)
	if webui["username"] != "current-user" || webui["password"] != "CURRENT_PASSWORD" {
		t.Fatalf("redacted restore replaced current WebUI: %#v", webui)
	}
	if out["cookie"] != "current=FAKE_CURRENT_COOKIE" {
		t.Fatalf("redacted restore did not retain current cookie: %#v", out["cookie"])
	}
	text := string(restored)
	if strings.Contains(text, "CURRENT_SOURCE_TOKEN") ||
		strings.Contains(text, "CURRENT_PUSH_SECRET") ||
		strings.Contains(text, "CURRENT_PLUGIN_TOKEN") ||
		strings.Contains(text, "OLD_SOURCE_TOKEN") ||
		strings.Contains(text, "OLD_PUSH_SECRET") ||
		strings.Contains(text, "OLD_PLUGIN_TOKEN") {
		t.Fatal("redacted restore bound secrets across snapshot sections")
	}
	rollback := listDir(InternalDir(opts.DataDir), SourceInternal)
	if len(rollback) != 1 || !rollback[0].Valid {
		t.Fatalf("rollback snapshots = %#v", rollback)
	}
	rollbackRaw, err := os.ReadFile(rollback[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(rollbackRaw) != string(currentRaw) {
		t.Fatal("rollback snapshot is not the exact current config")
	}
}

func TestFullRestoreReplacesCredentialsAndRejectsTraversal(t *testing.T) {
	opts := Options{DataDir: t.TempDir()}
	old := configWithTask(t, "old-full", "old=OLD_COOKIE")
	if _, err := WriteInternal(opts, old); err != nil {
		t.Fatal(err)
	}
	var snap Snapshot
	for _, item := range listDir(InternalDir(opts.DataDir), SourceInternal) {
		snap = item
		break
	}
	current := configWithTask(t, "current-full", "current=FAKE_CURRENT_COOKIE")
	restored, err := Restore(opts, snap, current, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != string(old) {
		t.Fatal("full internal restore must replace the whole config")
	}
	snap.Name = filepath.Join("..", "outside.json")
	if _, err := Restore(opts, snap, current, false); err == nil {
		t.Fatal("path traversal snapshot name was accepted")
	}
}

func TestRestoreAbortsWhenRollbackCannotBeWritten(t *testing.T) {
	parent := t.TempDir()
	blocker := filepath.Join(parent, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{DataDir: blocker}
	sourceDir := t.TempDir()
	raw := configWithTask(t, "target", "")
	if err := os.WriteFile(filepath.Join(sourceDir, "config-20261231-120000-000.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot{Source: SourceInternal, Name: "config-20261231-120000-000.json"}
	if _, err := Restore(opts, snap, configWithTask(t, "current", ""), false); err == nil {
		t.Fatal("restore continued after rollback creation failed")
	}
}

func TestImportUsesRedactedProtectionAndRollback(t *testing.T) {
	opts := Options{DataDir: t.TempDir()}
	current := map[string]any{
		"tasklist": []any{map[string]any{"taskname": "current", "shareurl": "https://example.com/c", "savepath": "/c"}},
		"webui":    map[string]any{"username": "admin", "password": "KEEP_THIS_PASSWORD"},
		"cookie":   "current=FAKE_CURRENT_COOKIE",
	}
	incoming := map[string]any{
		"tasklist":    []any{map[string]any{"taskname": "imported", "shareurl": "https://example.com/i", "savepath": "/i"}},
		"webui":       map[string]any{"username": "old", "password": "IMPORTED_PASSWORD"},
		"cookie":      "incoming=FAKE_INCOMING_COOKIE",
		"push_config": map[string]any{"FSKEY": "IMPORTED_SECRET"},
	}
	restored, err := RestoreImport(opts, mustJSON(t, incoming), mustJSON(t, current))
	if err != nil {
		t.Fatal(err)
	}
	text := string(restored)
	if !strings.Contains(text, "imported") || !strings.Contains(text, "KEEP_THIS_PASSWORD") {
		t.Fatal("import restore did not preserve current login or imported task")
	}
	if strings.Contains(text, "IMPORTED_PASSWORD") || strings.Contains(text, "IMPORTED_COOKIE") ||
		strings.Contains(text, "IMPORTED_SECRET") {
		t.Fatal("import kept secrets from the imported document")
	}
}
