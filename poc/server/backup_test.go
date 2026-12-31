package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qas-poc/backup"
)

func backupTestConfig(t *testing.T, password, taskName, cookie, downloadRoot string) []byte {
	t.Helper()
	tasks := make([]any, 0, 1)
	if taskName != "" {
		tasks = append(tasks, map[string]any{
			"taskname": taskName, "shareurl": "https://example.com/share/" + taskName, "savepath": "/media",
		})
	}
	doc := map[string]any{
		"webui":          map[string]any{"username": "admin", "password": password},
		"cookie":         cookie,
		"tasklist":       tasks,
		"local_download": map[string]any{"dir": downloadRoot, "concurrency": 2, "min_free_gb": 5},
		"run_logs":       map[string]any{"keep": 20},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func writeBackupTestConfig(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func backupPostJSON(t *testing.T, client *http.Client, url string, value any) (*http.Response, []byte) {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return response, raw
}

func TestBackupAPIAndSaveSnapshots(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	downloadRoot := filepath.Join(root, "downloads")
	if err := os.MkdirAll(downloadRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.json")
	password := "BACKUP_TEST_PASSWORD"
	cookie := "backup_test=COOKIE_SECRET"
	writeBackupTestConfig(t, configPath, backupTestConfig(t, password, "backup-task", cookie, downloadRoot))
	instance, err := New(Options{
		ConfigPath: configPath, DataDir: dataDir,
		Logger: log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if instance.scheduler != nil && instance.scheduler.current != nil {
			instance.scheduler.current.Stop()
		}
	})
	ts := httptest.NewServer(instance.Handler())
	defer ts.Close()
	client := loginClientWithPassword(t, ts.URL, password)

	response, raw := backupPostJSON(t, client, ts.URL+"/api/backup/run", map[string]any{})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("backup run = %d: %s", response.StatusCode, raw)
	}
	opts := backup.Options{DataDir: dataDir, DownloadRoot: downloadRoot}
	if got := len(backup.List(opts)); got < 2 {
		t.Fatalf("snapshot count = %d, want internal + external", got)
	}

	for _, keep := range []int{17, 18} {
		body, _ := json.Marshal(map[string]any{"run_logs": map[string]any{"keep": keep}})
		request, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/config", bytes.NewReader(body))
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("config save keep=%d = %d", keep, response.StatusCode)
		}
	}
	var external *backup.Snapshot
	for _, item := range backup.List(opts) {
		if item.Source == backup.SourceExternal {
			copy := item
			external = &copy
			break
		}
	}
	if external == nil {
		t.Fatal("external snapshot missing")
	}
	raw, err = os.ReadFile(external.Path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, password) || strings.Contains(text, cookie) ||
		strings.Contains(text, "COOKIE_SECRET") {
		t.Fatal("external snapshot leaked WebUI or Cookie credentials")
	}
}

func TestValidateExternalBackupRootRequiresMountedStorageSpace(t *testing.T) {
	if err := ValidateExternalBackupRoot(filepath.Join(t.TempDir(), "downloads")); err != nil {
		t.Fatalf("non-storage path must not be blocked: %v", err)
	}
	stubMounts(t, []string{"/"}, nil)
	if err := ValidateExternalBackupRoot("/vol2/1000/media"); err == nil {
		t.Fatal("unmounted storage space must reject external backup root")
	}
	stubMounts(t, []string{"/vol2"}, nil)
	if err := ValidateExternalBackupRoot("/vol2/1000/media"); err != nil {
		t.Fatalf("mounted storage space must be accepted: %v", err)
	}
}

func TestBackupRestoreReplacesFullConfigAndExpiresSession(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	configPath := filepath.Join(root, "config.json")
	oldRaw := backupTestConfig(t, "OLD_FULL_PASSWORD", "old-restored-task", "old=OLD_FULL_COOKIE", "")
	oldResult, err := backup.WriteInternal(backup.Options{DataDir: dataDir}, oldRaw)
	if err != nil {
		t.Fatal(err)
	}
	oldName := filepath.Base(oldResult.Written[0])
	writeBackupTestConfig(t, configPath, backupTestConfig(t, "CURRENT_PASSWORD", "current-task", "current=CURRENT_COOKIE", ""))
	instance, err := New(Options{
		ConfigPath: configPath, DataDir: dataDir,
		Logger: log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if instance.scheduler != nil && instance.scheduler.current != nil {
			instance.scheduler.current.Stop()
		}
	})
	ts := httptest.NewServer(instance.Handler())
	defer ts.Close()
	client := loginClientWithPassword(t, ts.URL, "CURRENT_PASSWORD")

	response, raw := backupPostJSON(t, client, ts.URL+"/api/backup/restore", map[string]any{
		"source": backup.SourceInternal, "name": oldName,
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("restore = %d: %s", response.StatusCode, raw)
	}
	var payload struct {
		Data struct {
			ReloginRequired bool `json:"relogin_required"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Data.ReloginRequired {
		t.Fatal("full internal restore did not flag relogin_required")
	}
	cleared := false
	for _, cookie := range response.Cookies() {
		if cookie.Name == sessionCookie && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("full internal restore did not clear the current session cookie")
	}
	tasks := instance.store.Tasks()
	if len(tasks) != 1 || tasks[0].TaskName != "old-restored-task" {
		t.Fatalf("tasks after restore = %#v", tasks)
	}
	oldClient := loginClientWithPassword(t, ts.URL, "OLD_FULL_PASSWORD")
	response, err = oldClient.Get(ts.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("old snapshot credentials cannot log in after restore: %d", response.StatusCode)
	}
}

func TestBackupRestoreRejectsActiveDownloadQueue(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	configPath := filepath.Join(root, "config.json")
	writeBackupTestConfig(t, configPath, backupTestConfig(t, "QUEUE_PASSWORD", "queue-task", "", ""))
	instance, err := New(Options{
		ConfigPath: configPath, DataDir: dataDir,
		Logger: log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if instance.scheduler != nil && instance.scheduler.current != nil {
			instance.scheduler.current.Stop()
		}
	})
	snapshots := backup.List(backup.Options{DataDir: dataDir})
	if len(snapshots) == 0 {
		t.Fatal("startup snapshot missing")
	}
	instance.downloads.mu.Lock()
	instance.downloads.jobs["queued"] = &downloadJob{ID: "queued", status: "queued"}
	instance.downloads.order = append(instance.downloads.order, "queued")
	instance.downloads.mu.Unlock()
	ts := httptest.NewServer(instance.Handler())
	defer ts.Close()
	client := loginClientWithPassword(t, ts.URL, "QUEUE_PASSWORD")
	response, raw := backupPostJSON(t, client, ts.URL+"/api/backup/restore", map[string]any{
		"source": snapshots[0].Source, "name": snapshots[0].Name,
	})
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("restore with queued download = %d: %s", response.StatusCode, raw)
	}
}

func TestEmptyInstallAutoRestoresMeaningfulSnapshotAndKeepsWebUI(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	opts := backup.Options{DataDir: dataDir}
	oldRaw := backupTestConfig(t, "OLD_AUTO_PASSWORD", "auto-restored-task", "", "")
	result, err := backup.WriteInternal(opts, oldRaw)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.json")
	writeBackupTestConfig(t, configPath, backupTestConfig(t, "NEW_INSTALL_PASSWORD", "", "", ""))
	instance, err := New(Options{
		ConfigPath: configPath, DataDir: dataDir,
		Logger: log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if instance.scheduler != nil && instance.scheduler.current != nil {
			instance.scheduler.current.Stop()
		}
	})
	if instance.autoRestore == nil || instance.autoRestore.Name != filepath.Base(result.Written[0]) {
		t.Fatalf("auto restore status = %+v", instance.autoRestore)
	}
	tasks := instance.store.Tasks()
	if len(tasks) != 1 || tasks[0].TaskName != "auto-restored-task" {
		t.Fatalf("auto-restored tasks = %#v", tasks)
	}
	_, password := instance.store.WebUI()
	if password != "NEW_INSTALL_PASSWORD" {
		t.Fatalf("auto restore replaced current WebUI password: %q", password)
	}
}

func loginClientWithPassword(t *testing.T, base, password string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	body, _ := json.Marshal(map[string]any{"username": "admin", "password": password})
	response, err := client.Post(base+"/api/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login with %q status = %d", password, response.StatusCode)
	}
	return client
}
