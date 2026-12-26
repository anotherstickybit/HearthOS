package apps

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hearthos/internal/docker"
	"hearthos/internal/domain"
)

type fakeCompose struct {
	mu             sync.Mutex
	calls          []string
	upErr          error
	upErrors       map[int]error
	downErr        error
	client         *docker.FakeClient
	upState        string
	upHealth       string
	unhealthyImage string
	noCreate       bool
	afterUp        func()
}

func (compose *fakeCompose) Up(_ context.Context, project, file string) error {
	compose.mu.Lock()
	compose.calls = append(compose.calls, "up "+project+" "+file)
	call := len(compose.calls)
	compose.mu.Unlock()
	if compose.upErr != nil {
		return compose.upErr
	}
	if err := compose.upErrors[call]; err != nil {
		return err
	}
	if compose.noCreate {
		return nil
	}
	slug := strings.TrimPrefix(project, "hearthos-")
	state := compose.upState
	if state == "" {
		state = "running"
	}
	image := definitions[slug].Image
	contents, err := os.ReadFile(file)
	if err == nil {
		for line := range strings.SplitSeq(string(contents), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "image:") {
				image = strings.TrimSpace(strings.TrimPrefix(line, "image:"))
				break
			}
		}
	}
	health := compose.upHealth
	if compose.unhealthyImage != "" && image == compose.unhealthyImage {
		health = "unhealthy"
	}
	compose.client.PutContainer(docker.Container{
		ID:      slug + "-id",
		Name:    project,
		Slug:    slug,
		Project: project,
		State:   state,
		Health:  health,
		Image:   image,
	})
	if compose.afterUp != nil {
		compose.afterUp()
	}
	return nil
}

func (compose *fakeCompose) Down(_ context.Context, project, file string) error {
	compose.mu.Lock()
	compose.calls = append(compose.calls, "down "+project+" "+file)
	compose.mu.Unlock()
	if compose.downErr != nil {
		return compose.downErr
	}
	_ = compose.client.Remove(context.Background(), strings.TrimPrefix(project, "hearthos-")+"-id")
	return nil
}

func (compose *fakeCompose) count(action string) int {
	compose.mu.Lock()
	defer compose.mu.Unlock()
	count := 0
	for _, call := range compose.calls {
		if strings.HasPrefix(call, action+" ") {
			count++
		}
	}
	return count
}

