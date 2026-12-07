package torrent

import (
	"context"
	"errors"
	"io"
	"time"
)

var ErrAuthentication = errors.New("qbittorrent authentication failed")

type Torrent struct {
	Hash          string    `json:"hash"`
	Name          string    `json:"name"`
	State         string    `json:"state"`
	Category      string    `json:"category"`
	SavePath      string    `json:"save_path"`
	ContentPath   string    `json:"content_path"`
	TotalSize     int64     `json:"total_size"`
	Downloaded    int64     `json:"downloaded"`
	AmountLeft    int64     `json:"amount_left"`
	Progress      float64   `json:"progress"`
	DownloadSpeed int64     `json:"download_speed"`
	UploadSpeed   int64     `json:"upload_speed"`
	ETA           int64     `json:"eta"`
	AddedAt       time.Time `json:"added_at"`
	CompletedAt   time.Time `json:"completed_at,omitempty"`
}

type TransferInfo struct {
	DownloadSpeed     int64 `json:"download_speed"`
	UploadSpeed       int64 `json:"upload_speed"`
	DownloadRateLimit int64 `json:"download_rate_limit"`
	UploadRateLimit   int64 `json:"upload_rate_limit"`
}

type AddOptions struct {
	Category string
	SavePath string
}

type Client interface {
	List(ctx context.Context) ([]Torrent, error)
	AddMagnet(ctx context.Context, magnet string, options AddOptions) error
	AddFile(ctx context.Context, name string, contents io.Reader, options AddOptions) error
	Remove(ctx context.Context, hash string, deleteData bool) error
	Pause(ctx context.Context, hash string) error
	Resume(ctx context.Context, hash string) error
	TransferInfo(ctx context.Context) (TransferInfo, error)
	SetSpeedLimits(ctx context.Context, download, upload int64) error
}

func (item Torrent) Complete() bool {
	return item.Progress >= 1 && item.ContentPath != ""
}
