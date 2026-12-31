package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"qas-poc/atomicfile"
	"qas-poc/backup"
	"qas-poc/notify"
	"qas-poc/plugins"
	"qas-poc/quark"
	"qas-poc/source"
)

const defaultCrontab = "0 8,18,20 * * *"

// Store serializes access to quark_config.json for the HTTP handlers.
type Store struct {
	mu   sync.RWMutex
	cfg  *quark.Config
	path string
	// cache is an immutable parsed view of cfg. Writers clear it while holding
	// mu; Snapshot installs a fresh one under mu.Lock and callers never mutate
	// the cache itself (Snapshot materializes independent tasks per call).
	cache *snapshotCache
	// backup is configured by Server. Standalone Store users (mostly tests)
	// retain the old save semantics without writing snapshots into an unknown
	// data directory.
	backup backup.Options
	logger *log.Logger
}

// snapshotCache holds the config-derived parts of a Snapshot plus the task JSON
// captured when the cache was built. Keeping task bytes here lets each Snapshot
// call create independent tasks with one Unmarshal rather than repeating the
// config decoding, environment scans and per-task Marshal on every request.
//
// Tasks cannot be deep-copied by exported fields alone from this package:
// quark.Task keeps its unknown JSON fields and key order in unexported raw/order
// fields, and callers may call exported methods that read or modify them. Until
// quark.Task grows a Clone method, unmarshalling the cached bytes is the safe
// way to return a genuinely independent task on every call.
type snapshotCache struct {
	snapshot  Snapshot
	tasksJSON [][]byte
}

type Snapshot struct {
	Tasks    []*quark.Task
	Cookies  []string
	Magic    []quark.Rule
	Plugins  map[string]json.RawMessage
	Crontab  string
	Username string
	Password string
	Sources  source.Options
	Push     notify.Config
	Download localDownloadSettings
}

type defaultsNotice struct {
	GeneratedPassword string
}

func OpenStore(path string) (*Store, defaultsNotice, error) {
	cfg, err := quark.LoadConfig(path)
	if err != nil {
		return nil, defaultsNotice{}, err
	}
	notice, err := ensureDefaults(cfg)
	if err != nil {
		return nil, defaultsNotice{}, err
	}
	if err := cfg.Save(); err != nil {
		return nil, defaultsNotice{}, err
	}
	return &Store{cfg: cfg, path: path}, notice, nil
}

