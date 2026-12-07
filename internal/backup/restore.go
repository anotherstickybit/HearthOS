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
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"hearthos/internal/apps"
	"hearthos/internal/domain"

	"gopkg.in/yaml.v3"
)

func (service *Service) Restore(ctx context.Context, id string) error {
	if service.applications != nil {
		containers, err := service.applications.List(ctx)
		if err != nil {
			return fmt.Errorf("check applications before restore: %w", errors.Join(domain.ErrUnavailable, err))
		}
		for _, container := range containers {
			if container.Managed && (container.Slug == apps.QBittorrentSlug || container.Slug == apps.PlexSlug) && container.State != "exited" {
				return fmt.Errorf("stop %s before restore: %w", container.Slug, domain.ErrConflict)
			}
		}
	}
	archivePath, err := service.archivePath(id)
	if err != nil {
		return err
	}
	manifest, err := readManifest(archivePath)
	if err != nil {
		return err
	}
	parent := filepath.Dir(service.dataDir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(parent, ".hearthos-restore-*")
	if err != nil {
		return fmt.Errorf("create restore staging: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := extractArchive(ctx, archivePath, manifest, staging); err != nil {
		return err
	}
	if err := relocateApplications(staging, manifest, service.dataDir); err != nil {
		return err
	}
	return service.commitRestore(staging, manifest.Files)
}

func extractArchive(ctx context.Context, archivePath string, manifest Manifest, staging string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("open backup archive: %w", errors.Join(domain.ErrValidation, err))
	}
	defer func() { _ = gzipReader.Close() }()
	expected := make(map[string]Entry, len(manifest.Files))
	targets := make(map[string]bool, len(manifest.Files))
	for _, entry := range manifest.Files {
		if !safeArchivePath(entry.Path) || !safeArchivePath(entry.Target) || entry.Size < 0 || len(entry.SHA256) != sha256.Size*2 {
			return fmt.Errorf("invalid backup entry %q: %w", entry.Path, domain.ErrValidation)
		}
		if _, duplicate := expected[entry.Path]; duplicate || targets[entry.Target] {
			return fmt.Errorf("duplicate backup entry %q: %w", entry.Path, domain.ErrValidation)
		}
		expected[entry.Path] = entry
		targets[entry.Target] = true
	}
	found := make(map[string]bool, len(expected))
	tarReader := tar.NewReader(gzipReader)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read backup archive: %w", errors.Join(domain.ErrValidation, err))
		}
		if header.Name == manifestPath {
			continue
		}
		entry, ok := expected[header.Name]
		if !ok {
			return fmt.Errorf("unexpected archive entry %q: %w", header.Name, domain.ErrValidation)
		}
		if found[header.Name] || header.Typeflag != tar.TypeReg || header.Size != entry.Size {
			return fmt.Errorf("invalid archive entry %q: %w", header.Name, domain.ErrValidation)
		}
		found[header.Name] = true
		destination := filepath.Join(staging, filepath.FromSlash(entry.Target))
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return err
		}
		output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(output, hash), tarReader)
		closeErr := output.Close()
		if copyErr != nil || closeErr != nil || hex.EncodeToString(hash.Sum(nil)) != entry.SHA256 {
			return fmt.Errorf("checksum verification failed for %q: %w", header.Name, domain.ErrValidation)
		}
		if err := os.Chmod(destination, restoreMode(entry.Mode)); err != nil {
			return err
		}
	}
	for archivePath := range expected {
		if !found[archivePath] {
			return fmt.Errorf("archive entry %q is missing: %w", archivePath, domain.ErrValidation)
		}
	}
	return nil
}

func safeArchivePath(value string) bool {
	return value != "" && !path.IsAbs(value) && path.Clean(value) == value && value != "." && value != ".." && !strings.HasPrefix(value, "../") && !strings.ContainsAny(value, "\\\x00")
}

func restoreMode(mode uint32) os.FileMode {
	mode &= 0o700
	if mode&0o600 != 0o600 {
		mode = 0o600
	}
	return os.FileMode(mode)
}

