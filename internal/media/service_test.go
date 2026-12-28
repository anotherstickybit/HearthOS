package media

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"hearthos/internal/domain"
	"hearthos/internal/plex"
	"hearthos/internal/settings"
	"hearthos/internal/torrent"
)

const testHash = "0123456789abcdef0123456789abcdef01234567"

type mediaFixture struct {
	service  *Service
	torrents *torrent.FakeClient
	plex     *plex.FakeClient
	root     string
	download string
	dataDir  string
}

func newMediaFixture(t *testing.T) mediaFixture {
	t.Helper()
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "media")
	download := filepath.Join(dataDir, "downloads")
	if err := os.MkdirAll(download, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	settingsService, err := settings.New(dataDir, settings.Values{
		AllowedRoots: []string{root}, RefreshInterval: 2 * time.Second,
		QBittorrent: settings.Integration{URL: "http://qbittorrent"},
		Plex:        settings.Integration{URL: "http://plex", Token: "secret"},
		Media:       settings.MediaMapping{MoviesCategory: "movies", MoviesRoot: filepath.Join(root, "movies"), SeriesCategory: "series", SeriesRoot: filepath.Join(root, "series")},
	})
	if err != nil {
		t.Fatal(err)
	}
	torrents := torrent.NewFakeClient()
	plexClient := &plex.FakeClient{Items: []plex.Library{{Key: "1", Title: "Movies", Locations: []string{filepath.Join(canonicalRoot, "movies")}}, {Key: "2", Title: "Series", Locations: []string{filepath.Join(canonicalRoot, "series")}}}}
	service, err := NewService(Options{
		DataDir: dataDir, Settings: settingsService,
		TorrentFactory: func(settings.Integration) (torrent.Client, error) { return torrents, nil },
		PlexFactory:    func(settings.Integration) (plex.Client, error) { return plexClient, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return mediaFixture{service: service, torrents: torrents, plex: plexClient, root: root, download: download, dataDir: dataDir}
}

func (fixture mediaFixture) completed(source string) torrent.Torrent {
	return torrent.Torrent{Hash: testHash, Name: "Sample.Movie", Category: "movies", ContentPath: source, Progress: 1, TotalSize: 100, CompletedAt: time.Now().UTC()}
}

func TestCompletedDownloadImportsScansAndSurvivesRestart(t *testing.T) {
	fixture := newMediaFixture(t)
	source := filepath.Join(fixture.download, "Sample.Movie.mkv")
	contents := []byte("small legal sample video")
	if err := os.WriteFile(source, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	fixture.torrents.Put(fixture.completed(source))
	if err := fixture.service.ProcessOnce(context.Background()); err != nil {
		t.Fatalf("ProcessOnce() = %v", err)
	}
	destination := filepath.Join(fixture.root, "movies", "Sample.Movie.mkv")
	imported, err := os.ReadFile(destination)
	if err != nil || string(imported) != string(contents) {
		t.Fatalf("imported file = %q, %v", imported, err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still exists: %v", err)
	}
	if len(fixture.plex.Scans) != 1 || fixture.plex.Scans[0] != "1" {
		t.Fatalf("Plex scans = %v", fixture.plex.Scans)
	}
	if err := fixture.service.ProcessOnce(context.Background()); err != nil || len(fixture.plex.Scans) != 1 {
		t.Fatalf("idempotent pass: scans = %v, err = %v", fixture.plex.Scans, err)
	}

	restarted, err := NewService(Options{
		DataDir: fixture.dataDir, Settings: fixture.service.settings,
		TorrentFactory: func(settings.Integration) (torrent.Client, error) { return fixture.torrents, nil },
		PlexFactory:    func(settings.Integration) (plex.Client, error) { return fixture.plex, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.ProcessOnce(context.Background()); err != nil || len(fixture.plex.Scans) != 1 {
		t.Fatalf("restart pass: scans = %v, err = %v", fixture.plex.Scans, err)
	}
	records := restarted.Imports()
	if len(records) != 1 || records[0].State != ImportImported || records[0].ScannedAt.IsZero() {
		t.Fatalf("records = %+v", records)
	}
}

func TestAddFileAndMagnetUseCategoryRootAsSavePath(t *testing.T) {
	fixture := newMediaFixture(t)
	moviesRoot := filepath.Join(fixture.root, "movies")
	seriesRoot := filepath.Join(fixture.root, "series")

	if err := fixture.service.AddFile(context.Background(), "Sample.Movie.torrent", strings.NewReader("torrent-data"), "movies"); err != nil {
		t.Fatalf("AddFile() = %v", err)
	}
	if err := fixture.service.AddMagnet(context.Background(), "magnet:?xt=urn:btih:"+testHash, "series"); err != nil {
		t.Fatalf("AddMagnet() = %v", err)
	}

	items, err := fixture.torrents.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byCategory := map[string]string{}
	for _, item := range items {
		byCategory[item.Category] = item.SavePath
	}
	if byCategory["movies"] != moviesRoot {
		t.Fatalf("movies save path = %q, want %q", byCategory["movies"], moviesRoot)
	}
	if byCategory["series"] != seriesRoot {
		t.Fatalf("series save path = %q, want %q", byCategory["series"], seriesRoot)
	}
}

func TestDownloadAlreadyInLibraryIsMarkedImportedWithoutMove(t *testing.T) {
	fixture := newMediaFixture(t)
	movieDir := filepath.Join(fixture.root, "movies")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(movieDir, "Sample.Movie.mkv")
	contents := []byte("small legal sample video")
	if err := os.WriteFile(source, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	completed := fixture.completed(source)
	completed.SavePath = movieDir
	fixture.torrents.Put(completed)

	if err := fixture.service.ProcessOnce(context.Background()); err != nil {
		t.Fatalf("ProcessOnce() = %v", err)
	}
	if kept, err := os.ReadFile(source); err != nil || string(kept) != string(contents) {
		t.Fatalf("library file = %q, %v", kept, err)
	}
	if len(fixture.plex.Scans) != 1 || fixture.plex.Scans[0] != "1" {
		t.Fatalf("Plex scans = %v", fixture.plex.Scans)
	}
	records := fixture.service.Imports()
	if len(records) != 1 || records[0].State != ImportImported || records[0].ScannedAt.IsZero() {
		t.Fatalf("records = %+v", records)
	}
	if err := fixture.service.ProcessOnce(context.Background()); err != nil || len(fixture.plex.Scans) != 1 {
		t.Fatalf("idempotent pass: scans = %v, err = %v", fixture.plex.Scans, err)
	}
}

func TestRestartRecoversCompletedRenameWithoutDuplicate(t *testing.T) {
	fixture := newMediaFixture(t)
	source := filepath.Join(fixture.download, "Recovered.mkv")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := fingerprintPath(source)
	if err != nil {
		t.Fatal(err)
	}
	root, err := fixture.service.mediaRoot(filepath.Join(fixture.root, "movies"))
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "Recovered.mkv")
	record := ImportRecord{Hash: testHash, Name: "Recovered", Category: "movies", SourcePath: source, DestinationPath: destination, MediaRoot: root, Fingerprint: fingerprint.value, Size: fingerprint.size, Kind: fingerprint.kind, State: Importing, CreatedAt: time.Now().UTC()}
	if err := fixture.service.saveRecord(record); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(source, destination); err != nil {
		t.Fatal(err)
	}
	fixture.torrents.Put(fixture.completed(source))
	if err := fixture.service.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	records := fixture.service.Imports()
	if len(records) != 1 || records[0].ScannedAt.IsZero() || len(fixture.plex.Scans) != 1 {
		t.Fatalf("recovery records = %+v, scans = %v", records, fixture.plex.Scans)
	}
}

func TestDuplicateImportLeavesSourceUntouched(t *testing.T) {
	fixture := newMediaFixture(t)
	source := filepath.Join(fixture.download, "Duplicate.mkv")
	destination := filepath.Join(fixture.root, "movies", "Duplicate.mkv")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture.torrents.Put(fixture.completed(source))
	if err := fixture.service.ProcessOnce(context.Background()); err == nil {
		t.Fatal("expected duplicate import error")
	}
	contents, err := os.ReadFile(source)
	if err != nil || string(contents) != "source" {
		t.Fatalf("source = %q, %v", contents, err)
	}
	records := fixture.service.Imports()
	if len(records) != 1 || records[0].State != ImportFailed || !strings.Contains(records[0].Error, "уже существует") {
		t.Fatalf("records = %+v", records)
	}
}

func TestSymlinkAndRelativeTorrentPathsAreRejected(t *testing.T) {
	fixture := newMediaFixture(t)
	outside := filepath.Join(fixture.dataDir, "outside.mkv")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(fixture.download, "link.mkv")
	if err := os.Symlink(outside, source); err != nil {
		t.Fatal(err)
	}
	fixture.torrents.Put(fixture.completed(source))
	if err := fixture.service.ProcessOnce(context.Background()); err == nil {
		t.Fatal("expected symlink rejection")
	}
	contents, err := os.ReadFile(outside)
	if err != nil || string(contents) != "outside" {
		t.Fatalf("outside file changed: %q, %v", contents, err)
	}

	second := torrent.Torrent{Hash: strings.Repeat("a", 40), Name: "Relative", Category: "movies", ContentPath: "../../outside", Progress: 1}
	fixture.torrents.Put(second)
	if err := fixture.service.ProcessOnce(context.Background()); err == nil {
		t.Fatal("expected relative path rejection")
	}
}

func TestFailedCopyVerificationRemovesStagingAndKeepsSource(t *testing.T) {
	fixture := newMediaFixture(t)
	source := filepath.Join(fixture.download, "Partial.mkv")
	if err := os.WriteFile(source, []byte("source data"), 0o644); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(fixture.root, "movies", "Partial.mkv")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	record := ImportRecord{Hash: testHash, SourcePath: source, DestinationPath: destination, Fingerprint: "incorrect"}
	if err := fixture.service.copyImport(record); err == nil {
		t.Fatal("expected checksum failure")
	}
	contents, err := os.ReadFile(source)
	if err != nil || string(contents) != "source data" {
		t.Fatalf("source = %q, %v", contents, err)
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination exists after failed verification: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(destination), ".hearthos-import-"+testHash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging remains: %v", err)
	}
}

func TestPlexFailureIsVisibleAndRetryOnlyScans(t *testing.T) {
	fixture := newMediaFixture(t)
	fixture.plex.ScanError = errors.New("bad token")
	source := filepath.Join(fixture.download, "Scan.mkv")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture.torrents.Put(fixture.completed(source))
	if err := fixture.service.ProcessOnce(context.Background()); err == nil {
		t.Fatal("expected Plex error")
	}
	record := fixture.service.Imports()[0]
	if record.State != ImportScanFailed || record.Error == "" {
		t.Fatalf("record = %+v", record)
	}
	if _, err := os.Stat(record.DestinationPath); err != nil {
		t.Fatalf("imported destination missing: %v", err)
	}
	fixture.plex.ScanError = nil
	if err := fixture.service.Retry(context.Background(), testHash); err != nil {
		t.Fatal(err)
	}
	if len(fixture.plex.Scans) != 1 || fixture.service.Imports()[0].State != ImportImported {
		t.Fatalf("retry scans = %v, records = %+v", fixture.plex.Scans, fixture.service.Imports())
	}
}

func TestTorrentOutageDoesNotCreateImports(t *testing.T) {
	fixture := newMediaFixture(t)
	fixture.torrents.Err = domain.ErrUnavailable
	if err := fixture.service.ProcessOnce(context.Background()); err == nil {
		t.Fatal("expected outage error")
	}
	if len(fixture.service.Imports()) != 0 {
		t.Fatal("outage created import records")
	}
}

func TestDeleteDataRequiresSeparateHashConfirmation(t *testing.T) {
	fixture := newMediaFixture(t)
	if err := fixture.service.Remove(context.Background(), testHash, "", true); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("error = %v", err)
	}
	if err := fixture.service.Remove(context.Background(), testHash, testHash, true); err != nil {
		t.Fatal(err)
	}
	if !fixture.torrents.DeleteData[testHash] {
		t.Fatal("confirmed deletion did not request data deletion")
	}
}

func TestWorkerBackoffIsBounded(t *testing.T) {
	fixture := newMediaFixture(t)
	fixture.service.interval = time.Second
	if got := fixture.service.backoff(0); got != time.Second {
		t.Fatalf("initial delay = %v", got)
	}
	if got := fixture.service.backoff(3); got != 4*time.Second {
		t.Fatalf("failure delay = %v", got)
	}
	if got := fixture.service.backoff(20); got != time.Minute {
		t.Fatalf("maximum delay = %v", got)
	}
}

func TestVerifiedCopyCommitsDestinationBeforeRemovingSource(t *testing.T) {
	fixture := newMediaFixture(t)
	source := filepath.Join(fixture.download, "Copied.mkv")
	destination := filepath.Join(fixture.root, "movies", "Copied.mkv")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("verified video contents"), 0o644); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := fingerprintPath(source)
	if err != nil {
		t.Fatal(err)
	}
	record := ImportRecord{Hash: testHash, SourcePath: source, DestinationPath: destination, Fingerprint: fingerprint.value, Kind: fingerprint.kind}
	if err := fixture.service.copyImport(record); err != nil {
		t.Fatalf("copyImport() = %v", err)
	}
	contents, err := os.ReadFile(destination)
	if err != nil || string(contents) != "verified video contents" {
		t.Fatalf("destination = %q, %v", contents, err)
	}
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source remains after verified copy: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(destination), ".hearthos-import-"+testHash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging remains after commit: %v", err)
	}
}

func TestMediaRootRejectsExistingSymlinkEscapeBeforeCreatingDirectories(t *testing.T) {
	fixture := newMediaFixture(t)
	outside := filepath.Join(fixture.dataDir, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(fixture.root, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.mediaRoot(filepath.Join(fixture.root, "escape", "movies")); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("mediaRoot() error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "movies")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory created through escaping symlink: %v", err)
	}
}

func TestMediaSummaryReportsSpaceForNotYetCreatedRoots(t *testing.T) {
	fixture := newMediaFixture(t)
	mapping := fixture.service.settings.Get().Media
	mapping.MoviesRoot = filepath.Join(fixture.root, "new", "movies")
	mapping.SeriesRoot = filepath.Join(fixture.root, "new", "series")
	if err := fixture.service.settings.UpdateMedia(mapping); err != nil {
		t.Fatal(err)
	}
	summary := fixture.service.Summary()
	if len(summary.Storage) != 2 {
		t.Fatalf("storage = %+v", summary.Storage)
	}
	for _, storage := range summary.Storage {
		if !storage.Available || storage.Total == 0 || storage.Error != "" {
			t.Fatalf("unavailable storage = %+v", storage)
		}
	}
}

func TestPartialCopyFailuresKeepSourceAndRemoveStaging(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{name: "full disk", err: syscall.ENOSPC},
		{name: "permission denied", err: os.ErrPermission},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newMediaFixture(t)
			source := filepath.Join(fixture.download, "Interrupted.mkv")
			destination := filepath.Join(fixture.root, "movies", "Interrupted.mkv")
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, []byte("complete source data"), 0o644); err != nil {
				t.Fatal(err)
			}
			originalCopy := copyContents
			copyContents = func(writer io.Writer, _ io.Reader) (int64, error) {
				written, err := writer.Write([]byte("partial"))
				return int64(written), errors.Join(test.err, err)
			}
			defer func() { copyContents = originalCopy }()
			record := ImportRecord{Hash: testHash, SourcePath: source, DestinationPath: destination, Fingerprint: "source fingerprint", Kind: "file"}
			if err := fixture.service.copyImport(record); !errors.Is(err, test.err) {
				t.Fatalf("copyImport() error = %v", err)
			}
			contents, err := os.ReadFile(source)
			if err != nil || string(contents) != "complete source data" {
				t.Fatalf("source = %q, %v", contents, err)
			}
			if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("destination exists after partial copy: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(destination), ".hearthos-import-"+testHash)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staging remains after partial copy: %v", err)
			}
		})
	}
}

func TestFailureMessagesCoverDiskAndPermissions(t *testing.T) {
	if message := importFailureMessage(syscall.ENOSPC); !strings.Contains(message, "Недостаточно места") {
		t.Fatalf("ENOSPC message = %q", message)
	}
	if message := importFailureMessage(os.ErrPermission); !strings.Contains(message, "прав") {
		t.Fatalf("permission message = %q", message)
	}
}