func ensureDefaults(cfg *quark.Config) (defaultsNotice, error) {
	notice := defaultsNotice{}
	var webui struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if value := cfg.Raw("webui"); len(value) > 0 {
		_ = json.Unmarshal(value, &webui)
	}
	if webui.Username == "" {
		webui.Username = firstNonEmpty(os.Getenv("WEBUI_USERNAME"), "admin")
	}
	if webui.Password == "" {
		if env := os.Getenv("WEBUI_PASSWORD"); env != "" {
			webui.Password = env
		} else {
			webui.Password = randomPassword()
			notice.GeneratedPassword = webui.Password
		}
	}
	if err := cfg.SetKey("webui", webui); err != nil {
		return notice, err
	}

	var crontab string
	if value := cfg.Raw("crontab"); len(value) > 0 {
		_ = json.Unmarshal(value, &crontab)
	}
	if crontab == "" {
		crontab = defaultCrontab
		if err := cfg.SetKey("crontab", crontab); err != nil {
			return notice, err
		}
	}

	if len(cfg.MagicRegex) == 0 {
		defaults := []quark.Rule{
			{
				Name:    "$TV",
				Pattern: `.*?([Ss]\d{1,2})?(?:[第EePpXx\.\-\_\( ]{1,2}|^)(\d{1,3})(?!\d).*?\.(mp4|mkv)`,
				Replace: `\1E\2.\3`,
			},
			{
				Name:    "$BLACK_WORD",
				Pattern: `^(?!.*纯享)(?!.*加更)(?!.*超前企划)(?!.*训练室)(?!.*蒸蒸日上).*`,
				Replace: "",
			},
		}
		if err := cfg.SetKey("magic_regex", defaults); err != nil {
			return notice, err
		}
	}

	if err := cfg.SetKey("plugins", mergedPlugins(cfg.Plugins)); err != nil {
		return notice, err
	}

	// Merge the stored section onto the defaults instead of decoding straight into
	// it: the defaults carry the pansou mode/embedded keys, and a stored config
	// written by an older build must keep (and gain) them rather than drop them.
	var storedSources map[string]any
	if value := cfg.Raw("source"); len(value) > 0 {
		_ = json.Unmarshal(value, &storedSources)
	}
	if err := cfg.SetKey("source", mergeSources(defaultSources(), storedSources)); err != nil {
		return notice, err
	}

	localDownload := defaultLocalDownload()
	if value := cfg.Raw("local_download"); len(value) > 0 {
		var stored map[string]any
		if err := json.Unmarshal(value, &stored); err == nil && stored != nil {
			localDownload = mergeLocalDownload(localDownload, stored)
		}
	}
	// Overwrite moved to the task itself; drop the retired global key.
	delete(localDownload, "overwrite")
	if err := cfg.SetKey("local_download", localDownload); err != nil {
		return notice, err
	}

	runLogs := defaultRunLogs()
	if value := cfg.Raw("run_logs"); len(value) > 0 {
		var stored map[string]any
		if err := json.Unmarshal(value, &stored); err == nil && stored != nil {
			runLogs = mergeLocalDownload(runLogs, stored)
		}
	}
	if err := cfg.SetKey("run_logs", runLogs); err != nil {
		return notice, err
	}
	taskArchive := defaultTaskArchive()
	if value := cfg.Raw("task_archive"); len(value) > 0 {
		var stored map[string]any
		if err := json.Unmarshal(value, &stored); err == nil && stored != nil {
			taskArchive = mergeLocalDownload(taskArchive, stored)
		}
	}
	if err := cfg.SetKey("task_archive", taskArchive); err != nil {
		return notice, err
	}
	// The listener is IPv4-only unless the operator opts in to IPv6. Existing
	// configs without this section must gain the off switch (not an IPv6
	// wildcard) when the console is upgraded.
	network := defaultNetwork()
	if value := cfg.Raw("network"); len(value) > 0 {
		var stored map[string]any
		if err := json.Unmarshal(value, &stored); err == nil && stored != nil {
			network = mergeLocalDownload(network, stored)
		}
	}
	if _, ok := network["listen_ipv6"].(bool); !ok {
		network["listen_ipv6"] = false
	}
	if err := cfg.SetKey("network", network); err != nil {
		return notice, err
	}
	return notice, nil
}

func defaultLocalDownload() map[string]any {
	return map[string]any{
		"dir":         "",
		"concurrency": 2,
		"min_free_gb": 5,
	}
}

func defaultRunLogs() map[string]any {
	return map[string]any{"keep": 20}
}

// defaultTaskArchive holds the task lifecycle switches. auto_once is off by
// default: a finished one-shot task stays visible as "已完成" until the
// operator archives it (or opts in to automatic archiving here).
func defaultTaskArchive() map[string]any {
	return map[string]any{"auto_once": false}
}

// defaultNetwork keeps public IPv6 listening off. The fnOS launcher passes a
// wildcard IPv4 address; Go's "tcp" listener turns that into a dual-stack
// [::]:port socket, so the server explicitly selects tcp4 unless this flag is
// true.
func defaultNetwork() map[string]any {
	return map[string]any{"listen_ipv6": false}
}

