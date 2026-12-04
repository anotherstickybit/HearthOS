package apps

import (
	"context"
	"errors"
	"io"
	"testing"

	"hearthos/internal/docker"
	"hearthos/internal/domain"
)

func TestServiceLifecycleForManagedContainer(t *testing.T) {
	client := docker.NewFakeClient(docker.Container{ID: "managed-id", Name: "managed", Slug: "test", State: "exited"})
	service := NewService(client)

	for _, step := range []struct {
		action Action
		state  string
	}{
		{action: ActionStart, state: "running"},
		{action: ActionStop, state: "exited"},
		{action: ActionRestart, state: "running"},
	} {
		if err := service.Action(context.Background(), "managed", step.action); err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}
		item, err := service.Details(context.Background(), "managed-id")
		if err != nil {
			t.Fatalf("inspect after %s: %v", step.action, err)
		}
		if item.State != step.state {
			t.Errorf("state after %s = %q, want %q", step.action, item.State, step.state)
		}
	}

	if err := service.Action(context.Background(), "managed-id", ActionRemove); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := service.Details(context.Background(), "managed-id"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("inspect removed error = %v, want not found", err)
	}
}

func TestServiceDeniesEveryExternalMutation(t *testing.T) {
	client := docker.NewFakeClient(docker.Container{ID: "external-id", Name: "external", State: "running"})
	service := NewService(client)

	for _, action := range []Action{ActionStart, ActionStop, ActionRestart, ActionRemove} {
		t.Run(string(action), func(t *testing.T) {
			err := service.Action(context.Background(), "external", action)
			if !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("error = %v, want forbidden", err)
			}
			item, inspectErr := service.Details(context.Background(), "external-id")
			if inspectErr != nil {
				t.Fatalf("inspect external: %v", inspectErr)
			}
			if item.State != "running" {
				t.Fatalf("external state changed to %q", item.State)
			}
		})
	}
}

func TestServiceValidatesActionAndAllowsExternalLogs(t *testing.T) {
	client := docker.NewFakeClient(docker.Container{ID: "external-id", Name: "external", State: "running"})
	client.SetLogs("external-id", "first\nsecond\n")
	service := NewService(client)

	if err := service.Action(context.Background(), "external-id", Action("unknown")); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("external unknown action error = %v, want forbidden", err)
	}
	stream, err := service.Logs(context.Background(), "external", 100)
	if err != nil {
		t.Fatalf("external logs: %v", err)
	}
	defer func() { _ = stream.Close() }()
	contents, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("read logs: %v", err)
	}
	if string(contents) != "first\nsecond\n" {
		t.Fatalf("logs = %q", contents)
	}

	managed := docker.NewFakeClient(docker.Container{ID: "managed-id", Name: "managed", Slug: "test"})
	if err := NewService(managed).Action(context.Background(), "managed-id", Action("unknown")); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("managed unknown action error = %v, want validation", err)
	}
}