func TestQBittorrentInstallRestartUninstallAndDeleteData(t *testing.T) {
	client := docker.NewFakeClient()
	compose := &fakeCompose{client: client}
	dataDir := t.TempDir()
	service, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	params := testQBittorrentParams(t, dataDir)
	item, err := service.Install(context.Background(), QBittorrentSlug, params)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if item.State != StateInstalled || item.Image != QBittorrentImage {
		t.Fatalf("installation = %+v", item)
	}
	if _, err := service.Install(context.Background(), QBittorrentSlug, params); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("repeat install error = %v, want conflict", err)
	}

	composePath := filepath.Join(dataDir, "apps", QBittorrentSlug, "compose.yaml")
	contents, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{QBittorrentImage, "com.hearthos.app: qbittorrent", "container_name: hearthos-qbittorrent", params.DownloadPath + ":" + params.DownloadPath, strconv.Itoa(params.WebPort) + ":8080/tcp"} {
		if !strings.Contains(string(contents), expected) {
			t.Errorf("Compose file does not contain %q:\n%s", expected, contents)
		}
	}

	restarted, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := restarted.Installation(QBittorrentSlug)
	if err != nil || persisted.State != StateInstalled || persisted.Params.DownloadPath != params.DownloadPath {
		t.Fatalf("persisted installation = %+v, err = %v", persisted, err)
	}

	marker := filepath.Join(params.DownloadPath, "keep.mkv")
	if err := os.WriteFile(marker, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	configMarker := filepath.Join(dataDir, "apps", QBittorrentSlug, "config", "qBittorrent.conf")
	if err := os.MkdirAll(filepath.Dir(configMarker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configMarker, []byte("config"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Action(context.Background(), QBittorrentSlug+"-id", ActionRemove); err != nil {
		t.Fatalf("uninstall through action: %v", err)
	}
	for _, path := range []string{marker, configMarker, composePath} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("normal uninstall did not preserve %s: %v", path, err)
		}
	}
	if _, err := restarted.Details(context.Background(), QBittorrentSlug+"-id"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("container after uninstall: %v", err)
	}
	if err := restarted.DeleteData(context.Background(), QBittorrentSlug, DeleteDataOptions{Confirmation: "wrong", AppData: true}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("wrong confirmation error = %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("wrong confirmation removed data")
	}
	if err := restarted.DeleteData(context.Background(), QBittorrentSlug, DeleteDataOptions{Confirmation: QBittorrentSlug, AppData: true}); err != nil {
		t.Fatalf("delete downloads: %v", err)
	}
	if _, err := os.Stat(params.DownloadPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("downloads still exist: %v", err)
	}
	if _, err := os.Stat(configMarker); err != nil {
		t.Fatal("data-only deletion removed config")
	}
	if err := restarted.DeleteData(context.Background(), QBittorrentSlug, DeleteDataOptions{Confirmation: QBittorrentSlug, Config: true}); err != nil {
		t.Fatalf("delete config: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(composePath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("app config directory still exists: %v", err)
	}
}

func TestPlexInstallRedactsClaimAndDeletesCustomPaths(t *testing.T) {
	client := docker.NewFakeClient()
	compose := &fakeCompose{client: client}
	dataDir := t.TempDir()
	service, err := NewServiceWithCompose(client, dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	service.checkPort = allPortsAvailable
	params := testPlexParams(t, dataDir)
	params.ClaimToken = "secret-claim"
	item, err := service.Install(context.Background(), PlexSlug, params)
	if err != nil {
		t.Fatalf("install Plex: %v", err)
	}
	if item.Params.ClaimToken != "" {
		t.Fatal("install response leaked claim token")
	}
	persisted, _ := service.Installation(PlexSlug)
	if persisted.Params.ClaimToken != "" {
		t.Fatal("installation response leaked claim token")
	}
	contents, err := os.ReadFile(filepath.Join(dataDir, "apps", PlexSlug, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{PlexImage, "network_mode: host", "PLEX_CLAIM: secret-claim", params.ConfigPath + ":/config", params.TranscodePath + ":/transcode", params.MediaPath + ":" + params.MediaPath + ":ro"} {
		if !strings.Contains(string(contents), expected) {
			t.Errorf("Plex Compose file does not contain %q", expected)
		}
	}
	if strings.Contains(string(contents), "ports:") {
		t.Error("Plex Compose file publishes ports in host network mode")
	}
	if err := service.Uninstall(context.Background(), PlexSlug); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteData(context.Background(), PlexSlug, DeleteDataOptions{Confirmation: PlexSlug, Config: true, AppData: true}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{params.ConfigPath, params.TranscodePath, params.MediaPath, filepath.Join(dataDir, "apps", PlexSlug)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("confirmed deletion left %s: %v", path, err)
		}
	}
}

func TestPlexHostNetworkPorts(t *testing.T) {
	t.Run("custom web port", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		service.checkPort = allPortsAvailable
		params := testPlexParams(t, service.dataDir)
		params.WebPort = 32500
		if _, err := service.Install(context.Background(), PlexSlug, params); !errors.Is(err, domain.ErrValidation) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})

	t.Run("occupied port", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		service.checkPort = func(_ context.Context, port int, _ string) error {
			if port == PlexPort {
				return errors.New("address already in use")
			}
			return nil
		}
		if _, err := service.Install(context.Background(), PlexSlug, testPlexParams(t, service.dataDir)); !errors.Is(err, domain.ErrConflict) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})

	t.Run("reinstall drops legacy bridge ports", func(t *testing.T) {
		service, _, _ := newInstallTestService(t)
		service.checkPort = allPortsAvailable
		params := testPlexParams(t, service.dataDir)
		params.WebPort, params.DiscoveryPort, params.DLNAPort = PlexPort, 32410, 32469
		item, err := service.Install(context.Background(), PlexSlug, params)
		if err != nil {
			t.Fatal(err)
		}
		if item.Params.WebPort != PlexPort || plexUsesBridge(item.Params) || item.Params.DLNAPort != 0 {
			t.Fatalf("params = %+v", item.Params)
		}
	})
}

func TestPlexUpdateKeepsLegacyBridgeNetwork(t *testing.T) {
	service, _, client := newInstallTestService(t)
	params := testPlexParams(t, service.dataDir)
	params.WebPort, params.DiscoveryPort, params.DLNAPort = 32500, 32510, 32569
	definition := definitions[PlexSlug]
	if err := service.saveInstallation(Installation{Slug: PlexSlug, State: StateInstalled, Image: PlexImage, Project: definition.Project, Params: params}); err != nil {
		t.Fatal(err)
	}
	composePath := filepath.Join(service.appDir(PlexSlug), "compose.yaml")
	if err := os.WriteFile(composePath, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client.PutContainer(docker.Container{ID: "plex-id", Name: definition.ContainerName, Slug: PlexSlug, Project: definition.Project, State: "running", Image: PlexImage})
	if _, err := service.Update(context.Background(), PlexSlug, "lscr.io/linuxserver/plex:1.42.2"); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "32500:32400/tcp") || strings.Contains(string(contents), "network_mode") {
		t.Fatalf("update changed the legacy network:\n%s", contents)
	}
}

func allPortsAvailable(context.Context, int, string) error { return nil }

func TestInstallValidationAndImageFailures(t *testing.T) {
	t.Run("relative path", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		params := testQBittorrentParams(t, service.dataDir)
		params.DownloadPath = "../../outside"
		_, err := service.Install(context.Background(), QBittorrentSlug, params)
		if !errors.Is(err, domain.ErrValidation) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})

	t.Run("occupied port", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		params := testQBittorrentParams(t, service.dataDir)
		listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		params.WebPort = listener.Addr().(*net.TCPAddr).Port
		_, err = service.Install(context.Background(), QBittorrentSlug, params)
		if !errors.Is(err, domain.ErrConflict) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})

	t.Run("duplicate port", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		params := testQBittorrentParams(t, service.dataDir)
		params.TorrentPort = params.WebPort
		_, err := service.Install(context.Background(), QBittorrentSlug, params)
		if !errors.Is(err, domain.ErrValidation) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})

	t.Run("ARM64 unavailable", func(t *testing.T) {
		service, compose, client := newInstallTestService(t)
		client.SetImagePlatforms(QBittorrentImage, "amd64")
		_, err := service.Install(context.Background(), QBittorrentSlug, testQBittorrentParams(t, service.dataDir))
		if !errors.Is(err, domain.ErrUnavailable) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
		item, _ := service.Installation(QBittorrentSlug)
		if item.State != StateFailed || !strings.Contains(item.Message, "Linux/arm64") {
			t.Fatalf("failed state = %+v", item)
		}
	})

	t.Run("registry failure", func(t *testing.T) {
		service, compose, client := newInstallTestService(t)
		client.SetImageError(QBittorrentImage, errors.New("registry offline"))
		_, err := service.Install(context.Background(), QBittorrentSlug, testQBittorrentParams(t, service.dataDir))
		if !errors.Is(err, domain.ErrUnavailable) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})
}

func TestInstallFailuresCleanupPartialProjects(t *testing.T) {
	for _, test := range []struct {
		name     string
		upErr    error
		upState  string
		noCreate bool
	}{
		{name: "pull failure", upErr: errors.New("pull denied"), noCreate: true},
		{name: "startup failure", upState: "exited"},
		{name: "missing container", noCreate: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, compose, _ := newInstallTestService(t)
			compose.upErr = test.upErr
			compose.upState = test.upState
			compose.noCreate = test.noCreate
			_, err := service.Install(context.Background(), QBittorrentSlug, testQBittorrentParams(t, service.dataDir))
			if !errors.Is(err, domain.ErrUnavailable) && test.upErr != nil {
				t.Fatalf("error = %v, want unavailable", err)
			}
			if err == nil || compose.count("down") != 1 {
				t.Fatalf("error = %v, down calls = %d", err, compose.count("down"))
			}
			item, _ := service.Installation(QBittorrentSlug)
			if item.State != StateFailed {
				t.Fatalf("state = %s", item.State)
			}
		})
	}
}