// autoArchiveOnce reports whether a one-shot task that just finished should
// also be archived. Callers hold the store lock.
func autoArchiveOnce(cfg *quark.Config) bool {
	raw := cfg.Raw("task_archive")
	if len(raw) == 0 {
		return false
	}
	var stored struct {
		AutoOnce bool `json:"auto_once"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return false
	}
	return stored.AutoOnce
}

func mergeLocalDownload(defaults, stored map[string]any) map[string]any {
	out := make(map[string]any, len(defaults))
	for key, value := range defaults {
		out[key] = value
	}
	for key, value := range stored {
		out[key] = value
	}
	return out
}

func mergedPlugins(existing map[string]json.RawMessage) map[string]any {
	out := map[string]any{}
	for name, raw := range existing {
		var section map[string]any
		if err := json.Unmarshal(raw, &section); err == nil {
			out[name] = section
		}
	}
	for name, defaults := range plugins.ConfigDefaults() {
		section, ok := out[name].(map[string]any)
		if !ok {
			section = map[string]any{}
			out[name] = section
		}
		for key, value := range defaults {
			if _, present := section[key]; !present {
				section[key] = value
			}
		}
	}
	return out
}

// visiblePlugins limits the settings payload to plugins this build implements;
// sections for unported plugins stay untouched on disk.
func visiblePlugins(existing map[string]json.RawMessage) map[string]any {
	merged := mergedPlugins(existing)
	out := map[string]any{}
	for name := range plugins.ConfigDefaults() {
		out[name] = merged[name]
	}
	return out
}

func defaultSources() map[string]any {
	return map[string]any{
		"cloudsaver": map[string]any{
			"enable": false, "server": "", "username": "", "password": "", "token": "",
		},
		"pansou": map[string]any{
			"enable": false,
			"server": "",
			// mode 空/未知都按 auto 处理，所以老配置（没有这个键）行为不变。
			"mode":     source.PanSouModeAuto,
			"embedded": defaultPanSouEmbedded(),
		},
		"xiageba": map[string]any{
			"enable": false,
			"server": source.DefaultXiagebaServer,
		},
	}
}

// defaultPanSouEmbedded 是内置 pansou 的默认档位，与 pansoubridge 的内置默认
// 一致（docs/pansou-embed-spike.md §6）：NAS 上一次搜索不该把家里上行打满。
// 这些键必须出现在 defaultSources() 里，UI 的「设置 → 搜索源」才有东西可渲染；
// 老配置缺这些键时由 server 侧 buildPansouOptions 兜同样的默认值，不报错。
//
// plugins 默认空数组 = 全部可启用插件（内置 73 个）。这既是"别替用户做裁剪"，
// 也让老配置（从来没有这个键）升级后自动拿到新增的源；async_response_timeout_seconds
// 是 8 秒：73 个插件共用 8 路出口，上游独立部署默认的 4 秒窗口收不齐。
func defaultPanSouEmbedded() map[string]any {
	return map[string]any{
		"plugins":                        []any{},
		"channels":                       []any{},
		"proxy_url":                      "",
		"cache_max_size_mb":              64,
		"outbound_concurrency":           8,
		"background_workers":             8,
		"background_tasks":               32,
		"batch_timeout_seconds":          20,
		"plugin_timeout_seconds":         10,
		"async_response_timeout_seconds": 8,
	}
}

// mergeSources keeps the built-in search source fields when the stored config
// only carries a subset.
func mergeSources(base map[string]any, value any) map[string]any {
	extra, ok := value.(map[string]any)
	if !ok {
		return base
	}
	for name, raw := range extra {
		patch, patchOK := raw.(map[string]any)
		current, currentOK := base[name].(map[string]any)
		if !patchOK || !currentOK {
			base[name] = raw
			continue
		}
		base[name] = mergeNested(current, patch)
	}
	return base
}

// mergeNested merges one level of nested objects as well: source.pansou.embedded
// is an object, and a stored partial section must not wipe the defaults the UI
// renders (or the runtime falls back to).
func mergeNested(base, patch map[string]any) map[string]any {
	merged := make(map[string]any, len(base)+len(patch))
	for key, item := range base {
		merged[key] = item
	}
	for key, item := range patch {
		if nestedPatch, ok := item.(map[string]any); ok {
			if nestedBase, ok := merged[key].(map[string]any); ok {
				merged[key] = mergeNested(nestedBase, nestedPatch)
				continue
			}
		}
		merged[key] = item
	}
	return merged
}

func randomPassword() string {
	buffer := make([]byte, 9)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("qas-%d", time.Now().Unix())
	}
	return base64.RawURLEncoding.EncodeToString(buffer)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (s *Store) Snapshot() Snapshot {
	s.mu.RLock()
	cache := s.cache
	s.mu.RUnlock()
	if cache == nil {
		s.mu.Lock()
		if s.cache == nil {
			s.cache = buildSnapshotCache(s.cfg)
		}
		cache = s.cache
		s.mu.Unlock()
	}
	return cache.materialize()
}

// buildSnapshotCache parses the non-task fields once. cfg must be stable while
// this runs (the caller holds Store.mu for writing when building lazily).
func buildSnapshotCache(cfg *quark.Config) *snapshotCache {
	cache := &snapshotCache{}
	snapshot := Snapshot{
		Cookies:  cfg.Cookies(),
		Magic:    cloneRules(cfg.MagicRegex),
		Plugins:  clonePlugins(cfg.Plugins),
		Username: webuiValue(cfg, "username", "admin"),
		Password: webuiValue(cfg, "password", ""),
		Crontab:  crontabValue(cfg),
		Push:     notify.Decode(cfg.Raw("push_config")),
	}
	snapshot.Sources = sourcesFromConfig(cfg)
	snapshot.Download = localDownloadFromConfig(cfg)
	cache.snapshot = snapshot
	cache.tasksJSON = make([][]byte, 0, len(cfg.Tasks))
	for _, task := range cfg.Tasks {
		raw, err := json.Marshal(task)
		if err != nil {
			raw = []byte("null")
		}
		cache.tasksJSON = append(cache.tasksJSON, raw)
	}
	return cache
}

// materialize returns a Snapshot whose Tasks are independent clones and whose
// other mutable containers are copied so callers cannot poison the cache.
func (c *snapshotCache) materialize() Snapshot {
	snapshot := c.snapshot
	snapshot.Tasks = make([]*quark.Task, len(c.tasksJSON))
	for index, raw := range c.tasksJSON {
		var task quark.Task
		if err := json.Unmarshal(raw, &task); err != nil {
			task = quark.Task{}
		}
		snapshot.Tasks[index] = &task
	}
	snapshot.Cookies = append([]string(nil), c.snapshot.Cookies...)
	snapshot.Magic = cloneRules(c.snapshot.Magic)
	snapshot.Plugins = clonePlugins(c.snapshot.Plugins)
	snapshot.Sources = cloneSourceOptions(c.snapshot.Sources)
	snapshot.Push = clonePushConfig(c.snapshot.Push)
	return snapshot
}

func sourcesFromConfig(cfg *quark.Config) source.Options {
	var out source.Options
	var sourceCfg struct {
		CloudSaver source.CloudSaverConfig `json:"cloudsaver"`
		PanSou     source.PanSouConfig     `json:"pansou"`
		Xiageba    source.XiagebaConfig    `json:"xiageba"`
	}
	if raw := cfg.Raw("source"); len(raw) > 0 {
		_ = json.Unmarshal(raw, &sourceCfg)
	}
	out.CloudSaver = sourceCfg.CloudSaver
	out.PanSou = sourceCfg.PanSou
	out.Xiageba = sourceCfg.Xiageba
	return out
}

func cloneSourceOptions(in source.Options) source.Options {
	out := in
	out.CloudSaver.Servers = append([]string(nil), in.CloudSaver.Servers...)
	out.PanSou.Servers = append([]string(nil), in.PanSou.Servers...)
	out.PanSou.Embedded.Plugins = append([]string(nil), in.PanSou.Embedded.Plugins...)
	out.PanSou.Embedded.Channels = append([]string(nil), in.PanSou.Embedded.Channels...)
	return out
}

func clonePushConfig(in notify.Config) notify.Config {
	if in == nil {
		return nil
	}
	out := make(notify.Config, len(in))
	for key, value := range in {
		out[key] = cloneConfigValue(value)
	}
	return out
}

func cloneConfigValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = cloneConfigValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = cloneConfigValue(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	case json.RawMessage:
		return append(json.RawMessage(nil), typed...)
	default:
		return value
	}
}

func webuiValue(cfg *quark.Config, key, fallback string) string {
	var webui map[string]string
	if raw := cfg.Raw("webui"); len(raw) > 0 {
		_ = json.Unmarshal(raw, &webui)
	}
	if value := webui[key]; value != "" {
		return value
	}
	return fallback
}

func crontabValue(cfg *quark.Config) string {
	var value string
	if raw := cfg.Raw("crontab"); len(raw) > 0 {
		_ = json.Unmarshal(raw, &value)
	}
	return value
}

func cloneTask(task *quark.Task) *quark.Task {
	raw, err := json.Marshal(task)
	if err != nil {
		return &quark.Task{}
	}
	var out quark.Task
	if err := json.Unmarshal(raw, &out); err != nil {
		return &quark.Task{}
	}
	return &out
}

func cloneRules(rules []quark.Rule) []quark.Rule {
	return append([]quark.Rule(nil), rules...)
}

func clonePlugins(in map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(in))
	for key, value := range in {
		out[key] = append(json.RawMessage(nil), value...)
	}
	return out
}

// ConfigView renders the settings payload; secrets stay behind auth.
func (s *Store) ConfigView(version string, apiToken string) map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.cfg
	cookies := cfg.Cookies()
	if cookies == nil {
		cookies = []string{}
	}
	view := map[string]any{
		"cookie":        cookies,
		"crontab":       crontabValue(cfg),
		"next_runs":     configNextRuns(cfg, time.Now()),
		"version":       version,
		"api_token":     apiToken,
		"plugin_status": plugins.Configured(cfg.Plugins),
		"webui":         map[string]string{"username": webuiValue(cfg, "username", "admin")},
	}
	for key, fallback := range map[string]any{
		"push_config":    map[string]any{},
		"magic_regex":    []any{},
		"source":         defaultSources(),
		"local_download": defaultLocalDownload(),
		"run_logs":       defaultRunLogs(),
		"task_archive":   defaultTaskArchive(),
		"network":        defaultNetwork(),
	} {
		value := fallback
		if raw := cfg.Raw(key); len(raw) > 0 {
			var decoded any
			if err := json.Unmarshal(raw, &decoded); err == nil && decoded != nil {
				value = decoded
			}
		}
		if key == "source" {
			value = mergeSources(defaultSources(), value)
		}
		if key == "local_download" {
			if stored, ok := value.(map[string]any); ok {
				value = mergeLocalDownload(defaultLocalDownload(), stored)
			}
		}
		if key == "run_logs" {
			if stored, ok := value.(map[string]any); ok {
				value = mergeLocalDownload(defaultRunLogs(), stored)
			}
		}
		if key == "task_archive" {
			if stored, ok := value.(map[string]any); ok {
				value = mergeLocalDownload(defaultTaskArchive(), stored)
			}
		}
		if key == "network" {
			if stored, ok := value.(map[string]any); ok {
				value = mergeLocalDownload(defaultNetwork(), stored)
			}
		}
		view[key] = value
	}
	view["plugins"] = visiblePlugins(cfg.Plugins)
	return view
}

// RunLogKeep is how many finished runs are kept on disk.
func (s *Store) RunLogKeep() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	raw := s.cfg.Raw("run_logs")
	if len(raw) == 0 {
		return 20
	}
	var stored struct {
		Keep int `json:"keep"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil || stored.Keep <= 0 {
		return 20
	}
	if stored.Keep > 200 {
		return 200
	}
	return stored.Keep
}

func (s *Store) WebUI() (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return webuiValue(s.cfg, "username", "admin"), webuiValue(s.cfg, "password", "")
}

func (s *Store) Crontab() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return crontabValue(s.cfg)
}

