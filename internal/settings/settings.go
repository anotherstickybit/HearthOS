package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hearthos/internal/domain"
)

type Values struct {
	AllowedRoots    []string      `json:"allowed_roots"`
	RefreshInterval time.Duration `json:"-"`
	RefreshSeconds  int64         `json:"refresh_interval_seconds"`
	QBittorrent     Integration   `json:"qbittorrent"`
	Plex            Integration   `json:"plex"`
	Media           MediaMapping  `json:"media"`
}

type MediaMapping struct {
	MoviesCategory string `json:"movies_category"`
	MoviesRoot     string `json:"movies_root"`
	SeriesCategory string `json:"series_category"`
	SeriesRoot     string `json:"series_root"`
}

type Integration struct {
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Token    string `json:"token,omitempty"`
}

type PublicIntegration struct {
	URL         string `json:"url"`
	Username    string `json:"username,omitempty"`
	HasPassword bool   `json:"has_password"`
	HasToken    bool   `json:"has_token"`
}

type PublicValues struct {
	AllowedRoots    []string          `json:"allowed_roots"`
	RefreshInterval time.Duration     `json:"-"`
	RefreshSeconds  int64             `json:"refresh_interval_seconds"`
	QBittorrent     PublicIntegration `json:"qbittorrent"`
	Plex            PublicIntegration `json:"plex"`
	Media           MediaMapping      `json:"media"`
}

type Service struct {
	path   string
	mu     sync.RWMutex
	values Values
}

func New(dataDir string, defaults Values) (*Service, error) {
	service := &Service{path: filepath.Join(dataDir, "settings.json")}
	contents, err := os.ReadFile(service.path)
	if errors.Is(err, os.ErrNotExist) {
		defaults = normalize(defaults)
		if err := validate(defaults); err != nil {
			return nil, fmt.Errorf("validate default settings: %w", err)
		}
		service.values = defaults
		return service, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	if err := json.Unmarshal(contents, &defaults); err != nil {
		return nil, fmt.Errorf("decode settings: %w", err)
	}
	defaults = normalize(defaults)
	if err := validate(defaults); err != nil {
		return nil, fmt.Errorf("decode settings: %w", err)
	}
	service.values = defaults
	return service, nil
}

func (service *Service) Get() Values {
	service.mu.RLock()
	defer service.mu.RUnlock()
	return cloneValues(service.values)
}

func (service *Service) Public() PublicValues {
	values := service.Get()
	return PublicValues{
		AllowedRoots:    append([]string{}, values.AllowedRoots...),
		RefreshInterval: values.RefreshInterval,
		RefreshSeconds:  values.RefreshSeconds,
		QBittorrent: PublicIntegration{
			URL:         values.QBittorrent.URL,
			Username:    values.QBittorrent.Username,
			HasPassword: values.QBittorrent.Password != "",
		},
		Plex: PublicIntegration{
			URL:      values.Plex.URL,
			HasToken: values.Plex.Token != "",
		},
		Media: values.Media,
	}
}

func (service *Service) UpdateGeneral(allowedRoots []string, refreshInterval time.Duration) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	updated := cloneValues(service.values)
	updated.AllowedRoots = append([]string{}, allowedRoots...)
	updated.RefreshInterval = refreshInterval
	updated.RefreshSeconds = int64(refreshInterval / time.Second)
	updated = normalize(updated)
	if err := validate(updated); err != nil {
		return err
	}
	return service.saveLocked(updated)
}

func (service *Service) UpdateIntegrations(qbittorrent, plex Integration) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	updated := cloneValues(service.values)
	if qbittorrent.Password == "" {
		qbittorrent.Password = updated.QBittorrent.Password
	}
	if plex.Token == "" {
		plex.Token = updated.Plex.Token
	}
	updated.QBittorrent = qbittorrent
	updated.Plex = plex
	updated = normalize(updated)
	if err := validate(updated); err != nil {
		return err
	}
	return service.saveLocked(updated)
}

func (service *Service) UpdateMedia(mapping MediaMapping) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	updated := cloneValues(service.values)
	updated.Media = mapping
	updated = normalize(updated)
	if err := validate(updated); err != nil {
		return err
	}
	return service.saveLocked(updated)
}

