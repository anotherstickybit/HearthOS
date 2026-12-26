package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearthos/internal/docker"
	"hearthos/internal/domain"

	"gopkg.in/yaml.v3"
)

const (
	QBittorrentSlug = "qbittorrent"
	PlexSlug        = "plex"

	QBittorrentImage = "lscr.io/linuxserver/qbittorrent:5.1.4"
	PlexImage        = "lscr.io/linuxserver/plex:1.42.1"

	// PlexPort is fixed because Plex runs on the host network.
	PlexPort = 32400
)

// plexHostPorts are the ports Plex listens on in host network mode. The shared
// multicast ports (1900 and 5353) are omitted: other services such as Avahi
// can use them at the same time.
var plexHostPorts = []portBinding{
	{port: PlexPort, protocol: "tcp", name: "веб-порт Plex"},
	{port: 32401, protocol: "tcp", name: "внутренний порт Plex"},
	{port: 32469, protocol: "tcp", name: "порт DLNA"},
	{port: 32410, protocol: "udp", name: "порт обнаружения Plex"},
	{port: 32412, protocol: "udp", name: "порт обнаружения Plex"},
	{port: 32413, protocol: "udp", name: "порт обнаружения Plex"},
	{port: 32414, protocol: "udp", name: "порт обнаружения Plex"},
}

type InstallationState string

const (
	StateNotInstalled InstallationState = "not_installed"
	StateInstalling   InstallationState = "installing"
	StateUpdating     InstallationState = "updating"
	StateInstalled    InstallationState = "installed"
	StateFailed       InstallationState = "failed"
)

type Definition struct {
	Slug          string
	Name          string
	Image         string
	Project       string
	ContainerName string
}

type InstallParams struct {
	WebPort     int `json:"web_port"`
	TorrentPort int `json:"torrent_port,omitempty"`
	// DiscoveryPort and DLNAPort are only set for Plex installations created
	// before host networking; they keep their bridge port mappings on update.
	DiscoveryPort int    `json:"discovery_port,omitempty"`
	DLNAPort      int    `json:"dlna_port,omitempty"`
	PUID          int    `json:"puid"`
	PGID          int    `json:"pgid"`
	DownloadPath  string `json:"download_path,omitempty"`
	ConfigPath    string `json:"config_path,omitempty"`
	TranscodePath string `json:"transcode_path,omitempty"`
	MediaPath     string `json:"media_path,omitempty"`
	ClaimToken    string `json:"claim_token,omitempty"`
	WebUIPassword string `json:"webui_password,omitempty"`
}

