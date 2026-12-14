package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearthos/internal/domain"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	mobyclient "github.com/moby/moby/client"
)

const statsConcurrency = 4

type SDKClient struct {
	client      *mobyclient.Client
	statsMu     sync.Mutex
	previousCPU map[string]container.CPUStats
}

func New() (*SDKClient, error) {
	client, err := mobyclient.New(mobyclient.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("create Docker client: %w", err)
	}
	return &SDKClient{client: client, previousCPU: make(map[string]container.CPUStats)}, nil
}

func (client *SDKClient) Close() error {
	return client.client.Close()
}

func (client *SDKClient) List(ctx context.Context) ([]Container, error) {
	result, err := client.client.ContainerList(ctx, mobyclient.ContainerListOptions{All: true})
	if err != nil {
		return nil, translateError(err)
	}
	containers := make([]Container, 0, len(result.Items))
	for _, summary := range result.Items {
		containers = append(containers, fromSummary(summary))
	}
	sort.Slice(containers, func(i, j int) bool {
		return strings.ToLower(containers[i].Name) < strings.ToLower(containers[j].Name)
	})

	var wait sync.WaitGroup
	semaphore := make(chan struct{}, statsConcurrency)
	for index := range containers {
		if containers[index].State != string(container.StateRunning) {
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				return
			}
			resources, err := client.stats(ctx, containers[index].ID)
			if err == nil {
				containers[index].Resources = resources
			}
		}()
	}
	wait.Wait()
	client.retainCPUSamples(containers)
	return containers, nil
}

func (client *SDKClient) Inspect(ctx context.Context, id string) (Container, error) {
	result, err := client.client.ContainerInspect(ctx, id, mobyclient.ContainerInspectOptions{})
	if err != nil {
		return Container{}, translateError(err)
	}
	item := fromInspect(result.Container)
	if item.State == string(container.StateRunning) {
		resources, statsErr := client.stats(ctx, item.ID)
		if statsErr == nil {
			item.Resources = resources
		}
	}
	return item, nil
}

func (client *SDKClient) Start(ctx context.Context, id string) error {
	_, err := client.client.ContainerStart(ctx, id, mobyclient.ContainerStartOptions{})
	return translateError(err)
}

func (client *SDKClient) Stop(ctx context.Context, id string) error {
	timeout := 10
	_, err := client.client.ContainerStop(ctx, id, mobyclient.ContainerStopOptions{Timeout: &timeout})
	return translateError(err)
}

func (client *SDKClient) Restart(ctx context.Context, id string) error {
	timeout := 10
	_, err := client.client.ContainerRestart(ctx, id, mobyclient.ContainerRestartOptions{Timeout: &timeout})
	return translateError(err)
}

func (client *SDKClient) Remove(ctx context.Context, id string) error {
	_, err := client.client.ContainerRemove(ctx, id, mobyclient.ContainerRemoveOptions{Force: true})
	return translateError(err)
}

func (client *SDKClient) Logs(ctx context.Context, id string, options LogOptions) (io.ReadCloser, error) {
	inspected, err := client.client.ContainerInspect(ctx, id, mobyclient.ContainerInspectOptions{})
	if err != nil {
		return nil, translateError(err)
	}
	tail := "all"
	if options.Tail > 0 {
		tail = strconv.Itoa(options.Tail)
	}
	raw, err := client.client.ContainerLogs(ctx, id, mobyclient.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Timestamps: true,
		Follow:     options.Follow,
		Tail:       tail,
	})
	if err != nil {
		return nil, translateError(err)
	}
	if inspected.Container.Config != nil && inspected.Container.Config.Tty {
		return raw, nil
	}

	reader, writer := io.Pipe()
	go func() {
		defer func() { _ = raw.Close() }()
		_, copyErr := stdcopy.StdCopy(writer, writer, raw)
		_ = writer.CloseWithError(copyErr)
	}()
	return reader, nil
}

func (client *SDKClient) ImagePlatformAvailable(ctx context.Context, image, architecture string) (bool, error) {
	result, err := client.client.DistributionInspect(ctx, image, mobyclient.DistributionInspectOptions{})
	if err != nil {
		return false, translateError(err)
	}
	for _, platform := range result.Platforms {
		if platform.OS == "linux" && platform.Architecture == architecture {
			return true, nil
		}
	}
	return false, nil
}

func (client *SDKClient) stats(ctx context.Context, id string) (ResourceSummary, error) {
	result, err := client.client.ContainerStats(ctx, id, mobyclient.ContainerStatsOptions{})
	if err != nil {
		return ResourceSummary{}, translateError(err)
	}
	defer func() { _ = result.Body.Close() }()
	var stats container.StatsResponse
	if err := json.NewDecoder(result.Body).Decode(&stats); err != nil {
		return ResourceSummary{}, translateError(err)
	}
	client.statsMu.Lock()
	previous, hasPrevious := client.previousCPU[id]
	if client.previousCPU == nil {
		client.previousCPU = make(map[string]container.CPUStats)
	}
	client.previousCPU[id] = stats.CPUStats
	client.statsMu.Unlock()
	cpu := 0.0
	available := false
	if hasPrevious {
		stats.PreCPUStats = previous
		cpu, available = calculateCPUPercent(stats)
	}
	memory := stats.MemoryStats.Usage
	if inactive := stats.MemoryStats.Stats["inactive_file"]; inactive > 0 && inactive < memory {
		memory -= inactive
	}
	return ResourceSummary{
		Available:        true,
		CPUAvailable:     available,
		CPUPercent:       cpu,
		MemoryBytes:      memory,
		MemoryLimitBytes: stats.MemoryStats.Limit,
	}, nil
}

