package backup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"qas-poc/plugins"
	"qas-poc/quark"
)

func defaultSkeleton(t *testing.T, password string) []byte {
	t.Helper()
	rules := make([]quark.Rule, 0, 2)
	rules = append(rules, quark.Rule{
		Name:    "$TV",
		Pattern: `.*?([Ss]\d{1,2})?(?:[第EePpXx\.\-\_\( ]{1,2}|^)(\d{1,3})(?!\d).*?\.(mp4|mkv)`,
		Replace: `\1E\2.\3`,
	}, quark.Rule{
		Name:    "$BLACK_WORD",
		Pattern: `^(?!.*纯享)(?!.*加更)(?!.*超前企划)(?!.*训练室)(?!.*蒸蒸日上).*`,
	})
	doc := map[string]any{
		"cookie": "", "webui": map[string]any{"username": "admin", "password": password},
		"crontab": defaultCrontab, "magic_regex": rules,
		"plugins": plugins.ConfigDefaults(), "source": sourceDefaults(),
		"push_config": map[string]any{}, "tasklist": make([]any, 0),
		"local_download": map[string]any{"dir": "", "concurrency": 2, "min_free_gb": 5},
		"run_logs":       map[string]any{"keep": 20}, "task_archive": map[string]any{"auto_once": false},
		"network": map[string]any{"listen_ipv6": false},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func configWithTask(t *testing.T, name, cookie string) []byte {
	t.Helper()
	doc := map[string]any{
		"cookie": cookie,
		"webui":  map[string]any{"username": "admin", "password": "current-pass"},
		"tasklist": []any{map[string]any{
			"taskname": name, "shareurl": "https://example.com/s/" + name, "savepath": "/media",
		}},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cases := []struct {
		name string
		body string
		ok   bool
	}{
		{"empty", "", false},
		{"json", "{", false},
		{"unrelated", `{"hello":"world"}`, false},
		{"bad-tasks", `{"tasklist":{"bad":true}}`, false},
		{"bad-cookie", `{"cookie":{"bad":true}}`, false},
		{"bad-magic", `{"magic_regex":"no"}`, false},
		{"cookie-string", `{"cookie":"a=1"}`, true},
		{"cookie-list", `{"cookie":["a=1"]}`, true},
		{"unknown-root", `{"tasklist":[],"future":{"x":1}}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(write(tc.name+".json", tc.body))
			if (err == nil) != tc.ok {
				t.Fatalf("Validate() error = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestMeaningfulAndPristineUseOriginalSchema(t *testing.T) {
	pristine := defaultSkeleton(t, "current-pass")
	if IsMeaningful(pristine) {
		t.Fatal("default install skeleton must not be meaningful")
	}
	if !IsPristine(pristine) {
		t.Fatal("default install skeleton must be pristine")
	}
	if IsPristine([]byte("{broken")) {
		t.Fatal("malformed JSON must not be treated as pristine")
	}
	if !IsPristine(nil) {
		t.Fatal("missing config is pristine")
	}
	if !IsMeaningful(configWithTask(t, "a", "")) {
		t.Fatal("task data must be meaningful")
	}

	var doc map[string]any
	if err := json.Unmarshal(pristine, &doc); err != nil {
		t.Fatal(err)
	}
	doc["cookie"] = "a=1"
	if !IsMeaningful(mustJSON(t, doc)) {
		t.Fatal("cookie binding must be meaningful")
	}
	doc["cookie"] = ""
	sourceSection := doc["source"].(map[string]any)
	sourceSection["cloudsaver"].(map[string]any)["enable"] = true
	if !IsMeaningful(mustJSON(t, doc)) {
		t.Fatal("enabled search source must be meaningful")
	}
	sourceSection["cloudsaver"].(map[string]any)["enable"] = false
	doc["push_config"].(map[string]any)["SUCCESS_DIGEST_MINUTES"] = "0"
	if !IsMeaningful(mustJSON(t, doc)) {
		t.Fatal("explicitly disabled success digest must be meaningful")
	}
}

func TestSnapshotRotationDedupAndCollision(t *testing.T) {
	opts := Options{DataDir: t.TempDir()}
	for i := 0; i < 7; i++ {
		raw := configWithTask(t, "task-"+strings.Repeat("x", i+1), "")
		if _, err := WriteInternal(opts, raw); err != nil {
			t.Fatal(err)
		}
	}
	dir := InternalDir(opts.DataDir)
	files := snapshotFiles(dir)
	if len(files) != Keep {
		t.Fatalf("got %d snapshots, want %d", len(files), Keep)
	}
	for _, entry := range files {
		if runtime.GOOS != "windows" {
			info, err := entry.Info()
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("%s permissions = %o, want 600", entry.Name(), info.Mode().Perm())
			}
		}
	}
	raw := configWithTask(t, "same", "")
	if _, err := WriteInternal(opts, raw); err != nil {
		t.Fatal(err)
	}
	count := len(snapshotFiles(dir))
	result, err := WriteInternal(opts, raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Skipped) == 0 || len(snapshotFiles(dir)) != count {
		t.Fatal("identical latest snapshot must be skipped")
	}

	collisionDir := t.TempDir()
	now := time.Date(2026, 12, 31, 16, 5, 0, 123000000, time.Local)
	first, err := writeUniqueSnapshot(collisionDir, SourceInternal, false, now, []byte(`{"cookie":""}`))
	if err != nil {
		t.Fatal(err)
	}
	second, err := writeUniqueSnapshot(collisionDir, SourceInternal, false, now, []byte(`{"cookie":"a=1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("low-resolution timestamp collided and overwrote a snapshot")
	}
}

func TestAutoRestoreSkipsDefaultSnapshotAndKeepsWebUI(t *testing.T) {
	dataDir := t.TempDir()
	opts := Options{DataDir: dataDir}
	if _, err := WriteInternal(opts, configWithTask(t, "older-meaningful", "old-cookie")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := WriteInternal(opts, defaultSkeleton(t, "old-pass")); err != nil {
		t.Fatal(err)
	}
	current := defaultSkeleton(t, "new-install-pass")
	restored, snap, ok, err := AutoRestore(opts, current, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !strings.Contains(string(restored), "older-meaningful") {
		t.Fatalf("expected meaningful snapshot, got ok=%v snap=%+v", ok, snap)
	}
	var doc struct {
		WebUI struct {
			Password string `json:"password"`
		} `json:"webui"`
		Cookie string `json:"cookie"`
	}
	if err := json.Unmarshal(restored, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.WebUI.Password != "new-install-pass" {
		t.Fatalf("auto-restore replaced WebUI password with %q", doc.WebUI.Password)
	}
	if doc.Cookie != "old-cookie" {
		t.Fatalf("full snapshot cookie was not restored: %q", doc.Cookie)
	}
	if _, _, ok, err := AutoRestore(opts, configWithTask(t, "live", ""), nil); err != nil || ok {
		t.Fatalf("non-pristine config must not auto-restore (ok=%v err=%v)", ok, err)
	}
}

func TestWriteExternalSkipsWhenRootCheckRejects(t *testing.T) {
	root := t.TempDir()
	opts := Options{
		DownloadRoot: root,
		DownloadRootCheck: func(string) error {
			return errors.New("存储空间未挂载")
		},
	}
	result, err := WriteExternal(opts, configWithTask(t, "task", ""))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Skipped) == 0 {
		t.Fatal("rejected external root must be reported as skipped")
	}
	if _, statErr := os.Stat(filepath.Join(root, ".qas")); !os.IsNotExist(statErr) {
		t.Fatalf("rejected external root must not get a backup directory: %v", statErr)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
