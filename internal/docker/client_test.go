package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	mobyclient "github.com/moby/moby/client"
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

func TestStatsUsesImmediateSamplesAndCachedCPU(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.57/containers/container-id/stats" {
			t.Errorf("stats path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("one-shot"); got != "true" {
			t.Errorf("one-shot = %q, want true", got)
		}
		if got := r.URL.Query().Get("stream"); got != "false" {
			t.Errorf("stream = %q, want false", got)
		}
		requests++
		_ = json.NewEncoder(w).Encode(container.StatsResponse{
			CPUStats: container.CPUStats{
				CPUUsage:    container.CPUUsage{TotalUsage: uint64(requests * 100)},
				SystemUsage: uint64(requests * 1000),
				OnlineCPUs:  1,
			},
		})
	}))
	defer server.Close()

	mobyClient, err := mobyclient.New(
		mobyclient.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")),
		mobyclient.WithVersion("1.57"),
	)
	if err != nil {
		t.Fatalf("create Docker client: %v", err)
	}
	client := &SDKClient{client: mobyClient}
	defer func() { _ = client.Close() }()

	first, err := client.stats(context.Background(), "container-id")
	if err != nil {
		t.Fatalf("first stats request: %v", err)
	}
	if !first.Available || first.CPUAvailable {
		t.Fatalf("first stats = %+v, want resources without a CPU delta", first)
	}
	second, err := client.stats(context.Background(), "container-id")
	if err != nil {
		t.Fatalf("second stats request: %v", err)
	}
	if !second.CPUAvailable || second.CPUPercent != 10 {
		t.Fatalf("second stats = %+v, want 10%% CPU", second)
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
