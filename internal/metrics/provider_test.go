package metrics

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	gopsutilnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/sensors"
)

func TestSystemProviderCollectsMetricsAndNetworkThroughput(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	counters := gopsutilnet.IOCountersStat{BytesRecv: 1000, BytesSent: 2000}
	provider := NewSystemProvider([]string{"/"})
	provider.calls.cpuPercent = func(context.Context, time.Duration, bool) ([]float64, error) {
		return []float64{12.5}, nil
	}
	provider.calls.cpuCounts = func(context.Context, bool) (int, error) { return 8, nil }
	provider.calls.memory = func(context.Context) (*mem.VirtualMemoryStat, error) {
		return &mem.VirtualMemoryStat{Total: 1000, Used: 250, Available: 750, UsedPercent: 25}, nil
	}
	provider.calls.diskUsage = func(context.Context, string) (*disk.UsageStat, error) {
		return &disk.UsageStat{Total: 2000, Used: 500, Free: 1500, UsedPercent: 25}, nil
	}
	provider.calls.partitions = func(context.Context, bool) ([]disk.PartitionStat, error) {
		return nil, nil
	}
	provider.calls.network = func(context.Context, bool) ([]gopsutilnet.IOCountersStat, error) {
		return []gopsutilnet.IOCountersStat{counters}, nil
	}
	provider.calls.temperatures = func(context.Context) ([]sensors.TemperatureStat, error) {
		return []sensors.TemperatureStat{{SensorKey: "cpu", Temperature: 42.5}}, nil
	}
	provider.calls.hostInfo = func(context.Context) (*host.InfoStat, error) {
		return &host.InfoStat{Hostname: "server", Uptime: 90000, Platform: "testos", PlatformVersion: "1.0"}, nil
	}
	provider.calls.now = func() time.Time { return now }

	first, err := provider.Collect(context.Background())
	if err != nil {
		t.Fatalf("collect first snapshot: %v", err)
	}
	if first.Degraded || !first.CPU.Available || !first.Memory.Available || !first.Network.Available {
		t.Fatalf("unexpected first snapshot: %+v", first)
	}
	if first.Network.ReceiveBytesPerSecond != 0 || first.Network.TransmitBytesPerSecond != 0 {
		t.Fatalf("first network rates = %f/%f, want zero", first.Network.ReceiveBytesPerSecond, first.Network.TransmitBytesPerSecond)
	}

	now = now.Add(2 * time.Second)
	counters = gopsutilnet.IOCountersStat{BytesRecv: 4000, BytesSent: 6000}
	second, err := provider.Collect(context.Background())
	if err != nil {
		t.Fatalf("collect second snapshot: %v", err)
	}
	if second.Network.ReceiveBytesPerSecond != 1500 {
		t.Errorf("receive rate = %f, want 1500", second.Network.ReceiveBytesPerSecond)
	}
	if second.Network.TransmitBytesPerSecond != 2000 {
		t.Errorf("transmit rate = %f, want 2000", second.Network.TransmitBytesPerSecond)
	}
	if second.CPU.UsagePercent != 12.5 || second.CPU.LogicalCores != 8 {
		t.Errorf("CPU metrics = %+v", second.CPU)
	}
	if len(second.Disks) != 1 || second.Disks[0].FreeBytes != 1500 {
		t.Errorf("disk metrics = %+v", second.Disks)
	}
	if len(second.Temperatures) != 1 || second.Temperatures[0].Celsius != 42.5 {
		t.Errorf("temperatures = %+v", second.Temperatures)
	}
	if second.System.UptimeSeconds != 90000 || second.System.Platform != "testos" {
		t.Errorf("system = %+v", second.System)
	}
}

