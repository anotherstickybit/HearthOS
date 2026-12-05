package docker

import (
	"context"
	"io"
	"time"
)

const ManagedLabel = "com.hearthos.app"

type Container struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Slug      string          `json:"slug"`
	Project   string          `json:"project,omitempty"`
	State     string          `json:"state"`
	Status    string          `json:"status"`
	Health    string          `json:"health"`
	Image     string          `json:"image"`
	ImageID   string          `json:"image_id"`
	Version   string          `json:"version"`
	Ports     []Port          `json:"ports"`
	Managed   bool            `json:"managed"`
	CreatedAt time.Time       `json:"created_at"`
	Resources ResourceSummary `json:"resources"`
}

type Port struct {
	Private  uint16 `json:"private"`
	Public   uint16 `json:"public"`
	Protocol string `json:"protocol"`
	IP       string `json:"ip,omitempty"`
}

type ResourceSummary struct {
	Available        bool    `json:"available"`
	CPUAvailable     bool    `json:"cpu_available"`
	CPUPercent       float64 `json:"cpu_percent"`
	MemoryBytes      uint64  `json:"memory_bytes"`
	MemoryLimitBytes uint64  `json:"memory_limit_bytes"`
}

type LogOptions struct {
	Tail   int
	Follow bool
}

type Client interface {
	List(ctx context.Context) ([]Container, error)
	Inspect(ctx context.Context, id string) (Container, error)
	Start(ctx context.Context, id string) error
	Stop(ctx context.Context, id string) error
	Restart(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) error
	Logs(ctx context.Context, id string, options LogOptions) (io.ReadCloser, error)
	ImagePlatformAvailable(ctx context.Context, image, architecture string) (bool, error)
}