type Installation struct {
	Slug      string            `json:"slug"`
	State     InstallationState `json:"state"`
	Image     string            `json:"image"`
	Project   string            `json:"project"`
	Params    InstallParams     `json:"params"`
	Message   string            `json:"message,omitempty"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type DeleteDataOptions struct {
	Confirmation string `json:"confirmation"`
	Config       bool   `json:"config"`
	AppData      bool   `json:"app_data"`
}

type userError struct {
	message string
	err     error
}

func (err *userError) Error() string {
	if err.err == nil {
		return err.message
	}
	return err.message + ": " + err.err.Error()
}

func (err *userError) Unwrap() error {
	return err.err
}

func (err *userError) PublicMessage() string {
	return err.message
}

func publicError(message string, err error) error {
	return &userError{message: message, err: err}
}

func NewPublicError(message string, err error) error {
	return publicError(message, err)
}

var definitions = map[string]Definition{
	QBittorrentSlug: {
		Slug:          QBittorrentSlug,
		Name:          "qBittorrent",
		Image:         QBittorrentImage,
		Project:       "hearthos-qbittorrent",
		ContainerName: "hearthos-qbittorrent",
	},
	PlexSlug: {
		Slug:          PlexSlug,
		Name:          "Plex",
		Image:         PlexImage,
		Project:       "hearthos-plex",
		ContainerName: "hearthos-plex",
	},
}

func DefinitionFor(slug string) (Definition, bool) {
	definition, ok := definitions[slug]
	return definition, ok
}

func (service *Service) Defaults(slug string) (InstallParams, error) {
	if _, ok := DefinitionFor(slug); !ok {
		return InstallParams{}, fmt.Errorf("application %q: %w", slug, domain.ErrNotFound)
	}
	dataDir := service.dataDir
	if dataDir == "" {
		dataDir = "./data"
	}
	absoluteDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return InstallParams{}, fmt.Errorf("resolve data directory: %w", err)
	}
	params := InstallParams{
		WebPort: PlexPort,
		PUID:    os.Getuid(),
		PGID:    os.Getgid(),
	}
	if slug == QBittorrentSlug {
		params.WebPort = 15080
		params.TorrentPort = 56881
		params.DownloadPath = filepath.Join(absoluteDataDir, "downloads")
	} else {
		params.ConfigPath = filepath.Join(absoluteDataDir, "apps", PlexSlug, "config")
		params.TranscodePath = filepath.Join(absoluteDataDir, "apps", PlexSlug, "transcode")
		params.MediaPath = filepath.Join(absoluteDataDir, "media")
	}
	return params, nil
}

func (service *Service) Installations() []Installation {
	service.installationMu.RLock()
	defer service.installationMu.RUnlock()
	items := make([]Installation, 0, len(service.installations))
	for _, item := range service.installations {
		item.Params.WebUIPassword = ""
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Slug < items[j].Slug })
	return items
}

func (service *Service) Installation(slug string) (Installation, error) {
	if _, ok := DefinitionFor(slug); !ok {
		return Installation{}, fmt.Errorf("application %q: %w", slug, domain.ErrNotFound)
	}
	service.installationMu.RLock()
	defer service.installationMu.RUnlock()
	item, ok := service.installations[slug]
	if !ok {
		item = Installation{Slug: slug, State: StateNotInstalled}
	}
	item.Params.ClaimToken = ""
	item.Params.WebUIPassword = ""
	return item, nil
}

func (service *Service) Install(ctx context.Context, slug string, params InstallParams) (Installation, error) {
	definition, ok := DefinitionFor(slug)
	if !ok {
		return Installation{}, fmt.Errorf("application %q: %w", slug, domain.ErrNotFound)
	}
	if service.compose == nil {
		return Installation{}, publicError("Установка приложений не настроена", domain.ErrUnavailable)
	}

	service.operationMu.Lock()
	defer service.operationMu.Unlock()

	current, _ := service.Installation(slug)
	if current.State == StateInstalled || current.State == StateInstalling {
		return Installation{}, publicError(definition.Name+" уже установлен", domain.ErrConflict)
	}
	containers, err := service.client.List(ctx)
	if err != nil {
		return Installation{}, publicError("Не удалось проверить существующие контейнеры", err)
	}
	for _, item := range containers {
		if item.Slug == slug || item.Name == definition.ContainerName || item.Project == definition.Project {
			if item.Slug != slug {
				return Installation{}, publicError("Имя или проект уже занят внешним контейнером", domain.ErrConflict)
			}
			return Installation{}, publicError(definition.Name+" уже установлен", domain.ErrConflict)
		}
	}

	params, err = service.validateInstallParams(ctx, slug, params)
	if err != nil {
		return Installation{}, err
	}
	if err := service.checkReservedPorts(slug, params); err != nil {
		return Installation{}, err
	}

	item := Installation{
		Slug:      slug,
		State:     StateInstalling,
		Image:     definition.Image,
		Project:   definition.Project,
		Params:    params,
		Message:   "Проверка образа и подготовка проекта",
		UpdatedAt: time.Now().UTC(),
	}
	if err := service.saveInstallation(item); err != nil {
		return Installation{}, fmt.Errorf("save installation state: %w", err)
	}

	available, err := service.client.ImagePlatformAvailable(ctx, definition.Image, service.imageArchitecture())
	if err != nil {
		return service.failInstallation(item, publicError("Не удалось проверить или скачать образ "+definition.Name+". Проверьте подключение к реестру.", errors.Join(domain.ErrUnavailable, err)))
	}
	if !available {
		return service.failInstallation(item, publicError("Образ "+definition.Name+" недоступен для Linux/"+service.imageArchitecture(), domain.ErrUnavailable))
	}

	contents, err := service.renderCompose(definition, params)
	if err != nil {
		return service.failInstallation(item, fmt.Errorf("render Compose file: %w", err))
	}
	appDir := service.appDir(slug)
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return service.failInstallation(item, publicError("Не удалось подготовить каталог приложения", err))
	}
	composePath := filepath.Join(appDir, "compose.yaml")
	if err := writeFileAtomic(composePath, contents, 0o600); err != nil {
		return service.failInstallation(item, publicError("Не удалось сохранить Compose-файл", err))
	}

	item.Message = "Загрузка образа и запуск контейнера"
	item.UpdatedAt = time.Now().UTC()
	if err := service.saveInstallation(item); err != nil {
		return Installation{}, fmt.Errorf("save installation progress: %w", err)
	}
	if err := service.compose.Up(ctx, definition.Project, composePath); err != nil {
		return service.cleanupFailedInstallation(ctx, item, publicError("Не удалось скачать образ или запустить "+definition.Name+". Подробности записаны в журнал HearthOS.", composeError(err)))
	}
	container, err := service.client.Inspect(ctx, definition.ContainerName)
	if err != nil || container.State != "running" || container.Slug != slug {
		if err == nil {
			err = fmt.Errorf("container state is %q", container.State)
		}
		return service.cleanupFailedInstallation(ctx, item, publicError(definition.Name+" не запустился. Неполный проект очищен.", composeError(err)))
	}
	if slug == QBittorrentSlug && service.integrationSettings != nil {
		item.Message = "Настройка подключения и проверка очереди qBittorrent"
		item.UpdatedAt = time.Now().UTC()
		if err := service.saveInstallation(item); err != nil {
			return service.cleanupFailedInstallation(ctx, item, fmt.Errorf("save connection setup state: %w", err))
		}
		if err := service.configureQBittorrent(ctx, params); err != nil {
			return service.cleanupFailedInstallation(ctx, item, publicError("Не удалось автоматически настроить подключение qBittorrent. Повторите установку; для существующей конфигурации укажите текущий пароль.", err))
		}
	}

	item.State = StateInstalled
	item.Message = definition.Name + " установлен и запущен"
	item.UpdatedAt = time.Now().UTC()
	if err := service.saveInstallation(item); err != nil {
		return service.cleanupFailedInstallation(ctx, item, publicError("Не удалось сохранить состояние установки", err))
	}
	item.Params.ClaimToken = ""
	item.Params.WebUIPassword = ""
	return item, nil
}

func (service *Service) Uninstall(ctx context.Context, slug string) error {
	definition, ok := DefinitionFor(slug)
	if !ok {
		return fmt.Errorf("application %q: %w", slug, domain.ErrNotFound)
	}
	if service.compose == nil {
		return publicError("Установка приложений не настроена", domain.ErrUnavailable)
	}
	service.operationMu.Lock()
	defer service.operationMu.Unlock()

	containers, err := service.client.List(ctx)
	if err != nil {
		return publicError("Не удалось проверить контейнеры приложения", err)
	}
	found := false
	for _, item := range containers {
		if item.Project != definition.Project && item.Slug != slug {
			continue
		}
		if item.Project == definition.Project && (item.Slug != slug || !item.Managed) {
			return publicError("Проект содержит внешний контейнер и не может быть удалён", domain.ErrForbidden)
		}
		if item.Slug == slug {
			found = true
		}
	}
	current, _ := service.Installation(slug)
	if !found && current.State == StateNotInstalled {
		return publicError(definition.Name+" не установлен", domain.ErrNotFound)
	}
	composePath := filepath.Join(service.appDir(slug), "compose.yaml")
	if _, err := os.Stat(composePath); err == nil {
		if err := service.compose.Down(ctx, definition.Project, composePath); err != nil {
			return publicError("Не удалось остановить и удалить проект "+definition.Name, composeError(err))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return publicError("Не удалось проверить Compose-файл", err)
	}

	item := current
	item.Slug = slug
	item.State = StateNotInstalled
	item.Image = definition.Image
	item.Project = definition.Project
	item.Message = "Контейнеры удалены. Конфигурация и данные сохранены."
	item.UpdatedAt = time.Now().UTC()
	if err := service.saveInstallation(item); err != nil {
		return fmt.Errorf("save uninstalled state: %w", err)
	}
	return nil
}

func (service *Service) DeleteData(ctx context.Context, slug string, options DeleteDataOptions) error {
	definition, ok := DefinitionFor(slug)
	if !ok {
		return fmt.Errorf("application %q: %w", slug, domain.ErrNotFound)
	}
	service.operationMu.Lock()
	defer service.operationMu.Unlock()
	current, _ := service.Installation(slug)
	if current.State != StateNotInstalled {
		return publicError("Сначала удалите приложение, затем отдельно подтвердите удаление данных", domain.ErrConflict)
	}
	if options.Confirmation != slug {
		return publicError("Введите имя приложения: "+slug, domain.ErrValidation)
	}
	if !options.Config && !options.AppData {
		return publicError("Выберите конфигурацию или данные для удаления", domain.ErrValidation)
	}
	containers, err := service.client.List(ctx)
	if err != nil {
		return publicError("Не удалось проверить контейнеры перед удалением данных", err)
	}
	for _, item := range containers {
		if item.Slug == slug || item.Project == definition.Project {
			return publicError("Нельзя удалить данные, пока существует контейнер приложения", domain.ErrConflict)
		}
	}
	if err := service.validateDataSeparation(slug, current.Params); err != nil {
		return err
	}
	if options.AppData {
		path := current.Params.DownloadPath
		if slug == PlexSlug {
			path = current.Params.MediaPath
		}
		if err := service.validateDeletePath(path); err != nil {
			return err
		}
		if err := os.RemoveAll(path); err != nil {
			return publicError("Не удалось удалить данные приложения", err)
		}
	}
	if options.Config {
		paths := []string{service.appDir(slug)}
		if slug == PlexSlug {
			paths = append([]string{current.Params.ConfigPath, current.Params.TranscodePath}, paths...)
		}
		removed := make(map[string]bool)
		for _, path := range paths {
			if path == "" || removed[path] {
				continue
			}
			if path != service.appDir(slug) {
				if err := service.validateDeletePath(path); err != nil {
					return err
				}
			}
			if err := os.RemoveAll(path); err != nil {
				return publicError("Не удалось удалить конфигурацию приложения", err)
			}
			removed[path] = true
		}
		service.installationMu.Lock()
		delete(service.installations, slug)
		service.installationMu.Unlock()
	}
	return nil
}

func (service *Service) failInstallation(item Installation, cause error) (Installation, error) {
	item.State = StateFailed
	item.Params.WebUIPassword = ""
	item.UpdatedAt = time.Now().UTC()
	var public *userError
	if errors.As(cause, &public) {
		item.Message = public.PublicMessage()
	} else {
		item.Message = "Установка не выполнена"
	}
	if saveErr := service.saveInstallation(item); saveErr != nil {
		cause = errors.Join(cause, fmt.Errorf("save failed state: %w", saveErr))
	}
	item.Params.ClaimToken = ""
	return item, cause
}

func (service *Service) cleanupFailedInstallation(ctx context.Context, item Installation, cause error) (Installation, error) {
	composePath := filepath.Join(service.appDir(item.Slug), "compose.yaml")
	cleanupContext, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := service.compose.Down(cleanupContext, item.Project, composePath); err != nil {
		cause = errors.Join(cause, fmt.Errorf("cleanup partial project: %w", err))
	}
	return service.failInstallation(item, cause)
}

func (service *Service) validateInstallParams(ctx context.Context, slug string, params InstallParams) (InstallParams, error) {
	params.DownloadPath = strings.TrimSpace(params.DownloadPath)
	params.ConfigPath = strings.TrimSpace(params.ConfigPath)
	params.TranscodePath = strings.TrimSpace(params.TranscodePath)
	params.MediaPath = strings.TrimSpace(params.MediaPath)
	params.ClaimToken = strings.TrimSpace(params.ClaimToken)
	if params.PUID < 0 || params.PUID > 65534 || params.PGID < 0 || params.PGID > 65534 {
		return params, publicError("PUID и PGID должны быть в диапазоне от 0 до 65534", domain.ErrValidation)
	}
	var ports []portBinding
	if slug == QBittorrentSlug {
		if params.DownloadPath == "" {
			return params, publicError("Укажите каталог загрузок", domain.ErrValidation)
		}
		if service.integrationSettings != nil && params.WebUIPassword == "" {
			return params, publicError("Укажите пароль qBittorrent WebUI", domain.ErrValidation)
		}
		ports = append(ports,
			portBinding{port: params.WebPort, protocol: "tcp", name: "веб-порт"},
			portBinding{port: params.TorrentPort, protocol: "tcp", name: "порт торрентов TCP"},
			portBinding{port: params.TorrentPort, protocol: "udp", name: "порт торрентов UDP"},
		)
		if err := service.prepareDirectory(params.DownloadPath, true); err != nil {
			return params, err
		}
		if err := service.validateDataSeparation(slug, params); err != nil {
			return params, err
		}
	} else {
		if params.ConfigPath == "" || params.TranscodePath == "" || params.MediaPath == "" {
			return params, publicError("Укажите каталоги конфигурации, транскодирования и медиатеки", domain.ErrValidation)
		}
		if params.WebPort != 0 && params.WebPort != PlexPort {
			return params, publicError(fmt.Sprintf("Plex использует сеть хоста, поэтому веб-порт должен быть %d", PlexPort), domain.ErrValidation)
		}
		params.WebPort = PlexPort
		params.DiscoveryPort = 0
		params.DLNAPort = 0
		ports = append(ports, plexHostPorts...)
		for _, item := range []struct {
			path     string
			writable bool
		}{{params.ConfigPath, true}, {params.TranscodePath, true}, {params.MediaPath, false}} {
			if err := service.prepareDirectory(item.path, item.writable); err != nil {
				return params, err
			}
		}
		if err := service.validateDataSeparation(slug, params); err != nil {
			return params, err
		}
	}
	seenPorts := make(map[string]bool)
	for _, binding := range ports {
		if binding.port < 1 || binding.port > 65535 {
			return params, publicError("Порты должны быть в диапазоне от 1 до 65535", domain.ErrValidation)
		}
		key := fmt.Sprintf("%s/%d", binding.protocol, binding.port)
		if seenPorts[key] {
			return params, publicError("Порт "+key+" указан более одного раза", domain.ErrValidation)
		}
		seenPorts[key] = true
		if err := service.checkPort(ctx, binding.port, binding.protocol); err != nil {
			return params, publicError("Порт "+binding.name+" "+strconv.Itoa(binding.port)+" уже занят", errors.Join(domain.ErrConflict, err))
		}
	}
	return params, nil
}

type portBinding struct {
	port     int
	protocol string
	name     string
}

func checkPortAvailable(ctx context.Context, port int, protocol string) error {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if protocol == "udp" {
		listener, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp", address)
		if err != nil {
			return err
		}
		return listener.Close()
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return listener.Close()
}

func (service *Service) checkReservedPorts(slug string, params InstallParams) error {
	candidate := installationPorts(slug, params)
	for _, installed := range service.Installations() {
		if installed.Slug == slug || (installed.State != StateInstalled && installed.State != StateInstalling) {
			continue
		}
		reserved := installationPorts(installed.Slug, installed.Params)
		for protocol, ports := range candidate {
			for _, port := range ports {
				for _, other := range reserved[protocol] {
					if port == other {
						return publicError(fmt.Sprintf("Порт %d/%s зарезервирован для %s", port, protocol, installed.Slug), domain.ErrConflict)
					}
				}
			}
		}
	}
	return nil
}

func installationPorts(slug string, params InstallParams) map[string][]int {
	if slug == QBittorrentSlug {
		return map[string][]int{"tcp": {params.WebPort, params.TorrentPort}, "udp": {params.TorrentPort}}
	}
	if !plexUsesBridge(params) {
		ports := make(map[string][]int)
		for _, binding := range plexHostPorts {
			ports[binding.protocol] = append(ports[binding.protocol], binding.port)
		}
		return ports
	}
	return map[string][]int{
		"tcp": {params.WebPort, params.DLNAPort},
		"udp": {params.DiscoveryPort, params.DiscoveryPort + 1, params.DiscoveryPort + 2, params.DiscoveryPort + 3, params.DLNAPort + 1, params.DLNAPort + 2},
	}
}

// plexUsesBridge reports whether the parameters belong to an installation
// created before Plex moved to the host network.
func plexUsesBridge(params InstallParams) bool {
	return params.DiscoveryPort != 0
}

func (service *Service) prepareDirectory(path string, writable bool) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path {
		return publicError("Путь должен быть абсолютным и не может быть корнем файловой системы: "+path, domain.ErrValidation)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return publicError("Не удалось создать каталог "+path, errors.Join(domain.ErrValidation, err))
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return publicError("Не удалось проверить каталог "+path, err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return publicError("Путь не является каталогом: "+path, domain.ErrValidation)
	}
	if resolved == service.appDir(QBittorrentSlug) || resolved == service.appDir(PlexSlug) || resolved == service.dataDir {
		return publicError("Каталог данных приложения должен отличаться от служебных каталогов HearthOS", domain.ErrValidation)
	}
	if writable {
		file, err := os.CreateTemp(resolved, ".hearthos-write-check-*")
		if err != nil {
			return publicError("Каталог недоступен для записи: "+path, errors.Join(domain.ErrValidation, err))
		}
		name := file.Name()
		_ = file.Close()
		_ = os.Remove(name)
	}
	return nil
}

func (service *Service) validateDataSeparation(slug string, params InstallParams) error {
	dataPath := params.DownloadPath
	protectedPaths := []string{service.appDir(slug)}
	if slug == PlexSlug {
		dataPath = params.MediaPath
		protectedPaths = append(protectedPaths, params.ConfigPath, params.TranscodePath)
	}
	if dataPath == "" {
		return nil
	}
	dataPath = resolvedOrCleanPath(dataPath)
	dataDir := resolvedOrCleanPath(service.dataDir)
	if pathWithin(dataDir, dataPath) {
		return publicError("Каталог загрузок или медиатеки не может содержать служебный каталог HearthOS", domain.ErrValidation)
	}
	for _, protectedPath := range protectedPaths {
		if protectedPath == "" {
			continue
		}
		if pathsOverlap(dataPath, resolvedOrCleanPath(protectedPath)) {
			return publicError("Каталог загрузок или медиатеки должен быть отделён от конфигурации приложения", domain.ErrValidation)
		}
	}
	return nil
}

func resolvedOrCleanPath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

func pathsOverlap(first, second string) bool {
	return pathWithin(first, second) || pathWithin(second, first)
}

func pathWithin(path, parent string) bool {
	relative, err := filepath.Rel(parent, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (service *Service) validateDeletePath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path {
		return publicError("Сохранён небезопасный путь данных; удаление отклонено", domain.ErrValidation)
	}
	resolved := resolvedOrCleanPath(path)
	dataDir := resolvedOrCleanPath(service.dataDir)
	if pathWithin(dataDir, resolved) || resolved == service.dataDir || resolved == service.appDir(QBittorrentSlug) || resolved == service.appDir(PlexSlug) {
		return publicError("Сохранённый путь указывает на служебный каталог; удаление отклонено", domain.ErrValidation)
	}
	return nil
}

func (service *Service) appDir(slug string) string {
	return filepath.Join(service.dataDir, "apps", slug)
}

func (service *Service) imageArchitecture() string {
	if service.architecture != "" {
		return service.architecture
	}
	return runtime.GOARCH
}

func (service *Service) saveInstallation(item Installation) error {
	item.Params.WebUIPassword = ""
	contents, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return err
	}
	contents = append(contents, '\n')
	appDir := service.appDir(item.Slug)
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(appDir, "installation.json"), contents, 0o600); err != nil {
		return err
	}
	service.installationMu.Lock()
	service.installations[item.Slug] = item
	service.installationMu.Unlock()
	return nil
}

func writeFileAtomic(path string, contents []byte, mode fs.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".hearthos-tmp-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func (service *Service) composePath(path string) string {
	if mapped, ok := mapHostPath(path, service.dataDir, service.hostDataDir); ok {
		return mapped
	}
	if mapped, ok := mapHostPath(path, "/testdata/media", service.hostMediaDir); ok {
		return mapped
	}
	return path
}

func mapHostPath(path, localRoot, hostRoot string) (string, bool) {
	if hostRoot == "" || !filepath.IsAbs(hostRoot) {
		return "", false
	}
	relative, err := filepath.Rel(localRoot, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.Join(hostRoot, relative), true
}

func (service *Service) renderCompose(definition Definition, params InstallParams) ([]byte, error) {
	environment := map[string]string{
		"PUID": strconv.Itoa(params.PUID),
		"PGID": strconv.Itoa(params.PGID),
		"TZ":   "Europe/Moscow",
	}
	volumes := []string{}
	ports := []string{}
	if definition.Slug == QBittorrentSlug {
		environment["WEBUI_PORT"] = "8080"
		environment["TORRENTING_PORT"] = "6881"
		volumes = append(volumes, service.composePath(filepath.Join(service.appDir(definition.Slug), "config"))+":/config", service.composePath(params.DownloadPath)+":"+params.DownloadPath)
		ports = append(ports,
			fmt.Sprintf("%d:8080/tcp", params.WebPort),
			fmt.Sprintf("%d:6881/tcp", params.TorrentPort),
			fmt.Sprintf("%d:6881/udp", params.TorrentPort),
		)
	} else {
		environment["VERSION"] = "docker"
		if params.ClaimToken != "" {
			environment["PLEX_CLAIM"] = params.ClaimToken
		}
		volumes = append(volumes,
			service.composePath(params.ConfigPath)+":/config",
			service.composePath(params.TranscodePath)+":/transcode",
			service.composePath(params.MediaPath)+":"+params.MediaPath+":ro",
		)
		if plexUsesBridge(params) {
			ports = append(ports,
				fmt.Sprintf("%d:32400/tcp", params.WebPort),
				fmt.Sprintf("%d:32410/udp", params.DiscoveryPort),
				fmt.Sprintf("%d:32412/udp", params.DiscoveryPort+1),
				fmt.Sprintf("%d:32413/udp", params.DiscoveryPort+2),
				fmt.Sprintf("%d:32414/udp", params.DiscoveryPort+3),
				fmt.Sprintf("%d:32469/tcp", params.DLNAPort),
				fmt.Sprintf("%d:1900/udp", params.DLNAPort+1),
				fmt.Sprintf("%d:5353/udp", params.DLNAPort+2),
			)
		}
	}
	application := map[string]any{
		"image":          definition.Image,
		"container_name": definition.ContainerName,
		"environment":    environment,
		"volumes":        volumes,
		"restart":        "unless-stopped",
		"labels": map[string]string{
			docker.ManagedLabel:    definition.Slug,
			"com.hearthos.project": definition.Project,
		},
	}
	if definition.Slug == PlexSlug && !plexUsesBridge(params) {
		// On a bridge network Plex advertises the container address, which LAN
		// clients cannot reach, so they fall back to the slow Plex Relay.
		application["network_mode"] = "host"
	} else {
		application["ports"] = ports
	}
	document := map[string]any{
		"services": map[string]any{definition.Slug: application},
	}
	return yaml.Marshal(document)
}
