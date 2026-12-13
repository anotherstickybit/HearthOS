package apps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearthos/internal/docker"
	"hearthos/internal/domain"
	"hearthos/internal/settings"
)

type qbittorrentBootstrapAPI struct {
	mu               sync.Mutex
	password         string
	setPasswordCalls int
	queueCalls       int
}

func (api *qbittorrentBootstrapAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v2/auth/login" {
		_ = r.ParseForm()
		api.mu.Lock()
		valid := r.FormValue("username") == "admin" && r.FormValue("password") == api.password
		api.mu.Unlock()
		if !valid {
			_, _ = io.WriteString(w, "Fails.")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: "authenticated", Path: "/"})
		_, _ = io.WriteString(w, "Ok.")
		return
	}
	cookie, err := r.Cookie("SID")
	if err != nil || cookie.Value != "authenticated" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/api/v2/torrents/info":
		api.mu.Lock()
		api.queueCalls++
		api.mu.Unlock()
		_, _ = io.WriteString(w, "[]")
	case "/api/v2/app/setPreferences":
		_ = r.ParseForm()
		var preferences map[string]string
		if err := json.Unmarshal([]byte(r.FormValue("json")), &preferences); err != nil || preferences["web_ui_password"] == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		api.mu.Lock()
		api.password = preferences["web_ui_password"]
		api.setPasswordCalls++
		api.mu.Unlock()
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (api *qbittorrentBootstrapAPI) counts() (setPassword, queue int) {
	api.mu.Lock()
	defer api.mu.Unlock()
	return api.setPasswordCalls, api.queueCalls
}

func TestQBittorrentInstallBootstrapsIntegration(t *testing.T) {
	client := docker.NewFakeClient()
	compose := &fakeCompose{client: client}
	dataDir := t.TempDir()
	settingsService := newQBittorrentIntegrationSettings(t, dataDir)
	service, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	service.SetIntegrationSettings(settingsService)
	params := testQBittorrentParams(t, dataDir)
	params.WebUIPassword = "new qBittorrent password"
	var api *qbittorrentBootstrapAPI
	compose.afterUp = func() {
		api = startQBittorrentBootstrapAPI(t, params.WebPort, "temporary-password")
	}
	client.SetLogs(QBittorrentSlug+"-id", "A temporary password is provided for this session: temporary-password\n")

	item, err := service.Install(context.Background(), QBittorrentSlug, params)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if item.State != StateInstalled || item.Params.WebUIPassword != "" {
		t.Fatalf("installation = %+v", item)
	}
	setPasswordCalls, queueCalls := api.counts()
	if setPasswordCalls != 1 || queueCalls != 1 {
		t.Fatalf("set password calls = %d, queue calls = %d", setPasswordCalls, queueCalls)
	}
	integration := settingsService.Get().QBittorrent
	expectedURL := "http://127.0.0.1:" + strconv.Itoa(params.WebPort)
	if integration.URL != expectedURL || integration.Username != "admin" || integration.Password != params.WebUIPassword {
		t.Fatalf("integration = %+v", integration)
	}
	if plex := settingsService.Get().Plex; plex.URL != "http://plex.local" || plex.Token != "preserve-plex" {
		t.Fatalf("Plex integration changed: %+v", plex)
	}
	contents, err := os.ReadFile(filepath.Join(dataDir, "apps", QBittorrentSlug, "installation.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(contents), params.WebUIPassword) || strings.Contains(string(contents), "temporary-password") {
		t.Fatal("installation metadata contains a qBittorrent password")
	}
	persisted, err := service.Installation(QBittorrentSlug)
	if err != nil || persisted.Params.WebUIPassword != "" {
		t.Fatalf("persisted installation = %+v, %v", persisted, err)
	}
}

func TestQBittorrentInstallReusesExistingPassword(t *testing.T) {
	client := docker.NewFakeClient()
	compose := &fakeCompose{client: client}
	dataDir := t.TempDir()
	settingsService := newQBittorrentIntegrationSettings(t, dataDir)
	service, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	service.SetIntegrationSettings(settingsService)
	params := testQBittorrentParams(t, dataDir)
	params.WebUIPassword = "existing password"
	var api *qbittorrentBootstrapAPI
	compose.afterUp = func() {
		api = startQBittorrentBootstrapAPI(t, params.WebPort, params.WebUIPassword)
	}

	if _, err := service.Install(context.Background(), QBittorrentSlug, params); err != nil {
		t.Fatalf("install: %v", err)
	}
	setPasswordCalls, queueCalls := api.counts()
	if setPasswordCalls != 0 || queueCalls != 1 {
		t.Fatalf("set password calls = %d, queue calls = %d", setPasswordCalls, queueCalls)
	}
}

func TestQBittorrentInstallRejectsMissingPassword(t *testing.T) {
	client := docker.NewFakeClient()
	compose := &fakeCompose{client: client}
	dataDir := t.TempDir()
	settingsService := newQBittorrentIntegrationSettings(t, dataDir)
	service, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	service.SetIntegrationSettings(settingsService)
	params := testQBittorrentParams(t, dataDir)

	_, err = service.Install(context.Background(), QBittorrentSlug, params)
	if !errors.Is(err, domain.ErrValidation) || compose.count("up") != 0 {
		t.Fatalf("install error = %v, Compose calls = %d", err, compose.count("up"))
	}
}

func TestQBittorrentInstallRejectsUnknownExistingPassword(t *testing.T) {
	client := docker.NewFakeClient()
	compose := &fakeCompose{client: client}
	dataDir := t.TempDir()
	settingsService := newQBittorrentIntegrationSettings(t, dataDir)
	service, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	service.SetIntegrationSettings(settingsService)
	params := testQBittorrentParams(t, dataDir)
	params.WebUIPassword = "wrong password"
	var api *qbittorrentBootstrapAPI
	compose.afterUp = func() {
		api = startQBittorrentBootstrapAPI(t, params.WebPort, "different password")
	}

	item, err := service.Install(context.Background(), QBittorrentSlug, params)
	if !errors.Is(err, domain.ErrForbidden) || item.State != StateFailed {
		t.Fatalf("installation = %+v, error = %v", item, err)
	}
	setPasswordCalls, _ := api.counts()
	if setPasswordCalls != 0 {
		t.Fatalf("set password calls = %d", setPasswordCalls)
	}
	if integration := settingsService.Get().QBittorrent; integration.Password != "" {
		t.Fatal("failed bootstrap changed integration settings")
	}
	if _, inspectErr := client.Inspect(context.Background(), QBittorrentSlug+"-id"); !errors.Is(inspectErr, domain.ErrNotFound) {
		t.Fatalf("container after failed bootstrap: %v", inspectErr)
	}
}

func newQBittorrentIntegrationSettings(t *testing.T, dataDir string) *settings.Service {
	t.Helper()
	service, err := settings.New(dataDir, settings.Values{
		AllowedRoots:    []string{dataDir},
		RefreshInterval: time.Second,
		Plex:            settings.Integration{URL: "http://plex.local", Token: "preserve-plex"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func startQBittorrentBootstrapAPI(t *testing.T, port int, password string) *qbittorrentBootstrapAPI {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	api := &qbittorrentBootstrapAPI{password: password}
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: api}}
	server.Start()
	t.Cleanup(server.Close)
	return api
}
