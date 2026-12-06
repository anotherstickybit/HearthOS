package files

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hearthos/internal/domain"

	"github.com/shirou/gopsutil/v4/disk"
)

type Root struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type Entry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Directory  bool      `json:"directory"`
	Symlink    bool      `json:"symlink"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modified_at"`
}

type Storage struct {
	TotalBytes uint64  `json:"total_bytes"`
	FreeBytes  uint64  `json:"free_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	Percent    float64 `json:"usage_percent"`
}

type Listing struct {
	Root    Root     `json:"root"`
	Path    string   `json:"path"`
	Entries []Entry  `json:"entries"`
	Storage *Storage `json:"storage,omitempty"`
}

type Service struct {
	mu             sync.RWMutex
	roots          []Root
	maxUploadBytes int64
}

type userError struct {
	message string
	err     error
}

func (err userError) Error() string {
	return err.err.Error()
}

func (err userError) Unwrap() error {
	return err.err
}

func (err userError) PublicMessage() string {
	return err.message
}

func New(rootPaths []string, maxUploadBytes int64) (*Service, error) {
	service := &Service{maxUploadBytes: maxUploadBytes}
	if maxUploadBytes <= 0 {
		return nil, fmt.Errorf("upload limit must be greater than zero")
	}
	roots, err := NormalizeRoots(rootPaths)
	if err != nil {
		return nil, err
	}
	service.roots = roots
	return service, nil
}

func NormalizeRoots(rootPaths []string) ([]Root, error) {
	if len(rootPaths) == 0 {
		return nil, userError{message: "Добавьте хотя бы один разрешённый каталог.", err: domain.ErrValidation}
	}
	roots := make([]Root, 0, len(rootPaths))
	usedPaths := make(map[string]struct{}, len(rootPaths))
	usedNames := make(map[string]struct{}, len(rootPaths))
	for _, rootPath := range rootPaths {
		rootPath = strings.TrimSpace(rootPath)
		if rootPath == "" {
			return nil, userError{message: "Путь к разрешённому каталогу не может быть пустым.", err: domain.ErrValidation}
		}
		absolute, err := filepath.Abs(rootPath)
		if err != nil {
			return nil, fmt.Errorf("resolve allowed root: %w", err)
		}
		if err := os.MkdirAll(absolute, 0o755); err != nil {
			return nil, userError{message: "Не удалось создать разрешённый каталог " + absolute + ".", err: errors.Join(domain.ErrValidation, err)}
		}
		canonical, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return nil, userError{message: "Не удалось проверить разрешённый каталог " + absolute + ".", err: errors.Join(domain.ErrValidation, err)}
		}
		info, err := os.Stat(canonical)
		if err != nil || !info.IsDir() {
			return nil, userError{message: "Разрешённый путь не является доступным каталогом: " + absolute + ".", err: domain.ErrValidation}
		}
		probe, err := os.CreateTemp(canonical, ".hearthos-write-check-*.tmp")
		if err != nil {
			return nil, userError{message: "Разрешённый каталог недоступен для записи: " + absolute + ".", err: errors.Join(domain.ErrValidation, err)}
		}
		probePath := probe.Name()
		if err := probe.Close(); err != nil {
			_ = os.Remove(probePath)
			return nil, userError{message: "Не удалось проверить запись в каталог: " + absolute + ".", err: errors.Join(domain.ErrValidation, err)}
		}
		if err := os.Remove(probePath); err != nil {
			return nil, userError{message: "Не удалось завершить проверку записи в каталог: " + absolute + ".", err: errors.Join(domain.ErrValidation, err)}
		}
		canonical = filepath.Clean(canonical)
		if _, exists := usedPaths[canonical]; exists {
			return nil, userError{message: "Разрешённые каталоги не должны повторяться.", err: domain.ErrValidation}
		}
		usedPaths[canonical] = struct{}{}
		name := filepath.Base(canonical)
		if name == string(filepath.Separator) || name == "." || name == "" {
			name = "root"
		}
		baseName := name
		for suffix := 2; ; suffix++ {
			if _, exists := usedNames[name]; !exists {
				break
			}
			name = fmt.Sprintf("%s-%d", baseName, suffix)
		}
		usedNames[name] = struct{}{}
		roots = append(roots, Root{Name: name, Path: canonical})
	}
	return roots, nil
}

func (service *Service) Roots() []Root {
	service.mu.RLock()
	defer service.mu.RUnlock()
	return append([]Root{}, service.roots...)
}

func (service *Service) UpdateRoots(rootPaths []string) error {
	roots, err := NormalizeRoots(rootPaths)
	if err != nil {
		return err
	}
	service.mu.Lock()
	service.roots = roots
	service.mu.Unlock()
	return nil
}

func (service *Service) MaxUploadBytes() int64 {
	return service.maxUploadBytes
}

func (service *Service) List(rootName, virtualPath string) (Listing, error) {
	root, resolved, cleanPath, err := service.resolveExisting(rootName, virtualPath)
	if err != nil {
		return Listing{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return Listing{}, osError("Не удалось прочитать каталог.", err)
	}
	if !info.IsDir() {
		return Listing{}, userError{message: "Указанный путь не является каталогом.", err: domain.ErrValidation}
	}
	items, err := os.ReadDir(resolved)
	if err != nil {
		return Listing{}, osError("Не удалось прочитать каталог.", err)
	}
	listing := Listing{Root: root, Path: cleanPath, Entries: make([]Entry, 0, len(items))}
	for _, item := range items {
		info, err := item.Info()
		if err != nil {
			continue
		}
		listing.Entries = append(listing.Entries, Entry{
			Name:       item.Name(),
			Path:       joinVirtual(cleanPath, item.Name()),
			Directory:  item.IsDir() && item.Type()&os.ModeSymlink == 0,
			Symlink:    item.Type()&os.ModeSymlink != 0,
			Size:       info.Size(),
			ModifiedAt: info.ModTime(),
		})
	}
	sort.Slice(listing.Entries, func(i, j int) bool {
		if listing.Entries[i].Directory != listing.Entries[j].Directory {
			return listing.Entries[i].Directory
		}
		return strings.ToLower(listing.Entries[i].Name) < strings.ToLower(listing.Entries[j].Name)
	})
	if usage, err := disk.Usage(resolved); err == nil {
		listing.Storage = &Storage{
			TotalBytes: usage.Total,
			FreeBytes:  usage.Free,
			UsedBytes:  usage.Used,
			Percent:    usage.UsedPercent,
		}
	}
	return listing, nil
}

func (service *Service) Mkdir(rootName, virtualPath, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	_, directory, _, err := service.resolveDirectory(rootName, virtualPath)
	if err != nil {
		return err
	}
	destination := filepath.Join(directory, name)
	if _, err := os.Lstat(destination); err == nil {
		return userError{message: "Файл или каталог с таким именем уже существует.", err: domain.ErrConflict}
	} else if !errors.Is(err, os.ErrNotExist) {
		return osError("Не удалось проверить место создания каталога.", err)
	}
	if err := os.Mkdir(destination, 0o755); err != nil {
		return osError("Не удалось создать каталог.", err)
	}
	return nil
}

func (service *Service) Move(rootName, virtualPath, destinationRoot, destinationPath string) error {
	root, source, cleanSource, err := service.resolveExisting(rootName, virtualPath)
	if err != nil {
		return err
	}
	if cleanSource == "" {
		return userError{message: "Корневой каталог нельзя переместить или переименовать.", err: domain.ErrForbidden}
	}
	if destinationRoot == "" {
		destinationRoot = root.Name
	}
	if destinationRoot != root.Name {
		return userError{message: "Перемещение между разрешёнными корнями не поддерживается.", err: domain.ErrForbidden}
	}
	cleanDestination, err := cleanVirtualPath(destinationPath)
	if err != nil || cleanDestination == "" {
		return userError{message: "Укажите безопасный относительный путь назначения.", err: domain.ErrValidation}
	}
	destinationParent, err := service.resolveDestinationParent(root, path.Dir(cleanDestination))
	if err != nil {
		return err
	}
	destination := filepath.Join(destinationParent, path.Base(cleanDestination))
	if _, err := os.Lstat(destination); err == nil {
		return userError{message: "Назначение уже существует. Перезапись запрещена.", err: domain.ErrConflict}
	} else if !errors.Is(err, os.ErrNotExist) {
		return osError("Не удалось проверить назначение.", err)
	}
	if info, err := os.Stat(source); err == nil && info.IsDir() {
		relative, err := filepath.Rel(source, destination)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return userError{message: "Каталог нельзя переместить внутрь самого себя.", err: domain.ErrValidation}
		}
	}
	if err := os.Rename(source, destination); err != nil {
		return osError("Не удалось переместить или переименовать объект.", err)
	}
	return nil
}

func (service *Service) Delete(rootName, virtualPath string) error {
	_, resolved, cleanPath, err := service.resolveExisting(rootName, virtualPath)
	if err != nil {
		return err
	}
	if cleanPath == "" {
		return userError{message: "Корневой каталог нельзя удалить.", err: domain.ErrForbidden}
	}
	if err := os.RemoveAll(resolved); err != nil {
		return osError("Не удалось удалить объект.", err)
	}
	return nil
}

func (service *Service) Upload(rootName, virtualPath, name string, source io.Reader) (int64, error) {
	if err := validateName(name); err != nil {
		return 0, err
	}
	_, directory, _, err := service.resolveDirectory(rootName, virtualPath)
	if err != nil {
		return 0, err
	}
	destination := filepath.Join(directory, name)
	if _, err := os.Lstat(destination); err == nil {
		return 0, userError{message: "Файл с таким именем уже существует. Перезапись запрещена.", err: domain.ErrConflict}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, osError("Не удалось проверить место загрузки.", err)
	}
	temporary, err := os.CreateTemp(directory, ".hearthos-upload-*.tmp")
	if err != nil {
		return 0, osError("Не удалось создать временный файл.", err)
	}
	temporaryPath := temporary.Name()
	committed := false
	defer func() {
		_ = temporary.Close()
		if !committed {
			_ = os.Remove(temporaryPath)
		}
	}()
	written, err := io.Copy(temporary, io.LimitReader(source, service.maxUploadBytes+1))
	if err != nil {
		return 0, osError("Не удалось записать загруженный файл.", err)
	}
	if written > service.maxUploadBytes {
		return 0, userError{message: fmt.Sprintf("Размер файла превышает ограничение %d байт.", service.maxUploadBytes), err: domain.ErrValidation}
	}
	if err := temporary.Sync(); err != nil {
		return 0, osError("Не удалось сохранить загруженный файл.", err)
	}
	if err := temporary.Close(); err != nil {
		return 0, osError("Не удалось закрыть загруженный файл.", err)
	}
	if err := os.Link(temporaryPath, destination); err != nil {
		if errors.Is(err, os.ErrExist) {
			return 0, userError{message: "Файл с таким именем уже существует. Перезапись запрещена.", err: domain.ErrConflict}
		}
		return 0, osError("Не удалось завершить загрузку без перезаписи.", err)
	}
	committed = true
	if err := os.Remove(temporaryPath); err != nil {
		return 0, osError("Файл загружен, но временный файл не удалён.", err)
	}
	return written, nil
}

func (service *Service) Open(rootName, virtualPath string) (*os.File, error) {
	_, resolved, cleanPath, err := service.resolveExisting(rootName, virtualPath)
	if err != nil {
		return nil, err
	}
	if cleanPath == "" {
		return nil, userError{message: "Скачивание каталогов не поддерживается.", err: domain.ErrValidation}
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil, osError("Не удалось открыть файл.", err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, userError{message: "Скачивать можно только обычные файлы.", err: domain.ErrValidation}
	}
	return file, nil
}

func (service *Service) resolveDirectory(rootName, virtualPath string) (Root, string, string, error) {
	root, resolved, cleanPath, err := service.resolveExisting(rootName, virtualPath)
	if err != nil {
		return Root{}, "", "", err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return Root{}, "", "", userError{message: "Родительский путь не является каталогом.", err: domain.ErrValidation}
	}
	return root, resolved, cleanPath, nil
}

func (service *Service) resolveExisting(rootName, virtualPath string) (Root, string, string, error) {
	root, err := service.root(rootName)
	if err != nil {
		return Root{}, "", "", err
	}
	cleanPath, err := cleanVirtualPath(virtualPath)
	if err != nil {
		return Root{}, "", "", err
	}
	resolved := root.Path
	if cleanPath != "" {
		resolved = filepath.Join(root.Path, filepath.FromSlash(cleanPath))
	}
	current := root.Path
	components := splitComponents(cleanPath)
	for _, component := range components {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return Root{}, "", "", userError{message: "Файл или каталог не найден.", err: domain.ErrNotFound}
		}
		if err != nil {
			return Root{}, "", "", osError("Не удалось проверить путь.", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Root{}, "", "", userError{message: "Операции через символические ссылки запрещены.", err: domain.ErrForbidden}
		}
	}
	canonical, err := filepath.EvalSymlinks(resolved)
	if err != nil {
		return Root{}, "", "", osError("Не удалось проверить канонический путь.", err)
	}
	if !withinRoot(root.Path, canonical) {
		return Root{}, "", "", userError{message: "Путь выходит за пределы разрешённого корня.", err: domain.ErrForbidden}
	}
	return root, canonical, cleanPath, nil
}

func (service *Service) resolveDestinationParent(root Root, virtualPath string) (string, error) {
	_, resolved, _, err := service.resolveExisting(root.Name, virtualPath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", userError{message: "Родительский путь назначения не является каталогом.", err: domain.ErrValidation}
	}
	return resolved, nil
}

func (service *Service) root(name string) (Root, error) {
	service.mu.RLock()
	defer service.mu.RUnlock()
	if len(service.roots) == 0 {
		return Root{}, userError{message: "Разрешённые каталоги не настроены.", err: domain.ErrNotFound}
	}
	if name == "" {
		return service.roots[0], nil
	}
	for _, root := range service.roots {
		if root.Name == name {
			return root, nil
		}
	}
	return Root{}, userError{message: "Разрешённый корень не найден.", err: domain.ErrNotFound}
}

func cleanVirtualPath(value string) (string, error) {
	if value == "" || value == "." || value == "/" {
		return "", nil
	}
	if strings.ContainsRune(value, '\x00') || strings.Contains(value, "\\") || strings.HasPrefix(value, "/") || filepath.IsAbs(value) {
		return "", userError{message: "Используйте относительный путь внутри разрешённого корня.", err: domain.ErrValidation}
	}
	for _, component := range strings.Split(value, "/") {
		if component == ".." {
			return "", userError{message: "Переход за пределы каталога запрещён.", err: domain.ErrForbidden}
		}
	}
	cleaned := path.Clean(value)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", userError{message: "Путь выходит за пределы разрешённого корня.", err: domain.ErrForbidden}
	}
	return strings.TrimPrefix(cleaned, "./"), nil
}

func validateName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return userError{message: "Укажите безопасное имя без разделителей пути.", err: domain.ErrValidation}
	}
	return nil
}

func joinVirtual(parent, name string) string {
	if parent == "" {
		return name
	}
	return path.Join(parent, name)
}

func splitComponents(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, "/")
}

func withinRoot(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func osError(message string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return userError{message: "Файл или каталог не найден.", err: errors.Join(domain.ErrNotFound, err)}
	}
	if errors.Is(err, os.ErrExist) {
		return userError{message: "Назначение уже существует. Перезапись запрещена.", err: errors.Join(domain.ErrConflict, err)}
	}
	return userError{message: message, err: errors.Join(domain.ErrInternal, err)}
}