func (service *Service) saveLocked(values Values) error {
	contents, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(service.path), 0o700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(service.path), ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create settings: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("secure settings: %w", err)
	}
	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write settings: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync settings: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close settings: %w", err)
	}
	if err := os.Rename(temporaryPath, service.path); err != nil {
		return fmt.Errorf("commit settings: %w", err)
	}
	service.values = cloneValues(values)
	return nil
}

func normalize(values Values) Values {
	if values.RefreshInterval <= 0 && values.RefreshSeconds > 0 {
		values.RefreshInterval = time.Duration(values.RefreshSeconds) * time.Second
	}
	if values.RefreshSeconds <= 0 && values.RefreshInterval > 0 {
		values.RefreshSeconds = int64(values.RefreshInterval / time.Second)
	}
	values.AllowedRoots = cleanRoots(values.AllowedRoots)
	values.QBittorrent.URL = strings.TrimSpace(values.QBittorrent.URL)
	values.QBittorrent.Username = strings.TrimSpace(values.QBittorrent.Username)
	values.Plex.URL = strings.TrimSpace(values.Plex.URL)
	values.Media.MoviesCategory = strings.TrimSpace(values.Media.MoviesCategory)
	values.Media.SeriesCategory = strings.TrimSpace(values.Media.SeriesCategory)
	if values.Media.MoviesCategory == "" {
		values.Media.MoviesCategory = "movies"
	}
	if values.Media.SeriesCategory == "" {
		values.Media.SeriesCategory = "series"
	}
	values.Media.MoviesRoot = cleanOptionalRoot(values.Media.MoviesRoot)
	values.Media.SeriesRoot = cleanOptionalRoot(values.Media.SeriesRoot)
	return values
}

func validate(values Values) error {
	if values.RefreshInterval < time.Second || values.RefreshInterval > time.Hour {
		return fmt.Errorf("refresh interval must be between 1s and 1h: %w", domain.ErrValidation)
	}
	if values.RefreshInterval%time.Second != 0 {
		return fmt.Errorf("refresh interval must use whole seconds: %w", domain.ErrValidation)
	}
	if len(values.AllowedRoots) == 0 {
		return fmt.Errorf("at least one allowed file root is required: %w", domain.ErrValidation)
	}
	seen := make(map[string]struct{}, len(values.AllowedRoots))
	for _, root := range values.AllowedRoots {
		if !filepath.IsAbs(root) {
			return fmt.Errorf("allowed file root %q is not absolute: %w", root, domain.ErrValidation)
		}
		cleaned := filepath.Clean(root)
		if _, exists := seen[cleaned]; exists {
			return fmt.Errorf("allowed file root %q is duplicated: %w", root, domain.ErrValidation)
		}
		seen[cleaned] = struct{}{}
	}
	if err := validateIntegrationURL("qbittorrent", values.QBittorrent.URL); err != nil {
		return err
	}
	if err := validateIntegrationURL("plex", values.Plex.URL); err != nil {
		return err
	}
	if values.Media.MoviesCategory == values.Media.SeriesCategory {
		return fmt.Errorf("movie and series categories must differ: %w", domain.ErrValidation)
	}
	for _, mapping := range []struct {
		name string
		root string
	}{{"movies", values.Media.MoviesRoot}, {"series", values.Media.SeriesRoot}} {
		if mapping.root == "" {
			continue
		}
		if !filepath.IsAbs(mapping.root) {
			return fmt.Errorf("%s media root must be absolute: %w", mapping.name, domain.ErrValidation)
		}
		contained := false
		for _, allowed := range values.AllowedRoots {
			if withinRoot(allowed, mapping.root) {
				contained = true
				break
			}
		}
		if !contained {
			return fmt.Errorf("%s media root must be inside an allowed file root: %w", mapping.name, domain.ErrValidation)
		}
	}
	return nil
}

func withinRoot(root, candidate string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func cleanOptionalRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	return filepath.Clean(root)
}

func validateIntegrationURL(name, value string) error {
	if value == "" {
		return nil
	}
	parsed, err := url.ParseRequestURI(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%s URL must be an absolute HTTP(S) URL: %w", name, domain.ErrValidation)
	}
	return nil
}

func cleanRoots(roots []string) []string {
	cleaned := make([]string, 0, len(roots))
	for _, root := range roots {
		if root = strings.TrimSpace(root); root != "" {
			cleaned = append(cleaned, filepath.Clean(root))
		}
	}
	return cleaned
}

func cloneValues(values Values) Values {
	values.AllowedRoots = append([]string{}, values.AllowedRoots...)
	return values
}
