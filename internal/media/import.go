package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hearthos/internal/domain"
	"hearthos/internal/plex"
	"hearthos/internal/torrent"
)

var copyContents = io.Copy

type sourceFingerprint struct {
	value string
	size  int64
	kind  string
}

func (service *Service) importTorrent(ctx context.Context, item torrent.Torrent) error {
	record, exists := service.record(item.Hash)
	if !exists {
		now := time.Now().UTC()
		record = ImportRecord{Hash: item.Hash, Name: item.Name, Category: item.Category, State: ImportPending, CreatedAt: now}
		if err := service.saveRecord(record); err != nil {
			return err
		}
	}
	if record.State == ImportScanFailed {
		return service.scan(ctx, record)
	}
	if record.State == ImportImported {
		if record.ScannedAt.IsZero() {
			return service.scan(ctx, record)
		}
		return nil
	}
	if record.SourcePath == "" {
		if !filepath.IsAbs(item.ContentPath) {
			return service.failImport(record, "qBittorrent вернул небезопасный путь к содержимому.", domain.ErrValidation)
		}
		record.SourcePath = filepath.Clean(item.ContentPath)
	}
	if record.DestinationPath == "" {
		mapping, err := service.mappingForCategory(record.Category)
		if err != nil {
			return service.failImport(record, "Для категории загрузки не настроен каталог медиатеки.", err)
		}
		root := mapping.MoviesRoot
		if record.Category == mapping.SeriesCategory {
			root = mapping.SeriesRoot
		}
		canonicalRoot, err := service.mediaRoot(root)
		if err != nil {
			return service.failImport(record, "Каталог медиатеки недоступен или находится вне разрешённых корней.", err)
		}
		name := filepath.Base(record.SourcePath)
		if name == "." || name == ".." || name == string(filepath.Separator) || strings.ContainsRune(name, '\x00') {
			return service.failImport(record, "qBittorrent вернул небезопасное имя содержимого.", domain.ErrValidation)
		}
		record.MediaRoot = canonicalRoot
		record.DestinationPath = filepath.Join(canonicalRoot, name)
		if !pathWithin(canonicalRoot, record.DestinationPath) {
			return service.failImport(record, "Путь импорта выходит за пределы медиатеки.", domain.ErrForbidden)
		}
	}

	if sameFilePath(record.SourcePath, record.DestinationPath) {
		return service.importInPlace(ctx, record)
	}

	fingerprint, err := fingerprintPath(record.SourcePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return service.failImport(record, importFailureMessage(err), err)
	}
	if record.Fingerprint == "" {
		if err != nil {
			return service.failImport(record, "Содержимое загрузки не найдено.", err)
		}
		record.Fingerprint = fingerprint.value
		record.Size = fingerprint.size
		record.Kind = fingerprint.kind
		if _, statErr := os.Lstat(record.DestinationPath); statErr == nil {
			return service.failImport(record, "Назначение уже существует. Источник сохранён; переместите дубликат или выберите другой каталог.", domain.ErrConflict)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return service.failImport(record, "Не удалось проверить назначение импорта.", statErr)
		}
		record.State = Importing
		record.Error = ""
		if err := service.saveRecord(record); err != nil {
			return err
		}
	} else if err == nil && (record.Fingerprint != fingerprint.value || record.Kind != fingerprint.kind) {
		return service.failImport(record, "Содержимое источника изменилось после начала импорта. Источник сохранён.", domain.ErrConflict)
	}

	if errors.Is(err, os.ErrNotExist) {
		return service.recoverMissingSource(ctx, record)
	}
	if _, statErr := os.Lstat(record.DestinationPath); statErr == nil {
		return service.recoverDestination(ctx, record)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return service.failImport(record, "Не удалось проверить назначение импорта.", statErr)
	}

	if err := movePathNoReplace(record.SourcePath, record.DestinationPath, record.Kind); err == nil {
		return service.completeImport(ctx, record)
	} else if !errors.Is(err, syscall.EXDEV) {
		return service.failImport(record, importFailureMessage(err), err)
	}
	if err := service.copyImport(record); err != nil {
		return service.failImport(record, importFailureMessage(err), err)
	}
	return service.completeImport(ctx, record)
}

