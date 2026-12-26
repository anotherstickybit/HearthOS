package apps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearthos/internal/docker"
	"hearthos/internal/domain"
)

func TestUpdateRecreatesApplicationAndPersistsImage(t *testing.T) {
	service, compose, client := newInstallTestService(t)
	service.updateHealthTimeout = 100 * time.Millisecond
	service.updatePollInterval = time.Millisecond
	params := testQBittorrentParams(t, service.dataDir)
	if _, err := service.Install(context.Background(), QBittorrentSlug, params); err != nil {
		t.Fatal(err)
	}
	updatedImage := "lscr.io/linuxserver/qbittorrent:5.1.5"
	item, err := service.Update(context.Background(), QBittorrentSlug, updatedImage)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if item.State != StateInstalled || item.Image != updatedImage {
		t.Fatalf("updated installation = %+v", item)
	}
	container, err := client.Inspect(context.Background(), QBittorrentSlug+"-id")
	if err != nil || container.Image != updatedImage {
		t.Fatalf("updated container = %+v, err = %v", container, err)
	}
	contents, err := os.ReadFile(filepath.Join(service.dataDir, "apps", QBittorrentSlug, "compose.yaml"))
	if err != nil || !strings.Contains(string(contents), updatedImage) {
		t.Fatalf("updated Compose = %s, err = %v", contents, err)
	}
	if compose.count("up") != 2 {
		t.Fatalf("Compose up calls = %d, want 2", compose.count("up"))
	}
	if _, err := os.Stat(service.updateBackupPath(QBittorrentSlug)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rollback data was not removed: %v", err)
	}
	restarted, err := NewServiceWithCompose(client, service.dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	persisted, _ := restarted.Installation(QBittorrentSlug)
	if persisted.Image != updatedImage || persisted.State != StateInstalled {
		t.Fatalf("persisted update = %+v", persisted)
	}
}

func TestFailedUpdateRestoresPreviousConfiguration(t *testing.T) {
	for _, test := range []struct {
		name      string
		compose   func(*fakeCompose)
		unhealthy bool
	}{
		{name: "recreate failure", compose: func(compose *fakeCompose) { compose.upErrors = map[int]error{2: errors.New("pull failed")} }},
		{name: "unhealthy container", unhealthy: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := docker.NewFakeClient()
			compose := &fakeCompose{client: client}
			if test.compose != nil {
				test.compose(compose)
			}
			dataDir := t.TempDir()
			service, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
			if err != nil {
				t.Fatal(err)
			}
			service.updateHealthTimeout = 20 * time.Millisecond
			service.updatePollInterval = time.Millisecond
			if _, err := service.Install(context.Background(), QBittorrentSlug, testQBittorrentParams(t, dataDir)); err != nil {
				t.Fatal(err)
			}
			previousCompose, err := os.ReadFile(filepath.Join(dataDir, "apps", QBittorrentSlug, "compose.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if test.unhealthy {
				compose.unhealthyImage = "lscr.io/linuxserver/qbittorrent:5.1.5"
			}
			_, err = service.Update(context.Background(), QBittorrentSlug, "lscr.io/linuxserver/qbittorrent:5.1.5")
			if !errors.Is(err, domain.ErrUnavailable) {
				t.Fatalf("update error = %v, want unavailable", err)
			}
			item, _ := service.Installation(QBittorrentSlug)
			if item.State != StateInstalled || item.Image != QBittorrentImage || !strings.Contains(item.Message, "восстановлена") {
				t.Fatalf("rolled-back installation = %+v", item)
			}
			container, inspectErr := client.Inspect(context.Background(), QBittorrentSlug+"-id")
			if inspectErr != nil || container.Image != QBittorrentImage || container.State != "running" {
				t.Fatalf("rolled-back container = %+v, err = %v", container, inspectErr)
			}
			currentCompose, readErr := os.ReadFile(filepath.Join(dataDir, "apps", QBittorrentSlug, "compose.yaml"))
			if readErr != nil || string(currentCompose) != string(previousCompose) {
				t.Fatalf("Compose rollback differs: %q vs %q, err = %v", currentCompose, previousCompose, readErr)
			}
		})
	}
}

func TestUpdateRejectsOtherImagesAndIncompleteInstallations(t *testing.T) {
	service, compose, _ := newInstallTestService(t)
	if _, err := service.Update(context.Background(), QBittorrentSlug, QBittorrentImage); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("not-installed update error = %v", err)
	}
	if _, err := service.Install(context.Background(), QBittorrentSlug, testQBittorrentParams(t, service.dataDir)); err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{"nginx:latest", "lscr.io/linuxserver/qbittorrent@sha256:abc", "lscr.io/linuxserver/qbittorrent:"} {
		if _, err := service.Update(context.Background(), QBittorrentSlug, image); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("image %q error = %v, want validation", image, err)
		}
	}
	if compose.count("up") != 1 {
		t.Fatalf("invalid updates recreated container: %d up calls", compose.count("up"))
	}
}

func TestInterruptedUpdateRollsBackOnStartup(t *testing.T) {
	service, compose, client := newInstallTestService(t)
	service.updateHealthTimeout = 20 * time.Millisecond
	service.updatePollInterval = time.Millisecond
	service.checkPort = allPortsAvailable
	if _, err := service.Install(context.Background(), PlexSlug, testPlexParams(t, service.dataDir)); err != nil {
		t.Fatal(err)
	}
	current, _ := service.storedInstallation(PlexSlug)
	composePath := filepath.Join(service.dataDir, "apps", PlexSlug, "compose.yaml")
	previous, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.saveUpdateBackup(PlexSlug, updateBackup{Installation: current, Compose: previous}); err != nil {
		t.Fatal(err)
	}
	current.State = StateUpdating
	current.Image = "lscr.io/linuxserver/plex:1.42.2"
	if err := service.saveInstallation(current); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewServiceWithCompose(client, service.dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	item, _ := restarted.Installation(PlexSlug)
	if item.State != StateInstalled || item.Image != PlexImage {
		t.Fatalf("recovered installation = %+v", item)
	}
}
