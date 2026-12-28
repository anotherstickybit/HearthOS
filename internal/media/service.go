package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hearthos/internal/domain"
	"hearthos/internal/plex"
	"hearthos/internal/settings"
	"hearthos/internal/torrent"

	"github.com/shirou/gopsutil/v4/disk"
)

const maxImportHistory = 1000

type TorrentFactory func(settings.Integration) (torrent.Client, error)
type PlexFactory func(settings.Integration) (plex.Client, error)

type Options struct {
	DataDir        string
	Settings       *settings.Service
	TorrentFactory TorrentFactory
	PlexFactory    PlexFactory
	Interval       time.Duration
	Logger         *slog.Logger
}

type Service struct {
	settings       *settings.Service
	torrentFactory TorrentFactory
	plexFactory    PlexFactory
	interval       time.Duration
	logger         *slog.Logger
	path           string
	operationMu    sync.Mutex
	mu             sync.RWMutex
	records        map[string]ImportRecord
}

type publicError struct {
	message string
	err     error
}

func (err publicError) Error() string         { return err.err.Error() }
func (err publicError) Unwrap() error         { return err.err }
func (err publicError) PublicMessage() string { return err.message }

func userError(message string, err error) error {
	return publicError{message: message, err: err}
}

func NewService(options Options) (*Service, error) {
	if options.Settings == nil || options.TorrentFactory == nil || options.PlexFactory == nil {
		return nil, fmt.Errorf("media settings and client factories are required")
	}
	if options.Interval <= 0 {
		options.Interval = 2 * time.Second
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	service := &Service{
		settings: options.Settings, torrentFactory: options.TorrentFactory, plexFactory: options.PlexFactory,
		interval: options.Interval, logger: options.Logger,
		path: filepath.Join(options.DataDir, "media", "imports.json"), records: make(map[string]ImportRecord),
	}
	if err := service.load(); err != nil {
		return nil, err
	}
	return service, nil
}

func (service *Service) CategoryMapping() settings.MediaMapping {
	return service.settings.Get().Media
}

func (service *Service) Snapshot(ctx context.Context) (DownloadsSnapshot, error) {
	client, err := service.torrentClient()
	if err != nil {
		return DownloadsSnapshot{}, err
	}
	items, err := client.List(ctx)
	if err != nil {
		return DownloadsSnapshot{}, service.torrentError(err)
	}
	transfer, err := client.TransferInfo(ctx)
	if err != nil {
		return DownloadsSnapshot{}, service.torrentError(err)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].AddedAt.After(items[j].AddedAt) })
	return DownloadsSnapshot{Downloads: items, Transfer: transfer, Imports: service.Imports(), Media: service.settings.Get().Media}, nil
}

func (service *Service) AddMagnet(ctx context.Context, magnet, category string) error {
	parsed, err := url.Parse(strings.TrimSpace(magnet))
	if err != nil || parsed.Scheme != "magnet" {
		return userError("Укажите корректную magnet-ссылку.", domain.ErrValidation)
	}
	infoHash := ""
	for _, value := range parsed.Query()["xt"] {
		if strings.HasPrefix(value, "urn:btih:") {
			infoHash = strings.TrimPrefix(value, "urn:btih:")
			break
		}
	}
	if !validHash(infoHash) {
		return userError("Magnet-ссылка должна содержать корректный BitTorrent info-hash.", domain.ErrValidation)
	}
	mapping, err := service.mappingForCategory(category)
	if err != nil {
		return err
	}
	client, err := service.torrentClient()
	if err != nil {
		return err
	}
	if err := client.AddMagnet(ctx, magnet, torrent.AddOptions{Category: category, SavePath: rootForCategory(mapping, category)}); err != nil {
		return service.torrentError(err)
	}
	return nil
}

func (service *Service) AddFile(ctx context.Context, name string, contents io.Reader, category string) error {
	if !strings.EqualFold(filepath.Ext(name), ".torrent") || strings.ContainsAny(name, "/\\\x00") {
		return userError("Выберите файл с расширением .torrent.", domain.ErrValidation)
	}
	mapping, err := service.mappingForCategory(category)
	if err != nil {
		return err
	}
	client, err := service.torrentClient()
	if err != nil {
		return err
	}
	if err := client.AddFile(ctx, name, contents, torrent.AddOptions{Category: category, SavePath: rootForCategory(mapping, category)}); err != nil {
		return service.torrentError(err)
	}
	return nil
}

