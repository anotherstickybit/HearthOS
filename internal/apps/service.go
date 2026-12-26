package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hearthos/internal/docker"
	"hearthos/internal/domain"
	"hearthos/internal/settings"
)

type Action string

const (
	ActionStart   Action = "start"
	ActionStop    Action = "stop"
	ActionRestart Action = "restart"
	ActionRemove  Action = "remove"
)

type IntegrationSettings interface {
	Get() settings.Values
	UpdateIntegrations(qbittorrent, plex settings.Integration) error
}

type Service struct {
	client                  docker.Client
	compose                 Compose
	dataDir                 string
	hostDataDir             string
	hostMediaDir            string
	architecture            string
	integrationSettings     IntegrationSettings
	qbittorrentHost         string
	qbittorrentTimeout      time.Duration
	qbittorrentPollInterval time.Duration
	updateHealthTimeout     time.Duration
	updatePollInterval      time.Duration
	checkPort               func(ctx context.Context, port int, protocol string) error
	operationMu             sync.Mutex
	installationMu          sync.RWMutex
	installations           map[string]Installation
}

func NewService(client docker.Client) *Service {
	return &Service{client: client, checkPort: checkPortAvailable, installations: make(map[string]Installation)}
}

func NewServiceWithCompose(client docker.Client, dataDir string, compose Compose, architecture string) (*Service, error) {
	absoluteDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	service := &Service{
		client:        client,
		compose:       compose,
		dataDir:       absoluteDataDir,
		architecture:  architecture,
		checkPort:     checkPortAvailable,
		installations: make(map[string]Installation),
	}
	if err := os.MkdirAll(absoluteDataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	for slug := range definitions {
		path := filepath.Join(service.appDir(slug), "installation.json")
		contents, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s installation: %w", slug, err)
		}
		var item Installation
		if err := json.Unmarshal(contents, &item); err != nil {
			return nil, fmt.Errorf("decode %s installation: %w", slug, err)
		}
		if item.Slug != slug {
			return nil, fmt.Errorf("decode %s installation: unexpected slug %q", slug, item.Slug)
		}
		service.installations[slug] = item
		if item.State == StateInstalling {
			service.recoverInterruptedInstallation(item)
			item.State = StateFailed
			item.Message = "Установка прервана перезапуском HearthOS. Повторите установку."
			if err := service.saveInstallation(item); err != nil {
				return nil, fmt.Errorf("recover %s installation: %w", slug, err)
			}
		}
		if item.State == StateUpdating {
			item = service.recoverInterruptedUpdate(item)
		}
	}
	return service, nil
}

func (service *Service) recoverInterruptedInstallation(item Installation) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	containers, err := service.client.List(ctx)
	if err != nil {
		return
	}
	for _, container := range containers {
		if container.Project == item.Project && (container.Slug != item.Slug || !container.Managed) {
			return
		}
	}
	composePath := filepath.Join(service.appDir(item.Slug), "compose.yaml")
	if _, err := os.Stat(composePath); err == nil && service.compose != nil {
		_ = service.compose.Down(ctx, item.Project, composePath)
	}
}

func (service *Service) SetHostPaths(dataDir, mediaDir string) {
	service.hostDataDir = strings.TrimSpace(dataDir)
	service.hostMediaDir = strings.TrimSpace(mediaDir)
}

func (service *Service) SetIntegrationSettings(integrations IntegrationSettings) {
	service.integrationSettings = integrations
}

func (service *Service) SetQBittorrentBootstrapHost(host string) {
	service.qbittorrentHost = strings.TrimSpace(host)
}

func (service *Service) List(ctx context.Context) ([]docker.Container, error) {
	return service.client.List(ctx)
}

func (service *Service) Details(ctx context.Context, id string) (docker.Container, error) {
	if strings.TrimSpace(id) == "" {
		return docker.Container{}, fmt.Errorf("container ID: %w", domain.ErrValidation)
	}
	return service.client.Inspect(ctx, id)
}

func (service *Service) Logs(ctx context.Context, id string, tail int) (io.ReadCloser, error) {
	item, err := service.Details(ctx, id)
	if err != nil {
		return nil, err
	}
	return service.client.Logs(ctx, item.ID, docker.LogOptions{Tail: tail})
}

func (service *Service) StreamLogs(ctx context.Context, id string, tail int) (io.ReadCloser, error) {
	item, err := service.Details(ctx, id)
	if err != nil {
		return nil, err
	}
	return service.client.Logs(ctx, item.ID, docker.LogOptions{Tail: tail, Follow: true})
}

func (service *Service) Action(ctx context.Context, id string, action Action) error {
	item, err := service.Details(ctx, id)
	if err != nil {
		return err
	}
	if !item.Managed {
		return fmt.Errorf("container %q is external: %w", id, domain.ErrForbidden)
	}
	if action == ActionRemove && service.compose != nil {
		if _, builtin := DefinitionFor(item.Slug); builtin {
			return service.Uninstall(ctx, item.Slug)
		}
	}

	switch action {
	case ActionStart:
		err = service.client.Start(ctx, item.ID)
	case ActionStop:
		err = service.client.Stop(ctx, item.ID)
	case ActionRestart:
		err = service.client.Restart(ctx, item.ID)
	case ActionRemove:
		err = service.client.Remove(ctx, item.ID)
	default:
		return fmt.Errorf("action %q: %w", action, domain.ErrValidation)
	}
	if err != nil {
		return fmt.Errorf("%s container %q: %w", action, id, err)
	}
	return nil
}
