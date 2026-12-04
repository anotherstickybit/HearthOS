package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/docker"
)

func TestApplicationAPIAndOwnership(t *testing.T) {
	client := docker.NewFakeClient(
		docker.Container{ID: "managed-id", Name: "managed", Slug: "test", State: "running", Image: "alpine:3.22"},
		docker.Container{ID: "external-id", Name: "external", State: "running", Image: "alpine:3.22"},
	)
	client.SetLogs("managed-id", "first line\nsecond line\n")
	handler := newApplicationsTestHandler(t, client)

	response := performRequest(handler, http.MethodGet, "/api/v1/applications")
	if response.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", response.Code, response.Body.String())
	}
	var list struct {
		Applications []docker.Container `json:"applications"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Applications) != 2 {
		t.Fatalf("application count = %d", len(list.Applications))
	}

	response = performRequest(handler, http.MethodGet, "/api/v1/applications/managed-id")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"managed":true`) {
		t.Fatalf("details status = %d, body = %s", response.Code, response.Body.String())
	}

	response = performRequest(handler, http.MethodPost, "/api/v1/applications/managed-id/actions/stop")
	if response.Code != http.StatusOK {
		t.Fatalf("managed stop status = %d, body = %s", response.Code, response.Body.String())
	}
	item, err := client.Inspect(context.Background(), "managed-id")
	if err != nil || item.State != "exited" {
		t.Fatalf("managed state = %+v, err = %v", item, err)
	}

	for _, action := range []string{"start", "stop", "restart", "remove"} {
		response = performRequest(handler, http.MethodPost, "/api/v1/applications/external-id/actions/"+action)
		assertErrorResponse(t, response, http.StatusForbidden, "forbidden")
	}
	assertErrorResponse(t, performRequest(handler, http.MethodPost, "/api/v1/applications/managed-id/actions/unknown"), http.StatusBadRequest, "validation_failed")
	assertErrorResponse(t, performRequest(handler, http.MethodPost, "/api/v1/applications/missing/actions/start"), http.StatusNotFound, "not_found")
}

func TestApplicationLogsAndStream(t *testing.T) {
	client := docker.NewFakeClient(docker.Container{ID: "container-id", Name: "container", State: "running"})
	client.SetLogs("container-id", "first line\nsecond line\n")
	handler := newApplicationsTestHandler(t, client)

	response := performRequest(handler, http.MethodGet, "/api/v1/applications/container-id/logs?tail=2")
	if response.Code != http.StatusOK {
		t.Fatalf("logs status = %d, body = %s", response.Code, response.Body.String())
	}
	var logs applicationLogsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &logs); err != nil {
		t.Fatalf("decode logs: %v", err)
	}
	if len(logs.Entries) != 2 || logs.Entries[0] != "first line" || logs.Entries[1] != "second line" {
		t.Fatalf("log entries = %q", logs.Entries)
	}
	assertErrorResponse(t, performRequest(handler, http.MethodGet, "/api/v1/applications/container-id/logs?tail=501"), http.StatusBadRequest, "validation_failed")

	response = performRequest(handler, http.MethodGet, "/api/v1/applications/container-id/logs/stream")
	if response.Code != http.StatusOK {
		t.Fatalf("stream status = %d, body = %s", response.Code, response.Body.String())
	}
	for _, expected := range []string{"Content-Type", "event: ready", "event: log", `data: "first line"`, "event: end"} {
		if expected == "Content-Type" {
			if got := response.Header().Get(expected); got != "text/event-stream" {
				t.Errorf("stream Content-Type = %q", got)
			}
			continue
		}
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("stream does not contain %q: %s", expected, response.Body.String())
		}
	}
}

