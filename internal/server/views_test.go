package server

import (
	"testing"

	"hearthos/internal/metrics"
)

func TestMetricViewsHandleUnavailableData(t *testing.T) {
	views := newMetricViews(metrics.Snapshot{})
	if len(views) != 4 {
		t.Fatalf("metric view count = %d", len(views))
	}
	for _, view := range views {
		if view.Available || view.Value != "Нет данных" || view.Percent != 0 {
			t.Errorf("unavailable view = %+v", view)
		}
	}
	system := newSystemView(metrics.Snapshot{})
	if system.Temperature != "Недоступна" || system.Uptime != "Нет данных" || system.Hostname != "Этот сервер" {
		t.Errorf("empty system view = %+v", system)
	}
}

func TestMetricViewsListAdditionalDisks(t *testing.T) {
	snapshot := metrics.Snapshot{Disks: []metrics.DiskStat{
		{Path: "/", Available: true, TotalBytes: 2048, UsedBytes: 512, FreeBytes: 1536, UsagePercent: 25},
		{Path: "/mnt/media", Available: true, TotalBytes: 4096, UsedBytes: 1024, FreeBytes: 3072, UsagePercent: 25},
		{Path: "/mnt/offline", Error: "permission denied"},
	}}
	views := newMetricViews(snapshot)
	disk := views[2]
	if disk.Key != "disk" || !disk.Available || disk.Value != "512 Б / 2,0 КБ" || disk.Detail != "Свободно 1,5 КБ · /" {
		t.Errorf("disk headline = %+v", disk)
	}
	if len(disk.Disks) != 2 {
		t.Fatalf("disk rows = %+v", disk.Disks)
	}
	if row := disk.Disks[0]; row.Path != "/mnt/media" || row.Used != "1,0 КБ" || row.Total != "4,0 КБ" || row.Free != "3,0 КБ" || row.Percent != 25 || row.Error != "" {
		t.Errorf("available row = %+v", row)
	}
	if row := disk.Disks[1]; row.Path != "/mnt/offline" || row.Error != "permission denied" || row.Percent != 0 {
		t.Errorf("failed row = %+v", row)
	}
	for _, view := range views[:2] {
		if view.Disks != nil {
			t.Errorf("%s view carries disk rows: %+v", view.Key, view.Disks)
		}
	}
}

func TestMetricViewsExcludeRedundantDataDirDisks(t *testing.T) {
	snapshot := metrics.Snapshot{Disks: []metrics.DiskStat{
		{Path: "/", Available: true, TotalBytes: 2048, UsedBytes: 512, FreeBytes: 1536, UsagePercent: 25},
		{Path: "/var/lib/hearthos", Available: true, TotalBytes: 2048, UsedBytes: 512, FreeBytes: 1536, UsagePercent: 25},
		{Path: "/mnt", Available: true, TotalBytes: 1024, UsedBytes: 256, FreeBytes: 768, UsagePercent: 25},
		{Path: "/home", Available: true, TotalBytes: 512, UsedBytes: 128, FreeBytes: 384, UsagePercent: 25},
	}}
	views := newMetricViews(snapshot)
	disk := views[2]
	if disk.Value != "512 Б / 2,0 КБ" || disk.Detail != "Свободно 1,5 КБ · /" {
		t.Errorf("disk headline = %+v", disk)
	}
	if len(disk.Disks) != 1 || disk.Disks[0].Path != "/mnt" {
		t.Fatalf("disk rows = %+v, want only the /mnt mount", disk.Disks)
	}
}

func TestMetricViewsHandleDiskFailures(t *testing.T) {
	snapshot := metrics.Snapshot{Disks: []metrics.DiskStat{
		{Path: "/mnt/offline", Error: "permission denied"},
	}}
	views := newMetricViews(snapshot)
	disk := views[2]
	if disk.Available || disk.Value != "Нет данных" {
		t.Errorf("disk headline = %+v", disk)
	}
	if len(disk.Disks) != 1 || disk.Disks[0].Path != "/mnt/offline" || disk.Disks[0].Error != "permission denied" {
		t.Errorf("disk rows = %+v", disk.Disks)
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		value uint64
		want  string
	}{
		{value: 0, want: "0 Б"},
		{value: 1023, want: "1023 Б"},
		{value: 1024, want: "1,0 КБ"},
		{value: 1536, want: "1,5 КБ"},
		{value: 1024 * 1024 * 1024, want: "1,0 ГБ"},
	}
	for _, test := range tests {
		if got := formatBytes(test.value); got != test.want {
			t.Errorf("formatBytes(%d) = %q, want %q", test.value, got, test.want)
		}
	}
}

func TestFormatUptime(t *testing.T) {
	if got := formatUptime(90060); got != "1 дн. 1 ч. 1 мин." {
		t.Errorf("day uptime = %q", got)
	}
	if got := formatUptime(3660); got != "1 ч. 1 мин." {
		t.Errorf("hour uptime = %q", got)
	}
	if got := formatUptime(120); got != "2 мин." {
		t.Errorf("minute uptime = %q", got)
	}
}
