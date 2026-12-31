// Package backup creates, validates, redacts, and restores QAS config snapshots.
package backup

import "time"

const (
	// Keep is the number of snapshots retained in each backup directory.
	Keep = 5
	// MaxConfigSize limits config backups and imports accepted by the service.
	MaxConfigSize = 8 << 20
	// MaxImportSize is the smaller limit applied to browser imports.
	MaxImportSize = 2 << 20

	SourceInternal = "internal"
	SourceExternal = "external"
	SourceImport   = "import"
)

// Options identifies the live config, internal backup location, and optional
// external backup root.
type Options struct {
	ConfigPath   string
	DataDir      string
	DownloadRoot string
	// DownloadRootCheck refuses an external backup root before any directory
	// is created below it. It protects against writing onto the system disk
	// when an fnOS storage space is not mounted.
	DownloadRootCheck func(string) error
}

// Snapshot describes one backup file without exposing its contents.
type Snapshot struct {
	Source    string    `json:"source"`
	Name      string    `json:"name"`
	Path      string    `json:"path,omitempty"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
	Redacted  bool      `json:"redacted"`
	Valid     bool      `json:"valid"`
	Reason    string    `json:"reason,omitempty"`
}

// Result reports files written or skipped by an immediate backup.
type Result struct {
	Snapshots []Snapshot `json:"snapshots"`
	Written   []string   `json:"written,omitempty"`
	Skipped   []string   `json:"skipped,omitempty"`
}

// InternalDir is the rolling full-snapshot directory.
func InternalDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return joinPath(dataDir, "backup")
}

// ExternalDir is the redacted snapshot directory under a configured download
// root. The caller decides whether DownloadRoot exists before using it.
func ExternalDir(downloadRoot string) string {
	if downloadRoot == "" {
		return ""
	}
	return joinPath(downloadRoot, ".qas", "backup")
}
