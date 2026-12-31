// Package analyze provides strictly read-only, mount-safe, APFS/sparse-aware
// disk usage analysis with developer/macOS insight hotspots and cleanup
// registry cross-referencing.
package analyze

import (
	"time"

	"github.com/lidessen/ddup/internal/registry"
)

// ScanStatus describes completeness of a scanned path.
const (
	StatusComplete    = "complete"
	StatusPartial     = "partial"
	StatusUnavailable = "unavailable"
)

// VolumeInfo summarizes filesystem capacity for the analyzed volume.
type VolumeInfo struct {
	MountPoint  string  `json:"mount_point"`
	TotalBytes  uint64  `json:"total_bytes"`
	UsedBytes   uint64  `json:"used_bytes"`
	FreeBytes   uint64  `json:"free_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

// Entry represents one directory or file item in an analysis report.
type Entry struct {
	Name           string    `json:"name"`
	Path           string    `json:"path"`
	Size           int64     `json:"size"`
	Files          int64     `json:"files"`
	IsDir          bool      `json:"is_dir"`
	Status         string    `json:"scan_status"`
	Insight        bool      `json:"insight,omitempty"`
	Cleanable      bool      `json:"cleanable,omitempty"`
	ArtifactKind   string    `json:"artifact_kind,omitempty"`
	MatchedEntries []string  `json:"matched_entries,omitempty"`
	Hint           string    `json:"hint,omitempty"`
	ModTime        time.Time `json:"mod_time,omitzero"`
	Error          string    `json:"error,omitempty"`
}

// LargeFile represents one notable large file discovered during a scan.
type LargeFile struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time,omitzero"`
}

// Report is the typed result of analyzing either a single path or the overview.
type Report struct {
	Path       string      `json:"path"`
	Overview   bool        `json:"overview"`
	ScanStatus string      `json:"scan_status"`
	Volume     *VolumeInfo `json:"volume,omitempty"`
	TotalBytes int64       `json:"total_bytes"`
	TotalFiles int64       `json:"total_files"`
	DurationMS int64       `json:"duration_ms"`
	Entries    []Entry     `json:"entries"`
	Insights   []Entry     `json:"insights,omitempty"`
	LargeFiles []LargeFile `json:"large_files,omitempty"`
}

// Options configures a disk usage analysis run.
type Options struct {
	HomeDir         string
	TopN            int
	LargeFileLimit  int
	MinBytes        int64
	Timeout         time.Duration
	MaxWorkers      int
	RegistryEntries []registry.Entry
	// CommandRunner overrides the runner used for optional read-only helper
	// probes (such as `docker system df`). Nil uses os/exec directly.
	CommandRunner CommandRunner
}