// ListenIPv6 reports whether the operator opted in to dual-stack (IPv6)
// listening. Missing, malformed or non-boolean values stay off; the setting
// is read at process start by cmdServe, so changes apply after a restart.
func (s *Store) ListenIPv6() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	raw := s.cfg.Raw("network")
	if len(raw) == 0 {
		return false
	}
	var network struct {
		ListenIPv6 bool `json:"listen_ipv6"`
	}
	if err := json.Unmarshal(raw, &network); err != nil {
		return false
	}
	return network.ListenIPv6
}

// Cookies returns a copy of the configured cookies without building a full
// Snapshot (and therefore without cloning every task).
func (s *Store) Cookies() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cache != nil {
		return append([]string(nil), s.cache.snapshot.Cookies...)
	}
	return s.cfg.Cookies()
}

// Sources returns the parsed search-source config. The returned slices are
// copies; callers may still treat the whole value as read-only.
func (s *Store) Sources() source.Options {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cache != nil {
		return cloneSourceOptions(s.cache.snapshot.Sources)
	}
	return sourcesFromConfig(s.cfg)
}

// Push returns the parsed and env-overridden notification config. The map is
// copied so a caller cannot mutate the cached snapshot.
func (s *Store) Push() notify.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cache != nil {
		return clonePushConfig(s.cache.snapshot.Push)
	}
	return notify.Decode(s.cfg.Raw("push_config"))
}