func (client *SDKClient) retainCPUSamples(containers []Container) {
	running := make(map[string]struct{}, len(containers))
	for _, item := range containers {
		if item.State == string(container.StateRunning) {
			running[item.ID] = struct{}{}
		}
	}
	client.statsMu.Lock()
	defer client.statsMu.Unlock()
	for id := range client.previousCPU {
		if _, ok := running[id]; !ok {
			delete(client.previousCPU, id)
		}
	}
}

func calculateCPUPercent(stats container.StatsResponse) (float64, bool) {
	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage) - float64(stats.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(stats.CPUStats.SystemUsage) - float64(stats.PreCPUStats.SystemUsage)
	if cpuDelta <= 0 || systemDelta <= 0 {
		return 0, false
	}
	cores := float64(stats.CPUStats.OnlineCPUs)
	if cores == 0 {
		cores = float64(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if cores == 0 {
		return 0, false
	}
	return cpuDelta / systemDelta * cores * 100, true
}

func fromSummary(summary container.Summary) Container {
	name := ""
	if len(summary.Names) > 0 {
		name = strings.TrimPrefix(summary.Names[0], "/")
	}
	ports := make([]Port, 0, len(summary.Ports))
	for _, port := range summary.Ports {
		ip := ""
		if port.IP.IsValid() {
			ip = port.IP.String()
		}
		ports = append(ports, Port{
			Private:  port.PrivatePort,
			Public:   port.PublicPort,
			Protocol: port.Type,
			IP:       ip,
		})
	}
	sortPorts(ports)
	health := ""
	if summary.Health != nil {
		health = string(summary.Health.Status)
	}
	return newContainer(summary.ID, name, string(summary.State), summary.Status, health, summary.Image, summary.ImageID, summary.Labels, ports, time.Unix(summary.Created, 0))
}

func fromInspect(inspected container.InspectResponse) Container {
	state := ""
	health := ""
	if inspected.State != nil {
		state = string(inspected.State.Status)
		if inspected.State.Health != nil {
			health = string(inspected.State.Health.Status)
		}
	}
	name := strings.TrimPrefix(inspected.Name, "/")
	image := ""
	labels := map[string]string{}
	if inspected.Config != nil {
		image = inspected.Config.Image
		labels = inspected.Config.Labels
	}
	created, _ := time.Parse(time.RFC3339Nano, inspected.Created)
	ports := []Port{}
	if inspected.NetworkSettings != nil {
		for port, bindings := range inspected.NetworkSettings.Ports {
			if len(bindings) == 0 {
				ports = append(ports, Port{Private: port.Num(), Protocol: string(port.Proto())})
				continue
			}
			for _, binding := range bindings {
				public, _ := strconv.ParseUint(binding.HostPort, 10, 16)
				ip := ""
				if binding.HostIP.IsValid() {
					ip = binding.HostIP.String()
				}
				ports = append(ports, Port{
					Private:  port.Num(),
					Public:   uint16(public),
					Protocol: string(port.Proto()),
					IP:       ip,
				})
			}
		}
	}
	sortPorts(ports)
	return newContainer(inspected.ID, name, state, state, health, image, inspected.Image, labels, ports, created)
}

func newContainer(id, name, state, status, health, image, imageID string, labels map[string]string, ports []Port, created time.Time) Container {
	slug := strings.TrimSpace(labels[ManagedLabel])
	return Container{
		ID:        id,
		Name:      name,
		Slug:      slug,
		Project:   strings.TrimSpace(labels["com.docker.compose.project"]),
		State:     state,
		Status:    status,
		Health:    health,
		Image:     image,
		ImageID:   imageID,
		Version:   imageVersion(image),
		Ports:     append([]Port{}, ports...),
		Managed:   slug != "",
		CreatedAt: created,
	}
}

func imageVersion(image string) string {
	name := image[strings.LastIndex(image, "/")+1:]
	if separator := strings.LastIndex(name, ":"); separator >= 0 && separator < len(name)-1 {
		return name[separator+1:]
	}
	return "latest"
}

func sortPorts(ports []Port) {
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].Private != ports[j].Private {
			return ports[i].Private < ports[j].Private
		}
		if ports[i].Public != ports[j].Public {
			return ports[i].Public < ports[j].Public
		}
		return ports[i].Protocol < ports[j].Protocol
	})
}

func translateError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	switch {
	case errdefs.IsNotFound(err):
		return fmt.Errorf("docker resource: %w: %w", err, domain.ErrNotFound)
	case errdefs.IsConflict(err):
		return fmt.Errorf("docker resource: %w: %w", err, domain.ErrConflict)
	case errdefs.IsInvalidArgument(err):
		return fmt.Errorf("docker request: %w: %w", err, domain.ErrValidation)
	default:
		return fmt.Errorf("docker operation: %w: %w", err, domain.ErrUnavailable)
	}
}
