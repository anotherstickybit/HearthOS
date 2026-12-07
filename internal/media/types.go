package media

import (
	"time"

	"hearthos/internal/settings"
	"hearthos/internal/torrent"
)

type ImportState string

const (
	ImportPending    ImportState = "pending"
	Importing        ImportState = "importing"
	ImportImported   ImportState = "imported"
	ImportScanFailed ImportState = "scan_failed"
	ImportFailed     ImportState = "failed"
)

type ImportRecord struct {
	Hash            string      `json:"hash"`
	Name            string      `json:"name"`
	Category        string      `json:"category"`
	Kind            string      `json:"kind"`
	SourcePath      string      `json:"source_path"`
	DestinationPath string      `json:"destination_path"`
	MediaRoot       string      `json:"media_root"`
	Fingerprint     string      `json:"fingerprint"`
	Size            int64       `json:"size"`
	State           ImportState `json:"state"`
	Error           string      `json:"error,omitempty"`
	LibraryKey      string      `json:"library_key,omitempty"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
	ImportedAt      time.Time   `json:"imported_at,omitempty"`
	ScannedAt       time.Time   `json:"scanned_at,omitempty"`
}

type DownloadsSnapshot struct {
	Downloads []torrent.Torrent     `json:"downloads"`
	Transfer  torrent.TransferInfo  `json:"transfer"`
	Imports   []ImportRecord        `json:"imports"`
	Media     settings.MediaMapping `json:"media"`
}

type MediaStorage struct {
	Root      string  `json:"root"`
	Total     uint64  `json:"total_bytes"`
	Free      uint64  `json:"free_bytes"`
	Used      uint64  `json:"used_bytes"`
	Percent   float64 `json:"usage_percent"`
	Available bool    `json:"available"`
	Error     string  `json:"error,omitempty"`
}

type MediaSummary struct {
	Storage []MediaStorage `json:"storage"`
	Recent  []ImportRecord `json:"recent"`
}