func TestReservedPortsAndExternalProjectProtection(t *testing.T) {
	service, compose, client := newInstallTestService(t)
	service.checkPort = allPortsAvailable
	params := testQBittorrentParams(t, service.dataDir)
	params.WebPort = PlexPort
	if _, err := service.Install(context.Background(), QBittorrentSlug, params); err != nil {
		t.Fatal(err)
	}
	plexParams := testPlexParams(t, service.dataDir)
	if _, err := service.Install(context.Background(), PlexSlug, plexParams); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("reserved port error = %v", err)
	}

	client.PutContainer(docker.Container{ID: "external-id", Name: "external", Project: "hearthos-qbittorrent", State: "running"})
	downBefore := compose.count("down")
	if err := service.Uninstall(context.Background(), QBittorrentSlug); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("external project uninstall error = %v", err)
	}
	if compose.count("down") != downBefore {
		t.Fatal("Compose down ran for project containing external container")
	}
}

func TestInterruptedInstallationRecovery(t *testing.T) {
	service, compose, client := newInstallTestService(t)
	params := testQBittorrentParams(t, service.dataDir)
	item := Installation{Slug: QBittorrentSlug, State: StateInstalling, Image: QBittorrentImage, Project: "hearthos-qbittorrent", Params: params}
	if err := service.saveInstallation(item); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(service.appDir(QBittorrentSlug), "compose.yaml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client.PutContainer(docker.Container{ID: "qbittorrent-id", Name: "hearthos-qbittorrent", Slug: QBittorrentSlug, Project: "hearthos-qbittorrent", State: "running"})
	restarted, err := NewServiceWithCompose(client, service.dataDir, compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if compose.count("down") != 1 {
		t.Fatalf("recovery down calls = %d", compose.count("down"))
	}
	recovered, _ := restarted.Installation(QBittorrentSlug)
	if recovered.State != StateFailed || !strings.Contains(recovered.Message, "перезапуском") {
		t.Fatalf("recovered state = %+v", recovered)
	}
}

func newInstallTestService(t *testing.T) (*Service, *fakeCompose, *docker.FakeClient) {
	t.Helper()
	client := docker.NewFakeClient()
	compose := &fakeCompose{client: client}
	service, err := NewServiceWithCompose(client, t.TempDir(), compose, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	return service, compose, client
}

func testQBittorrentParams(t *testing.T, dataDir string) InstallParams {
	t.Helper()
	return InstallParams{
		WebPort:      freePort(t, "tcp"),
		TorrentPort:  freePort(t, "tcp"),
		PUID:         1000,
		PGID:         1000,
		DownloadPath: filepath.Join(dataDir, "downloads"),
	}
}

func testPlexParams(t *testing.T, dataDir string) InstallParams {
	t.Helper()
	return InstallParams{
		PUID:          1000,
		PGID:          1000,
		ConfigPath:    filepath.Join(dataDir, "plex-config"),
		TranscodePath: filepath.Join(dataDir, "plex-transcode"),
		MediaPath:     filepath.Join(dataDir, "media"),
	}
}

func freePort(t *testing.T, protocol string) int {
	t.Helper()
	if protocol == "udp" {
		listener, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		return listener.LocalAddr().(*net.UDPAddr).Port
	}
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().(*net.TCPAddr).Port
}

func TestExecComposeUsesExplicitArguments(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("shell unavailable")
	}
	directory := t.TempDir()
	output := filepath.Join(directory, "args")
	script := filepath.Join(directory, "docker")
	contents := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" > %q\n", output)
	if err := os.WriteFile(script, []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
	compose := &ExecCompose{dockerBinary: script}
	if err := compose.Up(context.Background(), "hearthos-qbittorrent", "/data/apps/qbittorrent/compose.yaml"); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	want := "compose\n-p\nhearthos-qbittorrent\n-f\n/data/apps/qbittorrent/compose.yaml\nup\n-d\n--remove-orphans\n"
	if string(args) != want {
		t.Fatalf("arguments = %q, want %q", args, want)
	}
}

func TestComposeUsesHostPathsInDockerMode(t *testing.T) {
	service, _, _ := newInstallTestService(t)
	service.SetHostPaths("/host/project/data", "/host/project/testdata/media")
	params := testQBittorrentParams(t, service.dataDir)
	contents, err := service.renderCompose(definitions[QBittorrentSlug], params)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "/host/project/data/downloads:"+params.DownloadPath) {
		t.Fatalf("Compose file does not use host download path:\n%s", contents)
	}
	if strings.Contains(string(contents), service.dataDir+":") {
		t.Fatalf("Compose file leaked container-local data path:\n%s", contents)
	}

	plexParams := testPlexParams(t, service.dataDir)
	plexParams.MediaPath = "/testdata/media/library"
	contents, err = service.renderCompose(definitions[PlexSlug], plexParams)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "/host/project/testdata/media/library:/testdata/media/library:ro") {
		t.Fatalf("Compose file does not use host media path:\n%s", contents)
	}
}