// invalidateLocked drops the cached snapshot. Every Store method that mutates
// cfg or its raw fields must call this while holding s.mu for writing.
func (s *Store) invalidateLocked() {
	s.cache = nil
}

func (s *Store) configureBackup(opts backup.Options, logger *log.Logger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backup = opts
	s.logger = logger
}

// saveLocked snapshots the previous meaningful config before the atomic
// replacement and refreshes the redacted external copy after success.
func (s *Store) saveLocked() error {
	if old, err := os.ReadFile(s.path); err == nil && backup.IsMeaningful(old) && s.backup.DataDir != "" {
		opts := s.backup
		opts.ConfigPath = s.path
		if _, snapshotErr := backup.WriteInternal(opts, old); snapshotErr != nil && s.logger != nil {
			s.logger.Printf("保存前备份失败: %v", snapshotErr)
		}
	}
	if err := s.cfg.Save(); err != nil {
		return err
	}
	if s.backup.DataDir == "" {
		return nil
	}
	if current, err := os.ReadFile(s.path); err == nil {
		opts := s.backup
		opts.ConfigPath = s.path
		opts.DownloadRoot = localDownloadFromConfig(s.cfg).Dir
		if _, snapshotErr := backup.WriteExternal(opts, current); snapshotErr != nil && s.logger != nil {
			s.logger.Printf("保存后外置备份失败: %v", snapshotErr)
		}
	}
	return nil
}

