package apps

import (
	"context"
	"fmt"
	"io"
	"strings"

	"hearthos/internal/docker"
	"hearthos/internal/domain"
)

type Action string

const (
	ActionStart   Action = "start"
	ActionStop    Action = "stop"
	ActionRestart Action = "restart"
	ActionRemove  Action = "remove"
)

type Service struct {
	client docker.Client
}

func NewService(client docker.Client) *Service {
	return &Service{client: client}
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