func TestInstallRejectsDataPathsOverlappingConfiguration(t *testing.T) {
	t.Run("downloads inside app config", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		params := testQBittorrentParams(t, service.dataDir)
		params.DownloadPath = filepath.Join(service.appDir(QBittorrentSlug), "downloads")
		_, err := service.Install(context.Background(), QBittorrentSlug, params)
		if !errors.Is(err, domain.ErrValidation) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})

	t.Run("data parent contains HearthOS", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		params := testQBittorrentParams(t, service.dataDir)
		params.DownloadPath = filepath.Dir(service.dataDir)
		_, err := service.Install(context.Background(), QBittorrentSlug, params)
		if !errors.Is(err, domain.ErrValidation) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})

	t.Run("Plex media contains config", func(t *testing.T) {
		service, compose, _ := newInstallTestService(t)
		params := testPlexParams(t, service.dataDir)
		params.ConfigPath = filepath.Join(params.MediaPath, "config")
		_, err := service.Install(context.Background(), PlexSlug, params)
		if !errors.Is(err, domain.ErrValidation) || compose.count("up") != 0 {
			t.Fatalf("error = %v, up calls = %d", err, compose.count("up"))
		}
	})
}

func TestConfigDeletionRejectsUnsafePersistedLayout(t *testing.T) {
	service, _, _ := newInstallTestService(t)
	params := testQBittorrentParams(t, service.dataDir)
	params.DownloadPath = filepath.Join(service.appDir(QBittorrentSlug), "downloads")
	if err := os.MkdirAll(params.DownloadPath, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(params.DownloadPath, "keep.mkv")
	if err := os.WriteFile(marker, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	item := Installation{Slug: QBittorrentSlug, State: StateNotInstalled, Project: "hearthos-qbittorrent", Params: params}
	if err := service.saveInstallation(item); err != nil {
		t.Fatal(err)
	}
	err := service.DeleteData(context.Background(), QBittorrentSlug, DeleteDataOptions{Confirmation: QBittorrentSlug, Config: true})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unsafe config deletion error = %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("unsafe config deletion removed media: %v", err)
	}
}
