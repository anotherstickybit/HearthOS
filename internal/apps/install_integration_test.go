//go:build integration

package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	hearthdocker "hearthos/internal/docker"
	"hearthos/internal/domain"
	"hearthos/internal/settings"

	"gopkg.in/yaml.v3"
)

func TestBuiltInApplicationInstallation(t *testing.T) {
	client, err := hearthdocker.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()

	for _, slug := range []string{QBittorrentSlug, PlexSlug} {
		t.Run(slug, func(t *testing.T) {
			if slug == PlexSlug && runtime.GOOS != "linux" {
				t.Skip("Plex uses host networking, which needs a Linux Docker host")
			}
			definition := definitions[slug]
			containers, err := client.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range containers {
				if item.Slug == slug || item.Name == definition.ContainerName || item.Project == definition.Project {
					t.Skipf("%s already exists; refusing to modify a non-test installation", definition.Name)
				}
			}

			dataDir := t.TempDir()
			compose := &integrationCompose{
				label: fmt.Sprintf("stage5-%s-%d", slug, time.Now().UnixNano()),
			}
			service, err := NewServiceWithCompose(client, dataDir, compose, runtime.GOARCH)
			if err != nil {
				t.Fatal(err)
			}
			settingsService, err := settings.New(dataDir, settings.Values{AllowedRoots: []string{dataDir}, RefreshInterval: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			service.SetIntegrationSettings(settingsService)
			params := testQBittorrentParams(t, dataDir)
			params.WebUIPassword = "stage5 integration password"
			if slug == PlexSlug {
				params = testPlexParams(t, dataDir)
			}
			params.PUID = os.Getuid()
			params.PGID = os.Getgid()
			t.Cleanup(func() {
				cleanupContext, stop := context.WithTimeout(context.Background(), time.Minute)
				defer stop()
				_ = service.Uninstall(cleanupContext, slug)
				_ = service.DeleteData(cleanupContext, slug, DeleteDataOptions{Confirmation: slug, Config: true, AppData: true})
			})

			item, err := service.Install(ctx, slug, params)
			if err != nil {
				t.Fatalf("install %s: %v", slug, err)
			}
			if item.State != StateInstalled {
				t.Fatalf("installation state = %s", item.State)
			}
			params.WebPort = item.Params.WebPort
			if slug == QBittorrentSlug {
				integration := settingsService.Get().QBittorrent
				expectedURL := fmt.Sprintf("http://127.0.0.1:%d", params.WebPort)
				if integration.URL != expectedURL || integration.Username != "admin" || integration.Password != params.WebUIPassword {
					t.Fatalf("bootstrapped integration = %+v", integration)
				}
			}
			container, err := service.Details(ctx, definition.ContainerName)
			if err != nil {
				t.Fatal(err)
			}
			if !container.Managed || container.State != "running" || container.Project != definition.Project {
				t.Fatalf("running container = %+v", container)
			}
			assertApplicationWebInterface(t, params.WebPort)

			restarted, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
			if err != nil {
				t.Fatal(err)
			}
			persisted, err := restarted.Installation(slug)
			if err != nil || persisted.State != StateInstalled {
				t.Fatalf("state after restart = %+v, err = %v", persisted, err)
			}
			service = restarted

			targetImage := "lscr.io/linuxserver/qbittorrent:5.1.2"
			if slug == PlexSlug {
				targetImage = "lscr.io/linuxserver/plex:1.42.2"
			}
			updated, err := service.Update(ctx, slug, targetImage)
			if err != nil {
				t.Fatalf("update %s: %v", slug, err)
			}
			if updated.Image != targetImage {
				t.Fatalf("updated image = %q, want %q", updated.Image, targetImage)
			}
			assertApplicationWebInterface(t, params.WebPort)

			compose.failNextUp = true
			if _, err := service.Update(ctx, slug, definition.Image); err == nil {
				t.Fatal("injected update failure unexpectedly succeeded")
			}
			rolledBack, err := service.Installation(slug)
			if err != nil || rolledBack.State != StateInstalled || rolledBack.Image != targetImage {
				t.Fatalf("rollback state = %+v, err = %v", rolledBack, err)
			}
			container, err = service.Details(ctx, definition.ContainerName)
			if err != nil || container.Image != targetImage || container.State != "running" {
				t.Fatalf("rollback container = %+v, err = %v", container, err)
			}
			assertApplicationWebInterface(t, params.WebPort)

			dataPath := params.DownloadPath
			if slug == PlexSlug {
				dataPath = params.MediaPath
			}
			marker := filepath.Join(dataPath, ".hearthos-stage5-preserve")
			if err := os.WriteFile(marker, []byte("preserve"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := service.Uninstall(ctx, slug); err != nil {
				t.Fatalf("uninstall %s: %v", slug, err)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("uninstall did not preserve data: %v", err)
			}
			if _, err := service.Details(ctx, definition.ContainerName); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("container remains after uninstall: %v", err)
			}
			if err := service.DeleteData(ctx, slug, DeleteDataOptions{Confirmation: slug, Config: true, AppData: true}); err != nil {
				t.Fatalf("delete disposable data: %v", err)
			}
		})
	}
}

type integrationCompose struct {
	label      string
	failNextUp bool
}

func (compose *integrationCompose) Up(ctx context.Context, project, file string) error {
	if compose.failNextUp {
		compose.failNextUp = false
		return errors.New("injected recreate failure")
	}
	contents, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var document map[string]any
	if err := yaml.Unmarshal(contents, &document); err != nil {
		return err
	}
	services := document["services"].(map[string]any)
	for _, raw := range services {
		service := raw.(map[string]any)
		labels := service["labels"].(map[string]any)
		labels["com.hearthos.test"] = compose.label
	}
	contents, err = yaml.Marshal(document)
	if err != nil {
		return err
	}
	if err := os.WriteFile(file, contents, 0o600); err != nil {
		return err
	}
	return NewExecCompose().Up(ctx, project, file)
}

func (compose *integrationCompose) Down(ctx context.Context, project, file string) error {
	return NewExecCompose().Down(ctx, project, file)
}

func assertApplicationWebInterface(t *testing.T, port int) {
	t.Helper()
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	client := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(90 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		response, err := client.Get(url)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 500 {
				return
			}
			lastErr = fmt.Errorf("HTTP status %s", response.Status)
		} else {
			lastErr = err
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("application web interface %s did not become ready: %v", url, lastErr)
}