func (service *Service) copyImport(record ImportRecord) error {
	staging := filepath.Join(filepath.Dir(record.DestinationPath), ".hearthos-import-"+record.Hash)
	if _, err := os.Lstat(staging); err == nil {
		if err := os.RemoveAll(staging); err != nil {
			return fmt.Errorf("remove stale import staging path: %w", err)
		}
	}
	if err := copyPath(record.SourcePath, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	fingerprint, err := fingerprintPath(staging)
	if err != nil || fingerprint.value != record.Fingerprint {
		_ = os.RemoveAll(staging)
		if err == nil {
			err = fmt.Errorf("copied content checksum differs")
		}
		return fmt.Errorf("verify copied content: %w", err)
	}
	if err := movePathNoReplace(staging, record.DestinationPath, record.Kind); err != nil {
		_ = os.RemoveAll(staging)
		return fmt.Errorf("commit copied content: %w", err)
	}
	if err := os.RemoveAll(record.SourcePath); err != nil {
		return fmt.Errorf("source remains after verified copy: %w", err)
	}
	return nil
}

func (service *Service) recoverMissingSource(ctx context.Context, record ImportRecord) error {
	fingerprint, err := fingerprintPath(record.DestinationPath)
	if err != nil || fingerprint.value != record.Fingerprint {
		if err == nil {
			err = fmt.Errorf("destination checksum differs")
		}
		return service.failImport(record, "Источник и подтверждённая копия недоступны. Данные не удалялись.", errors.Join(domain.ErrUnavailable, err))
	}
	return service.completeImport(ctx, record)
}

func (service *Service) recoverDestination(ctx context.Context, record ImportRecord) error {
	fingerprint, err := fingerprintPath(record.DestinationPath)
	if err != nil || fingerprint.value != record.Fingerprint {
		if err == nil {
			err = fmt.Errorf("destination checksum differs")
		}
		return service.failImport(record, "В назначении находится другой файл. Источник сохранён.", errors.Join(domain.ErrConflict, err))
	}
	if err := os.RemoveAll(record.SourcePath); err != nil {
		return service.failImport(record, "Копия проверена, но источник не удалён. Повторите импорт после исправления прав.", err)
	}
	return service.completeImport(ctx, record)
}

func (service *Service) importInPlace(ctx context.Context, record ImportRecord) error {
	fingerprint, err := fingerprintPath(record.SourcePath)
	if err != nil {
		return service.failImport(record, "Содержимое загрузки не найдено.", err)
	}
	record.Fingerprint = fingerprint.value
	record.Size = fingerprint.size
	record.Kind = fingerprint.kind
	return service.completeImport(ctx, record)
}

func (service *Service) completeImport(ctx context.Context, record ImportRecord) error {
	record.State = ImportImported
	record.Error = ""
	if record.ImportedAt.IsZero() {
		record.ImportedAt = time.Now().UTC()
	}
	if err := service.saveRecord(record); err != nil {
		return err
	}
	return service.scan(ctx, record)
}

func (service *Service) scan(ctx context.Context, record ImportRecord) error {
	client, err := service.plexClient()
	if err == nil {
		var libraries []plex.Library
		libraries, err = client.Libraries(ctx)
		if err == nil {
			var library plex.Library
			library, err = plex.LibraryForPath(libraries, record.MediaRoot)
			if err == nil {
				record.LibraryKey = library.Key
				err = client.Scan(ctx, library.Key)
			}
		}
	}
	if err != nil {
		record.State = ImportScanFailed
		record.Error = "Файлы импортированы, но сканирование Plex не запущено. Проверьте токен, библиотеку и повторите."
		if saveErr := service.saveRecord(record); saveErr != nil {
			return errors.Join(err, saveErr)
		}
		return userError(record.Error, errors.Join(domain.ErrUnavailable, err))
	}
	record.State = ImportImported
	record.Error = ""
	record.ScannedAt = time.Now().UTC()
	return service.saveRecord(record)
}

func (service *Service) failImport(record ImportRecord, message string, err error) error {
	record.State = ImportFailed
	record.Error = message
	if saveErr := service.saveRecord(record); saveErr != nil {
		return errors.Join(err, saveErr)
	}
	return userError(message, err)
}

func (service *Service) mediaRoot(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", domain.ErrValidation
	}
	values := service.settings.Get()
	allowedRoots := make([]string, 0, len(values.AllowedRoots))
	for _, candidate := range values.AllowedRoots {
		if !pathWithin(candidate, root) {
			continue
		}
		canonicalAllowed, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return "", err
		}
		allowedRoots = append(allowedRoots, canonicalAllowed)
	}
	if len(allowedRoots) == 0 {
		return "", domain.ErrForbidden
	}

	probe := filepath.Clean(root)
	for {
		canonical, err := filepath.EvalSymlinks(probe)
		if err == nil {
			if !withinAnyRoot(allowedRoots, canonical) {
				return "", domain.ErrForbidden
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", err
		}
		probe = parent
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if !withinAnyRoot(allowedRoots, canonical) {
		return "", domain.ErrForbidden
	}
	return canonical, nil
}

func withinAnyRoot(roots []string, candidate string) bool {
	for _, root := range roots {
		if pathWithin(root, candidate) {
			return true
		}
	}
	return false
}

func fingerprintPath(root string) (sourceFingerprint, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return sourceFingerprint{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || (!info.Mode().IsRegular() && !info.IsDir()) {
		return sourceFingerprint{}, fmt.Errorf("source must be a regular file or directory without symlinks: %w", domain.ErrForbidden)
	}
	kind := "file"
	if info.IsDir() {
		kind = "directory"
	}
	digest := sha256.New()
	var total int64
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 || (!info.Mode().IsRegular() && !info.IsDir()) {
			return fmt.Errorf("symlink or special file in import: %w", domain.ErrForbidden)
		}
		_, _ = io.WriteString(digest, filepath.ToSlash(relative)+"\x00"+info.Mode().String()+"\x00")
		if info.IsDir() {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		fileDigest := sha256.New()
		written, copyErr := io.Copy(fileDigest, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		total += written
		_, _ = io.WriteString(digest, strconv.FormatInt(written, 10)+"\x00"+hex.EncodeToString(fileDigest.Sum(nil))+"\x00")
		return nil
	})
	if err != nil {
		return sourceFingerprint{}, err
	}
	return sourceFingerprint{value: hex.EncodeToString(digest.Sum(nil)), size: total, kind: kind}, nil
}

func copyPath(source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return domain.ErrForbidden
	}
	if info.IsDir() {
		if err := os.Mkdir(destination, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(source)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyPath(filepath.Join(source, entry.Name()), filepath.Join(destination, entry.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return domain.ErrForbidden
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := copyContents(output, input); err != nil {
		_ = output.Close()
		return err
	}
	if err := output.Sync(); err != nil {
		_ = output.Close()
		return err
	}
	return output.Close()
}

func movePathNoReplace(source, destination, kind string) error {
	if kind == "file" {
		if err := os.Link(source, destination); err != nil {
			return err
		}
		if err := os.Remove(source); err != nil {
			return fmt.Errorf("destination is linked but source remains: %w", err)
		}
		return nil
	}
	if _, err := os.Lstat(destination); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(source, destination)
}

func importFailureMessage(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return "Недостаточно прав для импорта. Источник сохранён."
	case errors.Is(err, syscall.ENOSPC):
		return "Недостаточно места для импорта. Временные файлы удалены, источник сохранён."
	case errors.Is(err, domain.ErrForbidden):
		return "Путь содержит символическую ссылку или небезопасный объект. Импорт остановлен."
	default:
		return "Не удалось импортировать файлы. Источник сохранён; исправьте ошибку и повторите."
	}
}

func pathWithin(root, candidate string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func sameFilePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	canonicalA, err := filepath.EvalSymlinks(filepath.Clean(a))
	if err != nil {
		return false
	}
	canonicalB, err := filepath.EvalSymlinks(filepath.Clean(b))
	if err != nil {
		return false
	}
	return canonicalA == canonicalB
}