// reloadLocked replaces the in-memory config from disk and fills defaults
// introduced by a newer build. Callers hold s.mu.
func (s *Store) reloadLocked() error {
	cfg, err := quark.LoadConfig(s.path)
	if err != nil {
		return err
	}
	if _, err := ensureDefaults(cfg); err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	s.cfg = cfg
	s.invalidateLocked()
	return nil
}

// ReloadFromDisk refreshes all cached config views after an external atomic
// replacement, such as a restored backup.
func (s *Store) ReloadFromDisk() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadLocked()
}

// RestoreConfig serializes a restore against every Store mutation, lets the
// backup package create its rollback snapshot and merged bytes, then installs
// them atomically and refreshes the in-memory config before releasing the lock.
func (s *Store) RestoreConfig(restore func(current []byte) ([]byte, error)) ([]byte, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := os.ReadFile(s.path)
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}
	next, err := restore(current)
	if err != nil {
		return current, nil, err
	}
	if err := atomicfile.Write(s.path, next, 0o600); err != nil {
		return current, nil, err
	}
	if err := s.reloadLocked(); err != nil {
		return current, nil, fmt.Errorf("配置已写入但重新加载失败: %w", err)
	}
	installed, _ := os.ReadFile(s.path)
	s.invalidateLocked()
	return current, installed, nil
}

func (s *Store) Tasks() []*quark.Task {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*quark.Task, 0, len(s.cfg.Tasks))
	for _, task := range s.cfg.Tasks {
		out = append(out, cloneTask(task))
	}
	return out
}

