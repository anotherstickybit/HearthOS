package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/docker"
	"hearthos/internal/domain"
)

func TestBackupRestoresStateAndApplicationsIntoCleanDataDirectory(t *testing.T) {
	source := t.TempDir()
	plexConfig := filepath.Join(t.TempDir(), "plex-config")
	writeTestFile(t, filepath.Join(source, "auth.json"), `{"password_hash":"hash"}`)
	writeTestFile(t, filepath.Join(source, "settings.json"), `{"allowed_roots":["/media"]}`)
	writeTestFile(t, filepath.Join(source, "media", "imports.json"), `{"records":[]}`)
	writeTestFile(t, filepath.Join(source, "downloads", "large.mkv"), "do not archive")
	for _, slug := range []string{apps.QBittorrentSlug, apps.PlexSlug} {
		params := apps.InstallParams{WebPort: 15080, PUID: 1000, PGID: 1000}
		if slug == apps.QBittorrentSlug {
			params.DownloadPath = filepath.Join(source, "downloads")
		} else {
			params.WebPort = 32400
			params.ConfigPath = plexConfig
			params.TranscodePath = filepath.Join(source, "apps", "plex", "transcode")
			params.MediaPath = "/media"
		}
		installation := apps.Installation{Slug: slug, State: apps.StateInstalled, Image: slug + ":test", Project: "hearthos-" + slug, Params: params, UpdatedAt: time.Now().UTC()}
		contents, err := json.Marshal(installation)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(source, "apps", slug, "installation.json"), string(contents))
		writeTestFile(t, filepath.Join(source, "apps", slug, "compose.yaml"), "services:\n  "+slug+":\n    image: "+slug+":test\n    volumes:\n      - "+params.ConfigPath+":/config\n      - "+params.TranscodePath+":/transcode\n")
	}
	writeTestFile(t, filepath.Join(source, "apps", apps.QBittorrentSlug, "config", "qBittorrent.conf"), "qbittorrent-config")
	writeTestFile(t, filepath.Join(plexConfig, "Preferences.xml"), "plex-config")
	applicationService, err := apps.NewServiceWithCompose(nil, source, nil, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewService(source, applicationService)
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }
	created, err := service.Create(context.Background())
	if err != nil {
		t.Fatalf("create backup: %v", err)
	}
	if created.Files != 9 {
		t.Fatalf("backup file count = %d, want 9", created.Files)
	}
	archivePath := filepath.Join(source, "backups", created.Name)
	manifest, err := readManifest(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range manifest.Files {
		if strings.Contains(entry.Path, "downloads") || strings.Contains(entry.Path, "large.mkv") {
			t.Fatalf("backup contains downloads: %+v", entry)
		}
	}

	target := filepath.Join(t.TempDir(), "fresh-data")
	targetService, err := NewService(target, nil)
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "backups", created.Name), contents, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := targetService.Restore(context.Background(), created.ID); err != nil {
		t.Fatalf("restore backup: %v", err)
	}
	for relative, expected := range map[string]string{
		"auth.json":          `{"password_hash":"hash"}`,
		"settings.json":      `{"allowed_roots":["/media"]}`,
		"media/imports.json": `{"records":[]}`,
		"apps/qbittorrent/config/qBittorrent.conf": "qbittorrent-config",
		"apps/plex/config/Preferences.xml":         "plex-config",
	} {
		contents, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(relative)))
		if err != nil || string(contents) != expected {
			t.Errorf("restored %s = %q, err = %v", relative, contents, err)
		}
	}
	if _, err := os.Stat(filepath.Join(target, "downloads", "large.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore unexpectedly created downloads: %v", err)
	}
	restoredApplications, err := apps.NewServiceWithCompose(nil, target, nil, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	plex, err := restoredApplications.Installation(apps.PlexSlug)
	if err != nil {
		t.Fatal(err)
	}
	expectedConfig := filepath.Join(target, "apps", "plex", "config")
	if plex.Params.ConfigPath != expectedConfig || plex.Params.TranscodePath != filepath.Join(target, "apps", "plex", "transcode") {
		t.Fatalf("restored Plex paths = %+v", plex.Params)
	}
	compose, err := os.ReadFile(filepath.Join(target, "apps", "plex", "compose.yaml"))
	if err != nil || !strings.Contains(string(compose), expectedConfig+":/config") || strings.Contains(string(compose), plexConfig) {
		t.Fatalf("restored Compose paths = %s, err = %v", compose, err)
	}
	listed, err := targetService.List()
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("listed backups = %+v, err = %v", listed, err)
	}
}

