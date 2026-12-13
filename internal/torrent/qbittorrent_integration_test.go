//go:build integration

package torrent

import (
	"context"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/pbkdf2"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestQBittorrentWebAPI(t *testing.T) {
	t.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	suffix := time.Now().UnixNano()
	password := "stage7 integration password"
	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "qBittorrent.conf")
	if err := os.WriteFile(configPath, []byte(qbittorrentTestConfig(t, password)), 0o600); err != nil {
		t.Fatal(err)
	}
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{ContainerRequest: testcontainers.ContainerRequest{
		Image:        "lscr.io/linuxserver/qbittorrent:5.1.4",
		Name:         fmt.Sprintf("hearthos-stage7-qbittorrent-%d", suffix),
		Labels:       map[string]string{"com.hearthos.test": fmt.Sprintf("stage7-qbittorrent-%d", suffix)},
		Env:          map[string]string{"PUID": "0", "PGID": "0", "WEBUI_PORT": "8080", "TZ": "UTC"},
		ExposedPorts: []string{"8080/tcp"},
		Files:        []testcontainers.ContainerFile{{HostFilePath: configPath, ContainerFilePath: "/config/qBittorrent/qBittorrent.conf", FileMode: 0o600}},
		WaitingFor:   wait.ForListeningPort("8080/tcp").WithStartupTimeout(2 * time.Minute),
	}, Started: true})
	if err != nil {
		t.Fatalf("start qBittorrent: %v", err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if err := container.Terminate(cleanup); err != nil {
			t.Errorf("terminate qBittorrent: %v", err)
		}
	}()
	endpoint, err := container.PortEndpoint(ctx, "8080/tcp", "http")
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewQBittorrent(Config{URL: endpoint, Username: "admin", Password: password})
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	magnet := "magnet:?xt=urn:btih:" + hash + "&dn=HearthOS+integration+metadata"
	var addErr error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		addErr = client.AddMagnet(ctx, magnet, AddOptions{Category: "movies"})
		if addErr == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if addErr != nil {
		t.Fatalf("add magnet: %v", addErr)
	}
	var found bool
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		items, err := client.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if strings.EqualFold(item.Hash, hash) {
				found = true
				if item.Category != "movies" {
					t.Fatalf("category = %q", item.Category)
				}
			}
		}
		if found {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !found {
		t.Fatal("added magnet did not appear in qBittorrent")
	}
	if err := client.Pause(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if err := client.Resume(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSpeedLimits(ctx, 1024, 2048); err != nil {
		t.Fatal(err)
	}
	info, err := client.TransferInfo(ctx)
	if err != nil || info.DownloadRateLimit != 1024 || info.UploadRateLimit != 2048 {
		t.Fatalf("transfer info = %+v, %v", info, err)
	}
	if err := client.Remove(ctx, hash, false); err != nil {
		t.Fatal(err)
	}
	updatedPassword := password + " updated"
	if err := client.SetWebUIPassword(ctx, updatedPassword); err != nil {
		t.Fatal(err)
	}
	updatedClient, err := NewQBittorrent(Config{URL: endpoint, Username: "admin", Password: updatedPassword})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := updatedClient.List(ctx); err != nil {
		t.Fatalf("list with updated WebUI password: %v", err)
	}
}

func qbittorrentTestConfig(t *testing.T, password string) string {
	t.Helper()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		t.Fatal(err)
	}
	hash := pbkdf2.Key([]byte(password), salt, 100000, 64, sha512.New)
	return "[LegalNotice]\nAccepted=true\n\n[Preferences]\nWebUI\\Password_PBKDF2=\"@ByteArray(" + base64.StdEncoding.EncodeToString(salt) + ":" + base64.StdEncoding.EncodeToString(hash) + ")\"\n"
}
