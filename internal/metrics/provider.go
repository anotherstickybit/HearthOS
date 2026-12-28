package metrics

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	gopsutilnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/sensors"
)

// mountedDiskRoot is the directory where externally mounted disks (USB drives,
// secondary volumes) are expected; their mounts are discovered automatically
// and reported alongside the configured disk paths.
const mountedDiskRoot = "/mnt"

type systemCalls struct {
	cpuPercent   func(context.Context, time.Duration, bool) ([]float64, error)
	cpuCounts    func(context.Context, bool) (int, error)
	memory       func(context.Context) (*mem.VirtualMemoryStat, error)
	diskUsage    func(context.Context, string) (*disk.UsageStat, error)
	partitions   func(context.Context, bool) ([]disk.PartitionStat, error)
	network      func(context.Context, bool) ([]gopsutilnet.IOCountersStat, error)
	temperatures func(context.Context) ([]sensors.TemperatureStat, error)
	hostInfo     func(context.Context) (*host.InfoStat, error)
	now          func() time.Time
}

type networkSample struct {
	collectedAt time.Time
	received    uint64
	transmitted uint64
}

type SystemProvider struct {
	diskPaths []string
	calls     systemCalls

	networkMu       sync.Mutex
	previousNetwork *networkSample
}

func NewSystemProvider(diskPaths []string) *SystemProvider {
	if len(diskPaths) == 0 {
		diskPaths = []string{"/"}
	}
	return &SystemProvider{
		diskPaths: slices.Compact(slices.Clone(diskPaths)),
		calls: systemCalls{
			cpuPercent:   cpu.PercentWithContext,
			cpuCounts:    cpu.CountsWithContext,
			memory:       mem.VirtualMemoryWithContext,
			diskUsage:    disk.UsageWithContext,
			partitions:   disk.PartitionsWithContext,
			network:      gopsutilnet.IOCountersWithContext,
			temperatures: sensors.TemperaturesWithContext,
			hostInfo:     host.InfoWithContext,
			now:          time.Now,
		},
	}
}

func (provider *SystemProvider) Collect(ctx context.Context) (Snapshot, error) {
	now := provider.calls.now()
	snapshot := Snapshot{
		CollectedAt: now,
		System: SystemStat{
			OS:           runtime.GOOS,
			Architecture: runtime.GOARCH,
		},
		Disks:        make([]DiskStat, 0, len(provider.diskPaths)),
		Temperatures: []TemperatureStat{},
		Degradations: []Degradation{},
	}

	percentages, err := provider.calls.cpuPercent(ctx, 0, false)
	if err != nil || len(percentages) == 0 {
		provider.degrade(&snapshot, "cpu", "CPU usage is unavailable", err)
	} else {
		snapshot.CPU.Available = true
		snapshot.CPU.UsagePercent = normalizePercent(percentages[0])
	}
	cores, err := provider.calls.cpuCounts(ctx, true)
	if err != nil {
		provider.degrade(&snapshot, "cpu", "CPU core count is unavailable", err)
	} else {
		snapshot.CPU.LogicalCores = cores
	}

	memory, err := provider.calls.memory(ctx)
	if err != nil {
		provider.degrade(&snapshot, "memory", "Memory usage is unavailable", err)
	} else {
		snapshot.Memory = MemoryStat{
			Available:    true,
			TotalBytes:   memory.Total,
			UsedBytes:    memory.Used,
			FreeBytes:    memory.Available,
			UsagePercent: normalizePercent(memory.UsedPercent),
		}
	}

	for _, path := range provider.diskPaths {
		usage, err := provider.calls.diskUsage(ctx, path)
		if err != nil {
			snapshot.Disks = append(snapshot.Disks, DiskStat{Path: path, Error: err.Error()})
			provider.degrade(&snapshot, "disk", fmt.Sprintf("Disk %s is unavailable", path), err)
			continue
		}
		snapshot.Disks = append(snapshot.Disks, DiskStat{
			Path:         path,
			Available:    true,
			TotalBytes:   usage.Total,
			UsedBytes:    usage.Used,
			FreeBytes:    usage.Free,
			UsagePercent: normalizePercent(usage.UsedPercent),
		})
	}

	provider.collectMountedDisks(ctx, &snapshot)

	counters, err := provider.calls.network(ctx, false)
	if err != nil || len(counters) == 0 {
		provider.degrade(&snapshot, "network", "Network counters are unavailable", err)
	} else {
		snapshot.Network = provider.networkSnapshot(now, counters[0])
	}

	temperatures, err := provider.calls.temperatures(ctx)
	if err != nil {
		provider.degrade(&snapshot, "temperature", "Temperature sensors are unavailable", err)
	} else {
		for _, temperature := range temperatures {
			if !validTemperature(temperature.Temperature) {
				continue
			}
			snapshot.Temperatures = append(snapshot.Temperatures, TemperatureStat{
				Sensor:  temperature.SensorKey,
				Celsius: temperature.Temperature,
			})
		}
		if len(snapshot.Temperatures) == 0 {
			snapshot.Degradations = append(snapshot.Degradations, Degradation{
				Component: "temperature",
				Message:   "Temperature sensors are unavailable",
			})
		}
	}

	info, err := provider.calls.hostInfo(ctx)
	if err != nil {
		provider.degrade(&snapshot, "system", "Host information is unavailable", err)
	} else {
		snapshot.System.Hostname = info.Hostname
		snapshot.System.UptimeSeconds = info.Uptime
		snapshot.System.Platform = info.Platform
		snapshot.System.PlatformVersion = info.PlatformVersion
	}

	snapshot.Degraded = len(snapshot.Degradations) > 0
	return snapshot, nil
}