func TestBackupSnapshotsFilesThatChangeAfterDirectoryDiscovery(t *testing.T) {
	source := filepath.Join(t.TempDir(), "settings.json")
	writeTestFile(t, source, "small")
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	contents := []byte("Plex database grew after the directory was scanned")
	writeTestFile(t, source, string(contents))

	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	manifest := Manifest{Files: []Entry{}}
	if err := addFile(writer, &manifest, source, "state/settings.json", "settings.json", info, t.TempDir()); err != nil {
		t.Fatalf("archive replaced file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(&archive)
	if _, err := reader.Next(); err != nil {
		t.Fatal(err)
	}
	archived, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(archived, contents) {
		t.Fatalf("archived contents = %q, want %q", archived, contents)
	}
	if len(manifest.Files) != 1 || manifest.Files[0].Size != int64(len(contents)) {
		t.Fatalf("manifest files = %+v", manifest.Files)
	}
	expectedHash := fmt.Sprintf("%x", sha256.Sum256(contents))
	if manifest.Files[0].SHA256 != expectedHash {
		t.Fatalf("manifest checksum = %q, want %q", manifest.Files[0].SHA256, expectedHash)
	}
}

func TestRestoreRejectsChecksumMismatchAndTraversal(t *testing.T) {
	dataDir := t.TempDir()
	service, err := NewService(dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dataDir, "settings.json"), "original")
	created, err := service.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(dataDir, "backups", created.Name)
	manifest, err := readManifest(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Files[0].SHA256 = strings.Repeat("0", 64)
	rewriteArchive(t, archivePath, manifest, map[string]string{"state/settings.json": "tampered"})
	if err := service.Restore(context.Background(), created.ID); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("checksum mismatch error = %v", err)
	}
	contents, err := os.ReadFile(filepath.Join(dataDir, "settings.json"))
	if err != nil || string(contents) != "original" {
		t.Fatalf("failed restore changed state: %q, %v", contents, err)
	}

	manifest.Files[0].SHA256 = ""
	manifest.Files[0].Target = "../escape"
	rewriteArchive(t, archivePath, manifest, map[string]string{"state/settings.json": "tampered"})
	if err := service.Restore(context.Background(), created.ID); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("traversal error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dataDir), "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore escaped data directory: %v", err)
	}
}

func TestRestoreRefusesRunningManagedApplications(t *testing.T) {
	dataDir := t.TempDir()
	client := docker.NewFakeClient(docker.Container{ID: "qbittorrent-id", Name: "hearthos-qbittorrent", Slug: apps.QBittorrentSlug, State: "running"})
	applicationService := apps.NewService(client)
	service, err := NewService(dataDir, applicationService)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dataDir, "settings.json"), "original")
	created, err := service.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Restore(context.Background(), created.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("running application restore error = %v, want conflict", err)
	}
	if err := client.Stop(context.Background(), "qbittorrent-id"); err != nil {
		t.Fatal(err)
	}
	if err := service.Restore(context.Background(), created.ID); err != nil {
		t.Fatalf("stopped application restore: %v", err)
	}
}

func writeTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rewriteArchive(t *testing.T, archivePath string, manifest Manifest, replacements map[string]string) {
	t.Helper()
	file, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	tarReader := tar.NewReader(gzipReader)
	files := map[string]string{}
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		contents, err := io.ReadAll(tarReader)
		if err != nil {
			t.Fatal(err)
		}
		files[header.Name] = string(contents)
	}
	_ = gzipReader.Close()
	_ = file.Close()
	for name, contents := range replacements {
		files[name] = contents
	}
	manifestContents, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	files[manifestPath] = string(manifestContents)
	output, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gzipWriter := gzip.NewWriter(output)
	tarWriter := tar.NewWriter(gzipWriter)
	for name, contents := range files {
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(contents))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
}
