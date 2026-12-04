package docker

import (
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestCalculateCPUPercent(t *testing.T) {
	stats := container.StatsResponse{
		CPUStats: container.CPUStats{
			CPUUsage:    container.CPUUsage{TotalUsage: 500},
			SystemUsage: 2000,
			OnlineCPUs:  2,
		},
		PreCPUStats: container.CPUStats{
			CPUUsage:    container.CPUUsage{TotalUsage: 100},
			SystemUsage: 1000,
		},
	}
	percent, available := calculateCPUPercent(stats)
	if !available || percent != 80 {
		t.Fatalf("CPU = %f, available = %v; want 80, true", percent, available)
	}

	stats.PreCPUStats = stats.CPUStats
	if _, available := calculateCPUPercent(stats); available {
		t.Fatal("CPU reported available without deltas")
	}
}

func TestImageVersion(t *testing.T) {
	tests := map[string]string{
		"linuxserver/plex:1.41.5":     "1.41.5",
		"registry:5000/team/image:v2": "v2",
		"alpine":                      "latest",
		"image@sha256:abcdef":         "abcdef",
	}
	for image, want := range tests {
		if got := imageVersion(image); got != want {
			t.Errorf("imageVersion(%q) = %q, want %q", image, got, want)
		}
	}
}

func TestSummaryOwnershipAndHealth(t *testing.T) {
	item := fromSummary(container.Summary{
		ID:     "container-id",
		Names:  []string{"/container-name"},
		Image:  "alpine:3.22",
		State:  container.StateRunning,
		Labels: map[string]string{ManagedLabel: "test"},
		Health: &container.HealthSummary{Status: container.Healthy},
	})
	if !item.Managed || item.Slug != "test" || item.Name != "container-name" || item.Health != "healthy" {
		t.Fatalf("summary conversion = %+v", item)
	}
}