func TestSystemProviderReturnsPartialSnapshotOnFailures(t *testing.T) {
	provider := NewSystemProvider([]string{"/", "/missing"})
	provider.calls.cpuPercent = func(context.Context, time.Duration, bool) ([]float64, error) {
		return nil, errors.New("cpu denied")
	}
	provider.calls.cpuCounts = func(context.Context, bool) (int, error) { return 0, errors.New("cores denied") }
	provider.calls.memory = func(context.Context) (*mem.VirtualMemoryStat, error) {
		return &mem.VirtualMemoryStat{Total: 100, Used: 40, Available: 60, UsedPercent: 40}, nil
	}
	provider.calls.diskUsage = func(_ context.Context, path string) (*disk.UsageStat, error) {
		if path == "/missing" {
			return nil, errors.New("permission denied")
		}
		return &disk.UsageStat{Total: 100, Used: 40, Free: 60, UsedPercent: 40}, nil
	}
	provider.calls.partitions = func(context.Context, bool) ([]disk.PartitionStat, error) {
		return nil, nil
	}
	provider.calls.network = func(context.Context, bool) ([]gopsutilnet.IOCountersStat, error) {
		return nil, errors.New("network denied")
	}
	provider.calls.temperatures = func(context.Context) ([]sensors.TemperatureStat, error) {
		return nil, errors.New("sensors unsupported")
	}
	provider.calls.hostInfo = func(context.Context) (*host.InfoStat, error) {
		return nil, errors.New("host denied")
	}

	snapshot, err := provider.Collect(context.Background())
	if err != nil {
		t.Fatalf("partial collection returned a fatal error: %v", err)
	}
	if !snapshot.Degraded || !snapshot.Memory.Available {
		t.Fatalf("snapshot does not preserve available data: %+v", snapshot)
	}
	if snapshot.CPU.Available || snapshot.Network.Available {
		t.Errorf("failed components marked available: %+v", snapshot)
	}
	if len(snapshot.Disks) != 2 || !snapshot.Disks[0].Available || snapshot.Disks[1].Available {
		t.Errorf("disk failure handling = %+v", snapshot.Disks)
	}
	for _, component := range []string{"cpu", "disk", "network", "temperature", "system"} {
		if !hasDegradation(snapshot, component) {
			t.Errorf("missing %s degradation: %+v", component, snapshot.Degradations)
		}
	}
}

func TestSystemProviderWithoutTemperatureSensorsIsDegraded(t *testing.T) {
	provider := NewSystemProvider(nil)
	provider.calls.temperatures = func(context.Context) ([]sensors.TemperatureStat, error) { return nil, nil }
	provider.calls.partitions = func(context.Context, bool) ([]disk.PartitionStat, error) { return nil, nil }
	snapshot, err := provider.Collect(context.Background())
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if !hasDegradation(snapshot, "temperature") {
		t.Fatalf("degradations = %+v", snapshot.Degradations)
	}
}

func TestSystemProviderCollectsDisksMountedUnderMnt(t *testing.T) {
	provider := newMountedDiskTestProvider(
		[]string{"/", "/mnt/data"},
		func(context.Context, bool) ([]disk.PartitionStat, error) {
			return []disk.PartitionStat{
				{Device: "/dev/sda1", Mountpoint: "/"},
				{Device: "/dev/sdb1", Mountpoint: "/mnt/data"},
				{Device: "/dev/sdc1", Mountpoint: "/mnt/media"},
				{Device: "/dev/sdd1", Mountpoint: "/mnt"},
				{Device: "/dev/sde1", Mountpoint: "/home"},
				{Device: "/dev/sdf1", Mountpoint: "/mntbackup"},
			}, nil
		},
		func(context.Context, string) (*disk.UsageStat, error) {
			return &disk.UsageStat{Total: 1000, Used: 250, Free: 750, UsedPercent: 25}, nil
		},
	)

	snapshot, err := provider.Collect(context.Background())
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if snapshot.Degraded {
		t.Fatalf("unexpected degradation: %+v", snapshot.Degradations)
	}
	// Configured paths keep their order; discovered /mnt mounts are sorted
	// and deduplicated against the configured paths. /home and /mntbackup
	// must not match the /mnt prefix.
	want := []string{"/", "/mnt/data", "/mnt", "/mnt/media"}
	if len(snapshot.Disks) != len(want) {
		t.Fatalf("disks = %+v, want %d entries", snapshot.Disks, len(want))
	}
	for index, path := range want {
		diskStat := snapshot.Disks[index]
		if diskStat.Path != path || !diskStat.Available || diskStat.TotalBytes != 1000 || diskStat.FreeBytes != 750 || diskStat.UsagePercent != 25 {
			t.Errorf("disk %d = %+v, want path %q", index, diskStat, path)
		}
	}
}

