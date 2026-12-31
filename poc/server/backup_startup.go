package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"qas-poc/atomicfile"
	"qas-poc/backup"
	"qas-poc/quark"
)

// ValidateExternalBackupRoot keeps external backups under download roots that
// are actually writable storage. A path under an fnOS /volN space that is not
// currently mounted would otherwise be created on the system disk. Paths
// outside /volN are left to the existing checks so tests and other platforms
// keep working.
func ValidateExternalBackupRoot(root string) error {
	if storageSpaceOf(root) == "" {
		return nil
	}
	if message := localRootValidator(root); message != "" {
		return fmt.Errorf("%s", message)
	}
	if message := checkStorageMounted(root); message != "" {
		return fmt.Errorf("%s", message)
	}
	return nil
}

func legacyInternalBackupDirs(dataDir string) []string {
	clean := filepath.Clean(dataDir)
	if filepath.Base(clean) != "qas-console" || filepath.Base(filepath.Dir(clean)) != "@appdata" {
		return nil
	}
	oldRoot := filepath.Join(filepath.Dir(clean), "qas")
	return []string{backup.InternalDir(oldRoot)}
}

func maybeAutoRestore(configPath, dataDir string, logger *log.Logger) (*backup.Snapshot, error) {
	current, err := os.ReadFile(configPath)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("读取启动配置: %w", err)
	}
	if !backup.IsPristine(current) {
		return nil, nil
	}
	opts := backup.Options{ConfigPath: configPath, DataDir: dataDir}
	restored, snapshot, ok, err := backup.AutoRestore(opts, current, legacyInternalBackupDirs(dataDir))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	if err := atomicfile.Write(configPath, restored, 0o600); err != nil {
		return nil, fmt.Errorf("写入自动接回配置: %w", err)
	}
	tasks := 0
	if cfg, loadErr := quark.LoadConfig(configPath); loadErr == nil {
		tasks = len(cfg.Tasks)
	}
	if logger != nil {
		logger.Printf("已从备份自动恢复：%s（任务 %d 个；WebUI 账号保持本次安装配置）", snapshot.Name, tasks)
	}
	return &snapshot, nil
}

func (s *Store) snapshotStartup() {
	s.mu.RLock()
	opts := s.backup
	logger := s.logger
	s.mu.RUnlock()
	if opts.DataDir == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil || !backup.IsMeaningful(raw) {
		return
	}
	opts.ConfigPath = s.path
	if _, err := backup.WriteInternal(opts, raw); err != nil && logger != nil {
		logger.Printf("启动配置备份失败: %v", err)
	}
}