func relocateApplications(staging string, manifest Manifest, targetDataDir string) error {
	for _, slug := range []string{apps.QBittorrentSlug, apps.PlexSlug} {
		installationPath := filepath.Join(staging, "apps", slug, "installation.json")
		contents, err := os.ReadFile(installationPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var installation apps.Installation
		if err := json.Unmarshal(contents, &installation); err != nil {
			return fmt.Errorf("decode restored %s installation: %w", slug, errors.Join(domain.ErrValidation, err))
		}
		if installation.Slug != slug {
			return fmt.Errorf("unexpected restored application slug %q: %w", installation.Slug, domain.ErrValidation)
		}
		installation.Params.DownloadPath = relocatePath(installation.Params.DownloadPath, manifest.SourceDataDir, targetDataDir)
		installation.Params.ConfigPath = relocatePath(installation.Params.ConfigPath, manifest.SourceDataDir, targetDataDir)
		installation.Params.TranscodePath = relocatePath(installation.Params.TranscodePath, manifest.SourceDataDir, targetDataDir)
		installation.Params.MediaPath = relocatePath(installation.Params.MediaPath, manifest.SourceDataDir, targetDataDir)
		if application, ok := manifest.Applications[slug]; ok && slug == apps.PlexSlug && application.ConfigPath != "" {
			installation.Params.ConfigPath = filepath.Join(targetDataDir, "apps", slug, "config")
		}
		contents, err = json.MarshalIndent(installation, "", "  ")
		if err != nil {
			return err
		}
		contents = append(contents, '\n')
		if err := os.WriteFile(installationPath, contents, 0o600); err != nil {
			return err
		}
		composePath := filepath.Join(staging, "apps", slug, "compose.yaml")
		if err := relocateCompose(composePath, manifest, slug, targetDataDir); err != nil {
			return err
		}
	}
	return nil
}

func relocateCompose(composePath string, manifest Manifest, slug, targetDataDir string) error {
	contents, err := os.ReadFile(composePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(contents, &document); err != nil {
		return fmt.Errorf("decode restored Compose file: %w", errors.Join(domain.ErrValidation, err))
	}
	oldConfig := manifest.Applications[slug].ConfigPath
	newConfig := filepath.Join(targetDataDir, "apps", slug, "config")
	var visit func(*yaml.Node)
	visit = func(node *yaml.Node) {
		if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
			node.Value = relocateString(node.Value, manifest.SourceDataDir, targetDataDir)
			if oldConfig != "" {
				node.Value = relocateString(node.Value, oldConfig, newConfig)
			}
		}
		for _, child := range node.Content {
			visit(child)
		}
	}
	visit(&document)
	contents, err = yaml.Marshal(&document)
	if err != nil {
		return err
	}
	return os.WriteFile(composePath, contents, 0o600)
}

func relocateString(value, oldRoot, newRoot string) string {
	if oldRoot == "" || oldRoot == newRoot {
		return value
	}
	return strings.ReplaceAll(value, oldRoot, newRoot)
}

func relocatePath(value, oldRoot, newRoot string) string {
	if value == "" || oldRoot == "" || !pathWithin(value, oldRoot) {
		return value
	}
	relative, err := filepath.Rel(oldRoot, value)
	if err != nil {
		return value
	}
	return filepath.Join(newRoot, relative)
}

func pathWithin(value, root string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(value))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

type committedFile struct {
	destination string
	original    string
}

func (service *Service) commitRestore(staging string, entries []Entry) (result error) {
	rollback, err := os.MkdirTemp(filepath.Dir(service.dataDir), ".hearthos-restore-rollback-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(rollback) }()
	committed := []committedFile{}
	defer func() {
		if result == nil {
			return
		}
		for index := len(committed) - 1; index >= 0; index-- {
			item := committed[index]
			_ = os.Remove(item.destination)
			if item.original != "" {
				_ = os.Rename(item.original, item.destination)
			}
		}
	}()
	for _, entry := range entries {
		source := filepath.Join(staging, filepath.FromSlash(entry.Target))
		destination := filepath.Join(service.dataDir, filepath.FromSlash(entry.Target))
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return err
		}
		item := committedFile{destination: destination}
		if _, err := os.Lstat(destination); err == nil {
			item.original = filepath.Join(rollback, strconv.Itoa(len(committed)))
			if err := os.Rename(destination, item.original); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(source, destination); err != nil {
			if item.original != "" {
				_ = os.Rename(item.original, destination)
			}
			return err
		}
		committed = append(committed, item)
	}
	return nil
}