func (service *Service) Remove(ctx context.Context, hash, confirmation string, deleteData bool) error {
	if !validHash(hash) {
		return userError("Некорректный идентификатор загрузки.", domain.ErrValidation)
	}
	if deleteData && confirmation != hash {
		return userError("Для удаления файлов введите идентификатор загрузки в поле подтверждения.", domain.ErrValidation)
	}
	client, err := service.torrentClient()
	if err != nil {
		return err
	}
	if err := client.Remove(ctx, hash, deleteData); err != nil {
		return service.torrentError(err)
	}
	return nil
}

func (service *Service) Pause(ctx context.Context, hash string) error {
	return service.changeState(ctx, hash, true)
}

func (service *Service) Resume(ctx context.Context, hash string) error {
	return service.changeState(ctx, hash, false)
}

func (service *Service) changeState(ctx context.Context, hash string, pause bool) error {
	if !validHash(hash) {
		return userError("Некорректный идентификатор загрузки.", domain.ErrValidation)
	}
	client, err := service.torrentClient()
	if err != nil {
		return err
	}
	if pause {
		err = client.Pause(ctx, hash)
	} else {
		err = client.Resume(ctx, hash)
	}
	if err != nil {
		return service.torrentError(err)
	}
	return nil
}

func (service *Service) SetSpeedLimits(ctx context.Context, download, upload int64) error {
	if download < 0 || upload < 0 {
		return userError("Лимит скорости не может быть отрицательным. Ноль отключает ограничение.", domain.ErrValidation)
	}
	client, err := service.torrentClient()
	if err != nil {
		return err
	}
	if err := client.SetSpeedLimits(ctx, download, upload); err != nil {
		return service.torrentError(err)
	}
	return nil
}

func (service *Service) Summary() MediaSummary {
	values := service.settings.Get()
	summary := MediaSummary{Recent: service.Imports()}
	if len(summary.Recent) > 10 {
		summary.Recent = summary.Recent[:10]
	}
	seen := make(map[string]bool)
	for _, root := range []string{values.Media.MoviesRoot, values.Media.SeriesRoot} {
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		storage := MediaStorage{Root: root}
		usage, err := usageWithMissingRoot(root)
		if err != nil {
			storage.Error = "Не удалось определить свободное место."
		} else {
			storage.Total, storage.Free, storage.Used = usage.Total, usage.Free, usage.Used
			storage.Percent, storage.Available = usage.UsedPercent, true
		}
		summary.Storage = append(summary.Storage, storage)
	}
	return summary
}

func usageWithMissingRoot(root string) (*disk.UsageStat, error) {
	probe := filepath.Clean(root)
	for {
		usage, err := disk.Usage(probe)
		if err == nil || !errors.Is(err, os.ErrNotExist) {
			return usage, err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return nil, err
		}
		probe = parent
	}
}

func (service *Service) Run(ctx context.Context) {
	delay := time.Duration(0)
	failures := 0
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
		if err := service.ProcessOnce(ctx); err != nil && ctx.Err() == nil {
			failures++
			service.logger.Warn("media automation pass failed", "error", err, "retry_delay", service.backoff(failures))
		} else {
			failures = 0
		}
		delay = service.backoff(failures)
	}
}

func (service *Service) backoff(failures int) time.Duration {
	if failures <= 0 {
		return service.interval
	}
	delay := service.interval
	for range min(failures-1, 6) {
		delay *= 2
	}
	return min(delay, time.Minute)
}

