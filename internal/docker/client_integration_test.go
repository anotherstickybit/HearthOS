//go:build integration

package docker_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hearthos/internal/apps"
	hearthdocker "hearthos/internal/docker"
	"hearthos/internal/domain"
	"hearthos/internal/server"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestDockerApplicationManager(t *testing.T) {
	t.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	suffix := time.Now().UnixNano()
	labels := map[string]string{"com.hearthos.test": fmt.Sprintf("stage4-%d", suffix)}

	managedLabels := map[string]string{hearthdocker.ManagedLabel: "integration-test"}
	for key, value := range labels {
		managedLabels[key] = value
	}
	managed := startContainer(t, ctx, fmt.Sprintf("hearthos-stage4-managed-%d", suffix), managedLabels)
	external := startContainer(t, ctx, fmt.Sprintf("hearthos-stage4-external-%d", suffix), labels)
	defer terminateContainer(t, managed)
	defer terminateContainer(t, external)

	client, err := hearthdocker.New()
	if err != nil {
		t.Fatalf("create Docker client: %v", err)
	}
	defer func() { _ = client.Close() }()
	service := apps.NewService(client)

	items, err := service.List(ctx)
	if err != nil {
		t.Fatalf("list containers: %v", err)
	}
	for _, id := range []string{managed.GetContainerID(), external.GetContainerID()} {
		if !containsContainer(items, id) {
			t.Errorf("listed containers do not include %s", id)
		}
	}
	details, err := service.Details(ctx, managed.GetContainerID())
	if err != nil {
		t.Fatalf("inspect managed container: %v", err)
	}
	if !details.Managed || details.State != "running" || details.Image == "" || !details.Resources.Available {
		t.Errorf("managed details = %+v", details)
	}

	logs, err := service.Logs(ctx, managed.GetContainerID(), 20)
	if err != nil {
		t.Fatalf("get logs: %v", err)
	}
	contents, err := io.ReadAll(logs)
	_ = logs.Close()
	if err != nil || !strings.Contains(string(contents), "hearthos-stage4-ready") {
		t.Fatalf("logs = %q, err = %v", contents, err)
	}

	streamContext, stopStream := context.WithCancel(ctx)
	stream, err := service.StreamLogs(streamContext, managed.GetContainerID(), 10)
	if err != nil {
		stopStream()
		t.Fatalf("stream logs: %v", err)
	}
	if _, err := bufio.NewReader(stream).ReadString('\n'); err != nil {
		t.Fatalf("read streamed log: %v", err)
	}
	stopStream()
	_ = stream.Close()

	handler, err := server.NewHandler(server.Options{Applications: service})
	if err != nil {
		t.Fatalf("create HTTP handler: %v", err)
	}
	pageRequest := httptest.NewRequest(http.MethodGet, "/applications", nil)
	pageResponse := httptest.NewRecorder()
	pageStarted := time.Now()
	handler.ServeHTTP(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || !strings.Contains(pageResponse.Body.String(), fmt.Sprintf("hearthos-stage4-managed-%d", suffix)) {
		t.Fatalf("applications page status = %d, body = %s", pageResponse.Code, pageResponse.Body.String())
	}
	t.Logf("applications page rendered with real Docker in %s", time.Since(pageStarted))
	for _, action := range []apps.Action{apps.ActionStart, apps.ActionStop, apps.ActionRestart, apps.ActionRemove} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/applications/"+external.GetContainerID()+"/actions/"+string(action), nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("external %s status = %d, body = %s", action, response.Code, response.Body.String())
		}
	}
	externalDetails, err := service.Details(ctx, external.GetContainerID())
	if err != nil || externalDetails.State != "running" {
		t.Fatalf("external state = %+v, err = %v", externalDetails, err)
	}

	if err := service.Action(ctx, managed.GetContainerID(), apps.ActionStop); err != nil {
		t.Fatalf("stop managed: %v", err)
	}
	assertContainerState(t, ctx, service, managed.GetContainerID(), "exited")
	exitedStream, err := service.StreamLogs(ctx, managed.GetContainerID(), 20)
	if err != nil {
		t.Fatalf("stream exited container logs: %v", err)
	}
	if _, err := io.ReadAll(exitedStream); err != nil {
		t.Fatalf("stream did not finish on container exit: %v", err)
	}
	_ = exitedStream.Close()

	if err := service.Action(ctx, managed.GetContainerID(), apps.ActionStart); err != nil {
		t.Fatalf("start managed: %v", err)
	}
	assertContainerState(t, ctx, service, managed.GetContainerID(), "running")
	if err := service.Action(ctx, managed.GetContainerID(), apps.ActionRestart); err != nil {
		t.Fatalf("restart managed: %v", err)
	}
	assertContainerState(t, ctx, service, managed.GetContainerID(), "running")
	if err := service.Action(ctx, managed.GetContainerID(), apps.ActionRemove); err != nil {
		t.Fatalf("remove managed: %v", err)
	}
	if _, err := service.Details(ctx, managed.GetContainerID()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("removed container inspect error = %v", err)
	}
}

func startContainer(t *testing.T, ctx context.Context, name string, labels map[string]string) testcontainers.Container {
	t.Helper()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:      "alpine:3.22",
			Name:       name,
			Labels:     labels,
			Cmd:        []string{"sh", "-c", "echo hearthos-stage4-ready; trap 'exit 0' TERM INT; while true; do echo hearthos-stage4-log; sleep 1; done"},
			WaitingFor: wait.ForLog("hearthos-stage4-ready").WithStartupTimeout(60 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start %s: %v", name, err)
	}
	return container
}

func terminateContainer(t *testing.T, container testcontainers.Container) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := container.Terminate(ctx); err != nil && !strings.Contains(err.Error(), "No such container") {
		t.Errorf("terminate %s: %v", container.GetContainerID(), err)
	}
}

func containsContainer(items []hearthdocker.Container, id string) bool {
	for _, item := range items {
		if item.ID == id {
			return true
		}
	}
	return false
}

func assertContainerState(t *testing.T, ctx context.Context, service *apps.Service, id, want string) {
	t.Helper()
	item, err := service.Details(ctx, id)
	if err != nil {
		t.Fatalf("inspect state: %v", err)
	}
	if item.State != want {
		t.Fatalf("state = %q, want %q", item.State, want)
	}
}
