package docker

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	"hearthos/internal/domain"
)

type FakeClient struct {
	mu             sync.Mutex
	containers     map[string]Container
	logs           map[string]string
	imagePlatforms map[string][]string
	imageErrors    map[string]error
}

func NewFakeClient(containers ...Container) *FakeClient {
	client := &FakeClient{
		containers:     make(map[string]Container, len(containers)),
		logs:           make(map[string]string, len(containers)),
		imagePlatforms: make(map[string][]string),
		imageErrors:    make(map[string]error),
	}
	for _, item := range containers {
		if item.ID == "" {
			item.ID = item.Name
		}
		if item.Slug != "" {
			item.Managed = true
		}
		client.containers[item.ID] = cloneContainer(item)
	}
	return client
}

func (client *FakeClient) List(ctx context.Context) ([]Container, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	items := make([]Container, 0, len(client.containers))
	for _, item := range client.containers {
		items = append(items, cloneContainer(item))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (client *FakeClient) Inspect(ctx context.Context, id string) (Container, error) {
	if err := ctx.Err(); err != nil {
		return Container{}, err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	item, ok := client.containers[id]
	if !ok {
		for _, candidate := range client.containers {
			if candidate.Name == id {
				item = candidate
				ok = true
				break
			}
		}
	}
	if !ok {
		return Container{}, fmt.Errorf("container %q: %w", id, domain.ErrNotFound)
	}
	return cloneContainer(item), nil
}

func (client *FakeClient) Start(ctx context.Context, id string) error {
	return client.setState(ctx, id, "running")
}

func (client *FakeClient) Stop(ctx context.Context, id string) error {
	return client.setState(ctx, id, "exited")
}

func (client *FakeClient) Restart(ctx context.Context, id string) error {
	return client.setState(ctx, id, "running")
}

func (client *FakeClient) Remove(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if _, ok := client.containers[id]; !ok {
		return fmt.Errorf("container %q: %w", id, domain.ErrNotFound)
	}
	delete(client.containers, id)
	delete(client.logs, id)
	return nil
}

func (client *FakeClient) Logs(ctx context.Context, id string, _ LogOptions) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if _, ok := client.containers[id]; !ok {
		return nil, fmt.Errorf("container %q: %w", id, domain.ErrNotFound)
	}
	return io.NopCloser(strings.NewReader(client.logs[id])), nil
}

func (client *FakeClient) ImagePlatformAvailable(ctx context.Context, image, architecture string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if err := client.imageErrors[image]; err != nil {
		return false, err
	}
	platforms, configured := client.imagePlatforms[image]
	if !configured {
		return architecture == "arm64" || architecture == "amd64", nil
	}
	for _, platform := range platforms {
		if platform == architecture {
			return true, nil
		}
	}
	return false, nil
}

func (client *FakeClient) SetImagePlatforms(image string, platforms ...string) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.imagePlatforms[image] = append([]string{}, platforms...)
}

func (client *FakeClient) SetImageError(image string, err error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.imageErrors[image] = err
}

func (client *FakeClient) PutContainer(item Container) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if item.ID == "" {
		item.ID = item.Name
	}
	if item.Slug != "" {
		item.Managed = true
	}
	client.containers[item.ID] = cloneContainer(item)
}

func (client *FakeClient) SetLogs(id, value string) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.logs[id] = value
}

func (client *FakeClient) setState(ctx context.Context, id, state string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	item, ok := client.containers[id]
	if !ok {
		return fmt.Errorf("container %q: %w", id, domain.ErrNotFound)
	}
	item.State = state
	item.Status = state
	client.containers[id] = item
	return nil
}

func cloneContainer(item Container) Container {
	item.Ports = append([]Port{}, item.Ports...)
	return item
}