func (service *Service) ProcessOnce(ctx context.Context) error {
	service.operationMu.Lock()
	defer service.operationMu.Unlock()
	client, err := service.torrentClient()
	if err != nil {
		return err
	}
	items, err := client.List(ctx)
	if err != nil {
		return service.torrentError(err)
	}
	var failures []error
	for _, item := range items {
		if !item.Complete() {
			continue
		}
		record, exists := service.record(item.Hash)
		if exists && (record.State == ImportFailed || record.State == ImportScanFailed || (record.State == ImportImported && !record.ScannedAt.IsZero())) {
			continue
		}
		if _, err := service.mappingForCategory(item.Category); err != nil {
			continue
		}
		if err := service.importTorrent(ctx, item); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (service *Service) Retry(ctx context.Context, hash string) error {
	service.operationMu.Lock()
	defer service.operationMu.Unlock()
	record, ok := service.record(hash)
	if !ok {
		return userError("Запись импорта не найдена.", domain.ErrNotFound)
	}
	if record.State != ImportFailed && record.State != ImportScanFailed {
		return userError("Повтор доступен только для импорта с ошибкой.", domain.ErrConflict)
	}
	if record.State == ImportScanFailed {
		return service.scan(ctx, record)
	}
	client, err := service.torrentClient()
	if err != nil {
		return err
	}
	items, err := client.List(ctx)
	if err != nil {
		return service.torrentError(err)
	}
	for _, item := range items {
		if item.Hash == hash {
			record.State = ImportPending
			record.Error = ""
			if err := service.saveRecord(record); err != nil {
				return err
			}
			return service.importTorrent(ctx, item)
		}
	}
	return userError("Загрузка больше отсутствует в qBittorrent. Восстановите её перед повтором импорта.", domain.ErrUnavailable)
}

func (service *Service) Imports() []ImportRecord {
	service.mu.RLock()
	defer service.mu.RUnlock()
	items := make([]ImportRecord, 0, len(service.records))
	for _, record := range service.records {
		items = append(items, record)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

func (service *Service) record(hash string) (ImportRecord, bool) {
	service.mu.RLock()
	defer service.mu.RUnlock()
	record, ok := service.records[hash]
	return record, ok
}

func (service *Service) mappingForCategory(category string) (settings.MediaMapping, error) {
	mapping := service.settings.Get().Media
	if category == mapping.MoviesCategory && mapping.MoviesRoot != "" {
		return mapping, nil
	}
	if category == mapping.SeriesCategory && mapping.SeriesRoot != "" {
		return mapping, nil
	}
	return settings.MediaMapping{}, userError("Выберите настроенную категорию фильмов или сериалов.", domain.ErrValidation)
}

func rootForCategory(mapping settings.MediaMapping, category string) string {
	if category == mapping.SeriesCategory {
		return mapping.SeriesRoot
	}
	return mapping.MoviesRoot
}

func (service *Service) torrentClient() (torrent.Client, error) {
	integration := service.settings.Get().QBittorrent
	if integration.URL == "" {
		return nil, userError("Укажите адрес qBittorrent в настройках интеграций.", domain.ErrUnavailable)
	}
	client, err := service.torrentFactory(integration)
	if err != nil {
		return nil, userError("Некорректные параметры подключения qBittorrent.", err)
	}
	return client, nil
}

func (service *Service) plexClient() (plex.Client, error) {
	integration := service.settings.Get().Plex
	if integration.URL == "" {
		return nil, userError("Укажите адрес Plex в настройках интеграций.", domain.ErrUnavailable)
	}
	client, err := service.plexFactory(integration)
	if err != nil {
		return nil, userError("Некорректные параметры подключения Plex.", err)
	}
	return client, nil
}

func (service *Service) torrentError(err error) error {
	if torrent.IsAuthentication(err) {
		return userError("qBittorrent отклонил имя пользователя или пароль.", errors.Join(domain.ErrForbidden, err))
	}
	return userError("qBittorrent недоступен. Проверьте контейнер и параметры подключения.", errors.Join(domain.ErrUnavailable, err))
}

func validHash(hash string) bool {
	if len(hash) != 32 && len(hash) != 40 && len(hash) != 64 {
		return false
	}
	for _, character := range hash {
		valid := (character >= '0' && character <= '9') || (character >= 'a' && character <= 'f') || (character >= 'A' && character <= 'F') || (len(hash) == 32 && character >= 'G' && character <= 'Z')
		if !valid {
			return false
		}
	}
	return true
}

func (service *Service) load() error {
	contents, err := os.ReadFile(service.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read media import records: %w", err)
	}
	var records []ImportRecord
	if err := json.Unmarshal(contents, &records); err != nil {
		return fmt.Errorf("decode media import records: %w", err)
	}
	for _, record := range records {
		if !validHash(record.Hash) {
			return fmt.Errorf("decode media import records: invalid hash")
		}
		service.records[record.Hash] = record
	}
	return nil
}

func (service *Service) saveRecord(record ImportRecord) error {
	record.UpdatedAt = time.Now().UTC()
	service.mu.Lock()
	defer service.mu.Unlock()
	service.records[record.Hash] = record
	items := make([]ImportRecord, 0, len(service.records))
	for _, item := range service.records {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.Before(items[j].CreatedAt) })
	if len(items) > maxImportHistory {
		items = items[len(items)-maxImportHistory:]
	}
	contents, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return fmt.Errorf("encode media import records: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(service.path), 0o700); err != nil {
		return fmt.Errorf("create media state directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(service.path), ".imports-*.tmp")
	if err != nil {
		return fmt.Errorf("create media import state: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write media import state: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync media import state: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, service.path); err != nil {
		return fmt.Errorf("commit media import state: %w", err)
	}
	return nil
}
