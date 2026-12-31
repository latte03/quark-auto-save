package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"qas-poc/backup"
)

func TestBackupCommandWritesInternalAndConfiguredExternal(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	downloadRoot := filepath.Join(root, "downloads")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(downloadRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.json")
	quotedRoot, err := json.Marshal(downloadRoot)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"webui":{"username":"admin","password":"test-password"},"tasklist":[{"taskname":"backup-cli","shareurl":"https://example.com/s","savepath":"/media"}],"local_download":{"dir":` +
		string(quotedRoot) + `}}`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBackup([]string{"-config", configPath, "-data", dataDir}); err != nil {
		t.Fatal(err)
	}
	if got := len(backup.List(backup.Options{DataDir: dataDir})); got != 1 {
		t.Fatalf("internal snapshots = %d, want 1", got)
	}
	if got := len(backup.List(backup.Options{DownloadRoot: downloadRoot})); got != 1 {
		t.Fatalf("external snapshots = %d, want 1", got)
	}
}