func TestSystemProviderHandlesMountedDiskFailures(t *testing.T) {
	t.Run("partition scan fails", func(t *testing.T) {
		provider := newMountedDiskTestProvider(
			[]string{"/"},
			func(context.Context, bool) ([]disk.PartitionStat, error) {
				return nil, errors.New("proc denied")
			},
			func(context.Context, string) (*disk.UsageStat, error) {
				return &disk.UsageStat{Total: 100, Used: 40, Free: 60, UsedPercent: 40}, nil
			},
		)
		snapshot, err := provider.Collect(context.Background())
		if err != nil {
			t.Fatalf("collect returned a fatal error: %v", err)
		}
		if len(snapshot.Disks) != 1 || snapshot.Disks[0].Path != "/" {
			t.Fatalf("disks = %+v, want only the configured path", snapshot.Disks)
		}
		if !hasDegradation(snapshot, "disk") {
			t.Errorf("missing disk degradation: %+v", snapshot.Degradations)
		}
	})

	t.Run("mounted disk usage fails", func(t *testing.T) {
		provider := newMountedDiskTestProvider(
			[]string{"/"},
			func(context.Context, bool) ([]disk.PartitionStat, error) {
				return []disk.PartitionStat{{Device: "/dev/sdc1", Mountpoint: "/mnt/broken"}}, nil
			},
			func(_ context.Context, path string) (*disk.UsageStat, error) {
				if path == "/mnt/broken" {
					return nil, errors.New("permission denied")
				}
				return &disk.UsageStat{Total: 100, Used: 40, Free: 60, UsedPercent: 40}, nil
			},
		)
		snapshot, err := provider.Collect(context.Background())
		if err != nil {
			t.Fatalf("collect returned a fatal error: %v", err)
		}
		if len(snapshot.Disks) != 2 || snapshot.Disks[1].Path != "/mnt/broken" || snapshot.Disks[1].Available || snapshot.Disks[1].Error == "" {
			t.Fatalf("disks = %+v, want the failed mount reported", snapshot.Disks)
		}
		if !hasDegradation(snapshot, "disk") {
			t.Errorf("missing disk degradation: %+v", snapshot.Degradations)
		}
	})
}

// newMountedDiskTestProvider builds a provider with neutral stubs for every
// system call except partitions and diskUsage, which the test controls.
func newMountedDiskTestProvider(diskPaths []string, partitions func(context.Context, bool) ([]disk.PartitionStat, error), usage func(context.Context, string) (*disk.UsageStat, error)) *SystemProvider {
	provider := NewSystemProvider(diskPaths)
	provider.calls.cpuPercent = func(context.Context, time.Duration, bool) ([]float64, error) {
		return []float64{10}, nil
	}
	provider.calls.cpuCounts = func(context.Context, bool) (int, error) { return 4, nil }
	provider.calls.memory = func(context.Context) (*mem.VirtualMemoryStat, error) {
		return &mem.VirtualMemoryStat{Total: 100, Used: 40, Available: 60, UsedPercent: 40}, nil
	}
	provider.calls.diskUsage = usage
	provider.calls.partitions = partitions
	provider.calls.network = func(context.Context, bool) ([]gopsutilnet.IOCountersStat, error) {
		return []gopsutilnet.IOCountersStat{{}}, nil
	}
	provider.calls.temperatures = func(context.Context) ([]sensors.TemperatureStat, error) {
		return []sensors.TemperatureStat{{SensorKey: "cpu", Temperature: 40}}, nil
	}
	provider.calls.hostInfo = func(context.Context) (*host.InfoStat, error) {
		return &host.InfoStat{Hostname: "server"}, nil
	}
	return provider
}

func TestCounterRateHandlesResetAndInvalidElapsedTime(t *testing.T) {
	if rate := counterRate(100, 50, 1); rate != 0 {
		t.Errorf("counter reset rate = %f", rate)
	}
	if rate := counterRate(100, 200, 0); rate != 0 {
		t.Errorf("zero elapsed rate = %f", rate)
	}
}

func TestValidTemperatureRejectsSensorSentinels(t *testing.T) {
	for _, value := range []float64{-9204, -1, math.NaN(), math.Inf(1), 151} {
		if validTemperature(value) {
			t.Errorf("temperature %v was accepted", value)
		}
	}
	for _, value := range []float64{0, 42.5, 150} {
		if !validTemperature(value) {
			t.Errorf("temperature %v was rejected", value)
		}
	}
}

func TestNormalizePercent(t *testing.T) {
	tests := []struct {
		value float64
		want  float64
	}{
		{value: -1, want: 0},
		{value: 101, want: 100},
		{value: math.NaN(), want: 0},
		{value: math.Inf(1), want: 0},
		{value: 42.5, want: 42.5},
	}
	for _, test := range tests {
		if got := normalizePercent(test.value); got != test.want {
			t.Errorf("normalizePercent(%v) = %v, want %v", test.value, got, test.want)
		}
	}
}

func hasDegradation(snapshot Snapshot, component string) bool {
	for _, degradation := range snapshot.Degradations {
		if degradation.Component == component {
			return true
		}
	}
	return false
}