// Update applies an allowlisted partial config and persists it.
func (s *Store) Update(partial map[string]json.RawMessage) error {
	allowed := map[string]bool{
		"cookie": true, "crontab": true, "push_config": true,
		"plugins": true, "magic_regex": true, "source": true,
		"local_download": true,
		"run_logs":       true,
		"task_archive":   true,
		"network":        true,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	for key, raw := range partial {
		if !allowed[key] {
			continue
		}
		if key == "crontab" {
			var crontab string
			if err := json.Unmarshal(raw, &crontab); err != nil {
				return fmt.Errorf("crontab: %w", err)
			}
			if strings.TrimSpace(crontab) != "" && !ValidCrontab(crontab) {
				return fmt.Errorf("crontab 格式无效: %s", crontab)
			}
		}
		if key == "plugins" {
			var incoming map[string]json.RawMessage
			if err := json.Unmarshal(raw, &incoming); err != nil {
				return fmt.Errorf("plugins: %w", err)
			}
			merged := clonePlugins(s.cfg.Plugins)
			for name, section := range incoming {
				merged[name] = section
			}
			if err := s.cfg.SetKey("plugins", merged); err != nil {
				return err
			}
			continue
		}
		if key == "magic_regex" {
			rules, err := quark.ParseRules(raw)
			if err != nil {
				return fmt.Errorf("magic_regex: %w", err)
			}
			known := map[string]bool{}
			for _, rule := range rules {
				known[rule.ID] = true
			}
			for _, task := range s.cfg.Tasks {
				if task.MagicID != "" && !known[task.MagicID] {
					return fmt.Errorf("任务《%s》仍在使用被删除的规则，请先修改该任务", task.TaskName)
				}
			}
			if err := s.cfg.SetKey("magic_regex", rules); err != nil {
				return err
			}
			continue
		}
		if key == "network" {
			var network struct {
				ListenIPv6 *bool `json:"listen_ipv6"`
			}
			if err := json.Unmarshal(raw, &network); err != nil {
				return fmt.Errorf("network: %w", err)
			}
		}
		if key == "local_download" {
			if err := validateLocalDownloadPatch(raw); err != nil {
				return err
			}
		}
		if err := s.cfg.SetKey(key, raw); err != nil {
			return err
		}
	}
	return s.saveLocked()
}

// UpdateDownloadPolicy merges only the five global download policy keys into
// the stored local_download object. Other settings (dir, concurrency,
// min_free_gb) are preserved, and keys absent from the patch are never
// materialised into an old config.
func (s *Store) UpdateDownloadPolicy(raw json.RawMessage) error {
	if err := validateLocalDownloadPatch(raw); err != nil {
		return err
	}
	var incoming map[string]json.RawMessage
	if err := json.Unmarshal(raw, &incoming); err != nil || incoming == nil {
		return fmt.Errorf("local_download 必须是对象")
	}
	if len(incoming) == 0 {
		return fmt.Errorf("至少提供一个下载策略字段")
	}
	allowed := map[string]bool{
		"rate_limit_mibps": true, "download_window": true, "retries": true,
		"retry_interval_seconds": true, "same_name": true,
	}
	for key := range incoming {
		if !allowed[key] {
			return fmt.Errorf("不支持的下载策略字段：%s", key)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := map[string]json.RawMessage{}
	if existing := s.cfg.Raw("local_download"); len(existing) > 0 {
		if err := json.Unmarshal(existing, &stored); err != nil || stored == nil {
			return fmt.Errorf("local_download 必须是对象")
		}
	}
	for key, value := range incoming {
		stored[key] = value
	}
	s.invalidateLocked()
	if err := s.cfg.SetKey("local_download", stored); err != nil {
		return err
	}
	return s.saveLocked()
}

func (s *Store) MutateTasks(fn func([]*quark.Task) ([]*quark.Task, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	tasks := make([]*quark.Task, 0, len(s.cfg.Tasks))
	for _, task := range s.cfg.Tasks {
		tasks = append(tasks, cloneTask(task))
	}
	next, err := fn(tasks)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, task := range next {
		if task.ID == "" {
			continue
		}
		if !validWatchTaskID(task.ID) {
			return fmt.Errorf("任务《%s》的 id 不是 32 位小写十六进制", task.TaskName)
		}
		if used[task.ID] {
			return fmt.Errorf("任务 id 重复：%s", task.ID)
		}
		used[task.ID] = true
	}
	for _, task := range next {
		if task.Watch == nil || task.ID != "" {
			continue
		}
		for {
			random := make([]byte, 16)
			if _, err := rand.Read(random); err != nil {
				return fmt.Errorf("生成追更任务 id: %w", err)
			}
			candidate := fmt.Sprintf("%x", random)
			if !used[candidate] {
				task.ID = candidate
				used[candidate] = true
				break
			}
		}
	}
	if err := s.cfg.ReplaceTasks(next); err != nil {
		return err
	}
	return s.saveLocked()
}

// ApplyRunResults persists bans, merged plugin defaults and one-shot
// completions after a real run.
func (s *Store) ApplyRunResults(bans map[int]string, additions map[int]json.RawMessage, completed map[int]bool) error {
	if len(bans) == 0 && len(additions) == 0 && len(completed) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	for index, ban := range bans {
		if index >= 0 && index < len(s.cfg.Tasks) {
			s.cfg.Tasks[index].ShareURLBan = ban
		}
	}
	for index, addition := range additions {
		if index >= 0 && index < len(s.cfg.Tasks) {
			s.cfg.Tasks[index].Addition = addition
		}
	}
	doneAt := time.Now().Format(time.RFC3339)
	for index, done := range completed {
		if !done || index < 0 || index >= len(s.cfg.Tasks) {
			continue
		}
		task := s.cfg.Tasks[index]
		if task.IsOnce() && task.OnceDoneAt == "" {
			task.OnceDoneAt = doneAt
			if autoArchiveOnce(s.cfg) {
				task.ArchivedAt = doneAt
			}
		}
	}
	return s.saveLocked()
}

// MarkOnceDone completes a one-shot task after its download finished. The
// task is looked up by name because the config may have been edited since the
// run started; unknown or already-finished tasks are ignored.
func (s *Store) MarkOnceDone(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	for _, task := range s.cfg.Tasks {
		if task.TaskName != name {
			continue
		}
		if !task.IsOnce() || task.OnceDoneAt != "" {
			return nil
		}
		task.OnceDoneAt = time.Now().Format(time.RFC3339)
		if autoArchiveOnce(s.cfg) {
			task.ArchivedAt = task.OnceDoneAt
		}
		return s.saveLocked()
	}
	return nil
}

func (s *Store) MarkOnceDoneID(id string) error {
	if id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	for _, task := range s.cfg.Tasks {
		if task.ID != id {
			continue
		}
		if !task.IsOnce() || task.OnceDoneAt != "" {
			return nil
		}
		task.OnceDoneAt = time.Now().Format(time.RFC3339)
		if autoArchiveOnce(s.cfg) {
			task.ArchivedAt = task.OnceDoneAt
		}
		return s.saveLocked()
	}
	return nil
}

// RenameMagic changes only the display name of a rule. Tasks reference the
// stable id, so nothing else has to be rewritten.
func (s *Store) RenameMagic(id, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("规则名称不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	rules := append([]quark.Rule(nil), s.cfg.MagicRegex...)
	found := false
	for index, rule := range rules {
		if rule.ID != id {
			continue
		}
		found = true
		rules[index].Name = name
	}
	if !found {
		return fmt.Errorf("规则不存在: %s", id)
	}
	for _, rule := range rules {
		if rule.Name == name && rule.ID != id {
			return fmt.Errorf("已存在同名规则: %s", name)
		}
	}
	if err := s.cfg.SetKey("magic_regex", rules); err != nil {
		return err
	}
	return s.saveLocked()
}

// UpdateSourceToken persists a refreshed CloudSaver token.
func (s *Store) UpdateSourceToken(token string) error {
	if token == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	var sourceCfg map[string]any
	if raw := s.cfg.Raw("source"); len(raw) > 0 {
		_ = json.Unmarshal(raw, &sourceCfg)
	}
	if sourceCfg == nil {
		sourceCfg = defaultSources()
	}
	cloudsaver, _ := sourceCfg["cloudsaver"].(map[string]any)
	if cloudsaver == nil {
		cloudsaver = map[string]any{}
		sourceCfg["cloudsaver"] = cloudsaver
	}
	cloudsaver["token"] = token
	if err := s.cfg.SetKey("source", sourceCfg); err != nil {
		return err
	}
	return s.saveLocked()
}
