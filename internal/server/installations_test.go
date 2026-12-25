package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hearthos/internal/apps"
	"hearthos/internal/docker"
)

type serverFakeCompose struct {
	client *docker.FakeClient
}

func (compose *serverFakeCompose) Up(_ context.Context, project, _ string) error {
	slug := strings.TrimPrefix(project, "hearthos-")
	compose.client.PutContainer(docker.Container{ID: slug + "-id", Name: project, Slug: slug, Project: project, State: "running"})
	return nil
}

func (compose *serverFakeCompose) Down(_ context.Context, project, _ string) error {
	return compose.client.Remove(context.Background(), strings.TrimPrefix(project, "hearthos-")+"-id")
}

func TestInstallationAPIAndForms(t *testing.T) {
	client := docker.NewFakeClient()
	service, err := apps.NewServiceWithCompose(client, t.TempDir(), &serverFakeCompose{client: client}, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Applications: service})
	if err != nil {
		t.Fatal(err)
	}

	response := performRequest(handler, http.MethodGet, "/applications?setup=plex")
	for _, expected := range []string{"id=\"setup-qbittorrent\"", "id=\"setup-plex\"", "lscr.io/linuxserver/qbittorrent:5.1.4", "lscr.io/linuxserver/plex:1.42.1", "Plex claim token", "name=\"webui_password\""} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("setup page does not contain %q", expected)
		}
	}
	for _, removed := range []string{"name=\"discovery_port\"", "name=\"dlna_port\""} {
		if strings.Contains(response.Body.String(), removed) {
			t.Errorf("setup page still contains %q", removed)
		}
	}

	params := apps.InstallParams{
		WebPort:       serverFreePort(t),
		TorrentPort:   serverFreePort(t),
		PUID:          1000,
		PGID:          1000,
		DownloadPath:  filepath.Join(serviceDataDir(t, service), "downloads"),
		ClaimToken:    "do-not-return",
		WebUIPassword: "do-not-return-qbittorrent",
	}
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/installations/qbittorrent", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("install status = %d, body = %s", response.Code, response.Body.String())
	}
	for _, secret := range []string{params.ClaimToken, params.WebUIPassword} {
		if strings.Contains(response.Body.String(), secret) {
			t.Fatal("API response leaked an installation secret")
		}
	}

	response = performRequest(handler, http.MethodGet, "/api/v1/installations/qbittorrent")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"state":"installed"`) {
		t.Fatalf("installation status = %d, body = %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), params.WebUIPassword) {
		t.Fatal("installation status leaked the qBittorrent password")
	}
	marker := filepath.Join(params.DownloadPath, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	response = performRequest(handler, http.MethodPost, "/api/v1/installations/qbittorrent/uninstall")
	if response.Code != http.StatusOK {
		t.Fatalf("uninstall status = %d, body = %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("uninstall removed download: %v", err)
	}

	form := url.Values{"confirmation": {"qbittorrent"}, "app_data": {"true"}}
	request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/installations/qbittorrent/data/delete", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("HX-Trigger") == "" {
		t.Fatalf("data deletion status = %d, body = %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(params.DownloadPath); !os.IsNotExist(err) {
		t.Fatalf("confirmed data deletion did not remove downloads: %v", err)
	}
}

func TestInstallationHTMXValidationIsReadable(t *testing.T) {
	client := docker.NewFakeClient()
	service, err := apps.NewServiceWithCompose(client, t.TempDir(), &serverFakeCompose{client: client}, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Applications: service})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"web_port":      {"not-a-number"},
		"torrent_port":  {"6881"},
		"puid":          {"1000"},
		"pgid":          {"1000"},
		"download_path": {filepath.Join(t.TempDir(), "downloads")},
	}
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/installations/qbittorrent", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Поле web_port должно быть целым числом") {
		t.Fatalf("validation status = %d, body = %s", response.Code, response.Body.String())
	}

	assertErrorResponse(t, performRequest(handler, http.MethodPost, "/api/v1/installations/unknown"), http.StatusNotFound, "not_found")
}

func serverFreePort(t *testing.T) int {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	port := listener.Addr().(*net.TCPAddr).Port
	udp, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err == nil {
		_ = udp.Close()
	}
	return port
}

func serviceDataDir(t *testing.T, service *apps.Service) string {
	t.Helper()
	params, err := service.Defaults(apps.QBittorrentSlug)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(params.DownloadPath)
}

func TestFormatApplicationPortsDeduplicatesAddressFamilies(t *testing.T) {
	ports := []docker.Port{
		{Private: 8080, Public: 15080, Protocol: "tcp", IP: "0.0.0.0"},
		{Private: 8080, Public: 15080, Protocol: "tcp", IP: "::"},
		{Private: 6881, Public: 56881, Protocol: "udp", IP: "0.0.0.0"},
	}
	if got := formatApplicationPorts(ports); got != "15080→8080/tcp, 56881→6881/udp" {
		t.Fatalf("formatted ports = %q", got)
	}
}

func TestInstallationToastEscapesUnicode(t *testing.T) {
	response := httptest.NewRecorder()
	setToastHeader(response, "qBittorrent установлен и запущен", "success")
	header := response.Header().Get("HX-Trigger")
	if strings.Contains(header, "установлен") || !strings.Contains(header, `\u0443`) {
		t.Fatalf("HX-Trigger is not ASCII escaped: %q", header)
	}
}
