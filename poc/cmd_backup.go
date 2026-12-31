package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"qas-poc/backup"
	"qas-poc/quark"
	qasserver "qas-poc/server"
)

func cmdBackup(args []string) {
	if err := runBackup(args); err != nil {
		fatalf("%v", err)
	}
}

func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	config := fs.String("config", "", "配置文件路径（默认 CONFIG_PATH 或 ./config/quark_config.json）")
	data := fs.String("data", "", "运行数据目录（默认 TRIM_PKGVAR 或配置文件所在目录）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	configPath := mustConfigPath(*config)
	cfg, err := quark.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("读取配置: %w", err)
	}
	dataDir := strings.TrimSpace(*data)
	if dataDir == "" {
		dataDir = strings.TrimSpace(os.Getenv("TRIM_PKGVAR"))
	}
	if dataDir == "" {
		dataDir = filepath.Dir(configPath)
	}
	downloadRoot := ""
	if raw := cfg.Raw("local_download"); len(raw) > 0 {
		var settings struct {
			Dir string `json:"dir"`
		}
		if json.Unmarshal(raw, &settings) == nil {
			downloadRoot = strings.TrimSpace(settings.Dir)
		}
	}
	result, err := backup.Run(backup.Options{
		ConfigPath:        configPath,
		DataDir:           dataDir,
		DownloadRoot:      downloadRoot,
		DownloadRootCheck: qasserver.ValidateExternalBackupRoot,
	})
	for _, path := range result.Written {
		fmt.Printf("已写入快照: %s\n", path)
	}
	for _, reason := range result.Skipped {
		fmt.Printf("已跳过: %s\n", reason)
	}
	if err != nil {
		return fmt.Errorf("备份失败: %w", err)
	}
	return nil
}
