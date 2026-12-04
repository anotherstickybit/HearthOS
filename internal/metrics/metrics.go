package metrics

import (
	"context"
	"time"
)

type Provider interface {
	Collect(ctx context.Context) (Snapshot, error)
}

type ProviderFunc func(ctx context.Context) (Snapshot, error)

func (fn ProviderFunc) Collect(ctx context.Context) (Snapshot, error) {
	return fn(ctx)
}

type Snapshot struct {
	CollectedAt  time.Time         `json:"collected_at"`
	CPU          CPUStat           `json:"cpu"`
	Memory       MemoryStat        `json:"memory"`
	Disks        []DiskStat        `json:"disks"`
	Network      NetworkStat       `json:"network"`
	Temperatures []TemperatureStat `json:"temperatures"`
	System       SystemStat        `json:"system"`
	Degraded     bool              `json:"degraded"`
	Degradations []Degradation     `json:"degradations"`
}

type CPUStat struct {
	Available    bool    `json:"available"`
	UsagePercent float64 `json:"usage_percent"`
	LogicalCores int     `json:"logical_cores"`
}

type MemoryStat struct {
	Available    bool    `json:"available"`
	TotalBytes   uint64  `json:"total_bytes"`
	UsedBytes    uint64  `json:"used_bytes"`
	FreeBytes    uint64  `json:"free_bytes"`
	UsagePercent float64 `json:"usage_percent"`
}

type DiskStat struct {
	Path         string  `json:"path"`
	Available    bool    `json:"available"`
	TotalBytes   uint64  `json:"total_bytes"`
	UsedBytes    uint64  `json:"used_bytes"`
	FreeBytes    uint64  `json:"free_bytes"`
	UsagePercent float64 `json:"usage_percent"`
	Error        string  `json:"error,omitempty"`
}

type NetworkStat struct {
	Available              bool    `json:"available"`
	ReceiveBytesPerSecond  float64 `json:"receive_bytes_per_second"`
	TransmitBytesPerSecond float64 `json:"transmit_bytes_per_second"`
	TotalReceivedBytes     uint64  `json:"total_received_bytes"`
	TotalTransmittedBytes  uint64  `json:"total_transmitted_bytes"`
}

type TemperatureStat struct {
	Sensor  string  `json:"sensor"`
	Celsius float64 `json:"celsius"`
}

type SystemStat struct {
	Hostname        string `json:"hostname,omitempty"`
	UptimeSeconds   uint64 `json:"uptime_seconds"`
	OS              string `json:"os,omitempty"`
	Platform        string `json:"platform,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	Architecture    string `json:"architecture,omitempty"`
}

type Degradation struct {
	Component string `json:"component"`
	Message   string `json:"message"`
}