func TestApplicationPageAndHTMXAction(t *testing.T) {
	client := docker.NewFakeClient(
		docker.Container{ID: "managed-id", Name: "Managed app", Slug: "test", State: "running", Image: "alpine:3.22", Version: "3.22"},
		docker.Container{ID: "external-id", Name: "External app", State: "running", Image: "alpine:3.22", Version: "3.22"},
	)
	handler := newApplicationsTestHandler(t, client)

	response := performRequest(handler, http.MethodGet, "/applications?selected=external-id")
	if response.Code != http.StatusOK {
		t.Fatalf("page status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, expected := range []string{"Managed app", "External app", "Внешний · только просмотр", "applicationLogStream('external-id')", "/api/v1/applications/managed-id/actions/stop"} {
		if !strings.Contains(body, expected) {
			t.Errorf("page does not contain %q", expected)
		}
	}
	if strings.Contains(body, "/api/v1/applications/external-id/actions/stop") {
		t.Fatal("external container has a stop action in the UI")
	}

	request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/applications/managed-id/actions/stop", nil)
	request.Header.Set("HX-Request", "true")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<h1>Приложения</h1>") {
		t.Fatalf("HTMX action status = %d, body = %s", response.Code, response.Body.String())
	}
	var trigger struct {
		Toast struct {
			Message string `json:"message"`
		} `json:"toast"`
	}
	if err := json.Unmarshal([]byte(response.Header().Get("HX-Trigger")), &trigger); err != nil {
		t.Fatalf("decode HX-Trigger: %v", err)
	}
	if trigger.Toast.Message != "Контейнер остановлен" {
		t.Fatalf("toast message = %q", trigger.Toast.Message)
	}
}

func TestReadLogEntriesLimit(t *testing.T) {
	entries, err := readLogEntries(io.LimitReader(strings.NewReader(strings.Repeat("x", maxLogBytes+100)), int64(maxLogBytes+100)))
	if err == nil {
		t.Fatal("oversized log line was accepted")
	}
	if len(entries) != 0 {
		t.Fatalf("entries = %d", len(entries))
	}
}

func TestApplicationLogStreamDisconnectClosesDockerStream(t *testing.T) {
	base := docker.NewFakeClient(docker.Container{ID: "container-id", Name: "container", State: "running"})
	client := &disconnectLogsClient{Client: base, closed: make(chan struct{})}
	httpServer := httptest.NewServer(newApplicationsTestHandler(t, client))
	defer httpServer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, httpServer.URL+"/api/v1/applications/container-id/logs/stream", nil)
	if err != nil {
		t.Fatalf("create stream request: %v", err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		cancel()
		t.Fatalf("open stream: %v", err)
	}
	if _, err := bufio.NewReader(response.Body).ReadString('\n'); err != nil {
		cancel()
		_ = response.Body.Close()
		t.Fatalf("read initial stream event: %v", err)
	}
	cancel()
	_ = response.Body.Close()

	select {
	case <-client.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Docker log stream was not closed after client disconnect")
	}
}

type disconnectLogsClient struct {
	docker.Client
	closed chan struct{}
	once   sync.Once
}

func (client *disconnectLogsClient) Logs(ctx context.Context, id string, options docker.LogOptions) (io.ReadCloser, error) {
	if !options.Follow {
		return client.Client.Logs(ctx, id, options)
	}
	return &disconnectLogStream{ctx: ctx, client: client}, nil
}

type disconnectLogStream struct {
	ctx    context.Context
	client *disconnectLogsClient
}

func (stream *disconnectLogStream) Read([]byte) (int, error) {
	select {
	case <-stream.ctx.Done():
		return 0, stream.ctx.Err()
	case <-stream.client.closed:
		return 0, io.EOF
	}
}

func (stream *disconnectLogStream) Close() error {
	stream.client.once.Do(func() { close(stream.client.closed) })
	return nil
}

func newApplicationsTestHandler(t *testing.T, client docker.Client) http.Handler {
	t.Helper()
	handler, err := NewHandler(Options{
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Applications: apps.NewService(client),
	})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}
	return handler
}