// collectMountedDisks discovers real disks mounted under mountedDiskRoot and
// appends their usage to the snapshot, skipping mounts already covered by the
// configured disk paths.
func (provider *SystemProvider) collectMountedDisks(ctx context.Context, snapshot *Snapshot) {
	partitions, err := provider.calls.partitions(ctx, false)
	if err != nil {
		provider.degrade(snapshot, "disk", "Mounted disks are unavailable", err)
		return
	}
	collected := make(map[string]bool, len(snapshot.Disks))
	for _, existing := range snapshot.Disks {
		collected[existing.Path] = true
	}
	mounts := make([]string, 0, len(partitions))
	for _, partition := range partitions {
		mount := partition.Mountpoint
		if !isMountedDiskPath(mount) || collected[mount] {
			continue
		}
		collected[mount] = true
		mounts = append(mounts, mount)
	}
	slices.Sort(mounts)
	for _, mount := range mounts {
		usage, err := provider.calls.diskUsage(ctx, mount)
		if err != nil {
			snapshot.Disks = append(snapshot.Disks, DiskStat{Path: mount, Error: err.Error()})
			provider.degrade(snapshot, "disk", fmt.Sprintf("Disk %s is unavailable", mount), err)
			continue
		}
		snapshot.Disks = append(snapshot.Disks, DiskStat{
			Path:         mount,
			Available:    true,
			TotalBytes:   usage.Total,
			UsedBytes:    usage.Used,
			FreeBytes:    usage.Free,
			UsagePercent: normalizePercent(usage.UsedPercent),
		})
	}
}

func isMountedDiskPath(mountpoint string) bool {
	return mountpoint == mountedDiskRoot || strings.HasPrefix(mountpoint, mountedDiskRoot+"/")
}

func (provider *SystemProvider) networkSnapshot(now time.Time, counters gopsutilnet.IOCountersStat) NetworkStat {
	snapshot := NetworkStat{
		Available:             true,
		TotalReceivedBytes:    counters.BytesRecv,
		TotalTransmittedBytes: counters.BytesSent,
	}

	provider.networkMu.Lock()
	defer provider.networkMu.Unlock()
	if provider.previousNetwork != nil {
		elapsed := now.Sub(provider.previousNetwork.collectedAt).Seconds()
		if elapsed > 0 {
			snapshot.ReceiveBytesPerSecond = counterRate(provider.previousNetwork.received, counters.BytesRecv, elapsed)
			snapshot.TransmitBytesPerSecond = counterRate(provider.previousNetwork.transmitted, counters.BytesSent, elapsed)
		}
	}
	provider.previousNetwork = &networkSample{collectedAt: now, received: counters.BytesRecv, transmitted: counters.BytesSent}
	return snapshot
}

func (provider *SystemProvider) degrade(snapshot *Snapshot, component, message string, err error) {
	if err != nil {
		message += ": " + err.Error()
	}
	snapshot.Degradations = append(snapshot.Degradations, Degradation{Component: component, Message: message})
}

func counterRate(previous, current uint64, elapsed float64) float64 {
	if current < previous || elapsed <= 0 {
		return 0
	}
	return float64(current-previous) / elapsed
}

func validTemperature(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 150
}

func normalizePercent(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0
	}
	return min(value, 100)
}
