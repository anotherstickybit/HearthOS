package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/domain"
)

const (
	Format          = "hearthos-backup"
	Version         = 1
	manifestPath    = "manifest.json"
	maxManifestSize = 1 << 20
	maxArchiveFiles = 100000
)

type Entry struct {
	Path   string `json:"path"`
	Target string `json:"target"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

type Application struct {
	ConfigPath string `json:"config_path,omitempty"`
}

type Manifest struct {
	Format        string                 `json:"format"`
	Version       int                    `json:"version"`
	ID            string                 `json:"id"`
	CreatedAt     time.Time              `json:"created_at"`
	SourceDataDir string                 `json:"source_data_dir"`
	Applications  map[string]Application `json:"applications"`
	Files         []Entry                `json:"files"`
}

type Info struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	Size      int64     `json:"size"`
	Files     int       `json:"files"`
}

type Service struct {
	dataDir      string
	backupsDir   string
	applications *apps.Service
	now          func() time.Time
}

type sourceFile struct {
	source  string
	archive string
	target  string
}

func NewService(dataDir string, applications *apps.Service) (*Service, error) {
	absolute, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve backup data directory: %w", err)
	}
	service := &Service{
		dataDir: absolute, backupsDir: filepath.Join(absolute, "backups"), applications: applications,
		now: func() time.Time { return time.Now().UTC() },
	}
	if err := os.MkdirAll(service.backupsDir, 0o700); err != nil {
		return nil, fmt.Errorf("create backup directory: %w", err)
	}
	return service, nil
}

func (service *Service) Create(ctx context.Context) (Info, error) {
	created := service.now()
	id := "hearthos-" + created.Format("20060102T150405.000000000Z")
	name := id + ".tar.gz"
	temporary, err := os.CreateTemp(service.backupsDir, ".hearthos-backup-*.tmp")
	if err != nil {
		return Info{}, fmt.Errorf("create backup archive: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return Info{}, err
	}
	gzipWriter := gzip.NewWriter(temporary)
	tarWriter := tar.NewWriter(gzipWriter)
	manifest := Manifest{
		Format: Format, Version: Version, ID: id, CreatedAt: created, SourceDataDir: service.dataDir,
		Applications: make(map[string]Application), Files: []Entry{},
	}
	sources := service.sources()
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			_ = tarWriter.Close()
			_ = gzipWriter.Close()
			_ = temporary.Close()
			return Info{}, err
		}
		if err := addSource(ctx, tarWriter, &manifest, source); err != nil {
			_ = tarWriter.Close()
			_ = gzipWriter.Close()
			_ = temporary.Close()
			return Info{}, fmt.Errorf("archive %s: %w", source.source, err)
		}
	}
	manifestContents, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return Info{}, err
	}
	if err := tarWriter.WriteHeader(&tar.Header{Name: manifestPath, Mode: 0o600, Size: int64(len(manifestContents)), ModTime: created}); err != nil {
		return Info{}, err
	}
	if _, err := tarWriter.Write(manifestContents); err != nil {
		return Info{}, err
	}
	if err := tarWriter.Close(); err != nil {
		return Info{}, err
	}
	if err := gzipWriter.Close(); err != nil {
		return Info{}, err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return Info{}, err
	}
	if err := temporary.Close(); err != nil {
		return Info{}, err
	}
	destination := filepath.Join(service.backupsDir, name)
	if err := os.Rename(temporaryPath, destination); err != nil {
		return Info{}, fmt.Errorf("commit backup archive: %w", err)
	}
	info, err := os.Stat(destination)
	if err != nil {
		return Info{}, err
	}
	return Info{ID: id, Name: name, CreatedAt: created, Size: info.Size(), Files: len(manifest.Files)}, nil
}

func (service *Service) sources() []sourceFile {
	sources := []sourceFile{
		{source: filepath.Join(service.dataDir, "auth.json"), archive: "state/auth.json", target: "auth.json"},
		{source: filepath.Join(service.dataDir, "settings.json"), archive: "state/settings.json", target: "settings.json"},
		{source: filepath.Join(service.dataDir, "media", "imports.json"), archive: "state/media/imports.json", target: "media/imports.json"},
	}
	installations := make(map[string]apps.Installation)
	if service.applications != nil {
		for _, item := range service.applications.Installations() {
			installations[item.Slug] = item
		}
	}
	for _, slug := range []string{apps.QBittorrentSlug, apps.PlexSlug} {
		for _, name := range []string{"installation.json", "compose.yaml"} {
			relative := path.Join("apps", slug, name)
			sources = append(sources, sourceFile{source: filepath.Join(service.dataDir, filepath.FromSlash(relative)), archive: "state/" + relative, target: relative})
		}
		configPath := filepath.Join(service.dataDir, "apps", slug, "config")
		if slug == apps.PlexSlug && installations[slug].Params.ConfigPath != "" {
			configPath = installations[slug].Params.ConfigPath
		}
		sources = append(sources, sourceFile{source: configPath, archive: "applications/" + slug + "/config", target: "apps/" + slug + "/config"})
	}
	return sources
}

func addSource(ctx context.Context, writer *tar.Writer, manifest *Manifest, source sourceFile) error {
	info, err := os.Lstat(source.source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symbolic links are not supported")
	}
	if !info.IsDir() {
		if slug, ok := applicationForArchive(source.archive); ok {
			manifest.Applications[slug] = Application{ConfigPath: source.source}
		}
		return addFile(writer, manifest, source.source, source.archive, source.target, info)
	}
	if slug, ok := applicationForArchive(source.archive); ok {
		manifest.Applications[slug] = Application{ConfigPath: source.source}
	}
	return filepath.WalkDir(source.source, func(current string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if current == source.source {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic link %s is not supported", current)
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("non-regular file %s is not supported", current)
		}
		relative, err := filepath.Rel(source.source, current)
		if err != nil {
			return err
		}
		entryInfo, err := entry.Info()
		if err != nil {
			return err
		}
		return addFile(writer, manifest, current, path.Join(source.archive, filepath.ToSlash(relative)), path.Join(source.target, filepath.ToSlash(relative)), entryInfo)
	})
}

func applicationForArchive(archivePath string) (string, bool) {
	for _, slug := range []string{apps.QBittorrentSlug, apps.PlexSlug} {
		if archivePath == "applications/"+slug+"/config" {
			return slug, true
		}
	}
	return "", false
}

func addFile(writer *tar.Writer, manifest *Manifest, source, archivePath, target string, info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file")
	}
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if len(manifest.Files) >= maxArchiveFiles {
		return fmt.Errorf("too many files")
	}
	mode := uint32(info.Mode().Perm())
	if mode&0o600 != 0o600 {
		mode = 0o600
	}
	header := &tar.Header{Name: archivePath, Mode: int64(mode), Size: info.Size(), ModTime: info.ModTime()}
	if err := writer.WriteHeader(header); err != nil {
		return err
	}
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(writer, hash), file); err != nil {
		return err
	}
	manifest.Files = append(manifest.Files, Entry{Path: archivePath, Target: target, Size: info.Size(), SHA256: hex.EncodeToString(hash.Sum(nil)), Mode: mode})
	return nil
}

func (service *Service) List() ([]Info, error) {
	entries, err := os.ReadDir(service.backupsDir)
	if err != nil {
		return nil, fmt.Errorf("list backups: %w", err)
	}
	items := []Info{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".tar.gz") {
			continue
		}
		info, err := service.info(entry.Name())
		if err != nil {
			continue
		}
		items = append(items, info)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items, nil
}

func (service *Service) info(name string) (Info, error) {
	archivePath, err := service.archivePath(strings.TrimSuffix(name, ".tar.gz"))
	if err != nil {
		return Info{}, err
	}
	manifest, err := readManifest(archivePath)
	if err != nil {
		return Info{}, err
	}
	if manifest.ID != strings.TrimSuffix(name, ".tar.gz") {
		return Info{}, fmt.Errorf("backup manifest ID does not match filename: %w", domain.ErrValidation)
	}
	stat, err := os.Stat(archivePath)
	if err != nil {
		return Info{}, err
	}
	return Info{ID: manifest.ID, Name: name, CreatedAt: manifest.CreatedAt, Size: stat.Size(), Files: len(manifest.Files)}, nil
}

func (service *Service) Open(id string) (*os.File, Info, error) {
	archivePath, err := service.archivePath(id)
	if err != nil {
		return nil, Info{}, err
	}
	info, err := service.info(id + ".tar.gz")
	if err != nil {
		return nil, Info{}, err
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return nil, Info{}, err
	}
	return file, info, nil
}

func (service *Service) archivePath(id string) (string, error) {
	if id == "" || id != path.Base(id) || strings.ContainsAny(id, "/\\\x00") || !strings.HasPrefix(id, "hearthos-") {
		return "", fmt.Errorf("invalid backup ID: %w", domain.ErrValidation)
	}
	archivePath := filepath.Join(service.backupsDir, id+".tar.gz")
	if _, err := os.Stat(archivePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("backup %q: %w", id, domain.ErrNotFound)
		}
		return "", err
	}
	return archivePath, nil
}

func readManifest(archivePath string) (Manifest, error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = file.Close() }()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = gzipReader.Close() }()
	tarReader := tar.NewReader(gzipReader)
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return Manifest{}, fmt.Errorf("backup manifest is missing: %w", domain.ErrValidation)
		}
		if err != nil {
			return Manifest{}, err
		}
		if header.Name != manifestPath {
			continue
		}
		if header.Size > maxManifestSize {
			return Manifest{}, fmt.Errorf("backup manifest is too large: %w", domain.ErrValidation)
		}
		var manifest Manifest
		decoder := json.NewDecoder(io.LimitReader(tarReader, maxManifestSize))
		if err := decoder.Decode(&manifest); err != nil {
			return Manifest{}, fmt.Errorf("decode backup manifest: %w", errors.Join(domain.ErrValidation, err))
		}
		if manifest.Format != Format || manifest.Version != Version || len(manifest.Files) == 0 || len(manifest.Files) > maxArchiveFiles {
			return Manifest{}, fmt.Errorf("unsupported or empty backup: %w", domain.ErrValidation)
		}
		return manifest, nil
	}
}
