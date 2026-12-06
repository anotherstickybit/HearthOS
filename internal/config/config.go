package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	defaultConfigPath        = "./data/config.yaml"
	defaultListenAddr        = "127.0.0.1:8080"
	defaultDataDir           = "./data"
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 15 * time.Second
	defaultWriteTimeout      = 30 * time.Second
	defaultIdleTimeout       = 60 * time.Second
	defaultShutdownTimeout   = 10 * time.Second
	defaultMetricsInterval   = 2 * time.Second
	defaultSessionTTL        = 12 * time.Hour
	defaultUploadLimit       = int64(1 << 30)
)

type Config struct {
	Server  ServerConfig  `yaml:"server"`
	DataDir string        `yaml:"data_dir"`
	Log     LogConfig     `yaml:"log"`
	Metrics MetricsConfig `yaml:"metrics"`
	Auth    AuthConfig    `yaml:"auth"`
	Files   FilesConfig   `yaml:"files"`
}

type ServerConfig struct {
	ListenAddr        string        `yaml:"listen_address"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout"`
	ReadTimeout       time.Duration `yaml:"read_timeout"`
	WriteTimeout      time.Duration `yaml:"write_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout"`
	ShutdownTimeout   time.Duration `yaml:"shutdown_timeout"`
}

type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

type MetricsConfig struct {
	RefreshInterval time.Duration `yaml:"refresh_interval"`
	DiskPaths       []string      `yaml:"disk_paths"`
}

type AuthConfig struct {
	SessionTTL    time.Duration `yaml:"session_ttl"`
	SecureCookies bool          `yaml:"secure_cookies"`
}

type FilesConfig struct {
	AllowedRoots   []string `yaml:"allowed_roots"`
	MaxUploadBytes int64    `yaml:"max_upload_bytes"`
}

func Load() (Config, error) {
	path := defaultConfigPath
	required := false
	if value, ok := os.LookupEnv("HEARTHOS_CONFIG"); ok {
		path = value
		required = true
	}
	return load(path, required, os.LookupEnv)
}

func defaultConfig() Config {
	return Config{
		Server: ServerConfig{
			ListenAddr:        defaultListenAddr,
			ReadHeaderTimeout: defaultReadHeaderTimeout,
			ReadTimeout:       defaultReadTimeout,
			WriteTimeout:      defaultWriteTimeout,
			IdleTimeout:       defaultIdleTimeout,
			ShutdownTimeout:   defaultShutdownTimeout,
		},
		DataDir: defaultDataDir,
		Log: LogConfig{
			Level:  "info",
			Format: "text",
		},
		Metrics: MetricsConfig{
			RefreshInterval: defaultMetricsInterval,
			DiskPaths:       []string{"/"},
		},
		Auth: AuthConfig{
			SessionTTL: defaultSessionTTL,
		},
		Files: FilesConfig{
			AllowedRoots:   []string{"./testdata/media"},
			MaxUploadBytes: defaultUploadLimit,
		},
	}
}

func load(path string, required bool, lookupEnv func(string) (string, bool)) (Config, error) {
	cfg := defaultConfig()
	if strings.TrimSpace(path) == "" {
		return Config{}, fmt.Errorf("config path must not be empty")
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		if !required && errors.Is(err, os.ErrNotExist) {
			return applyEnvironment(cfg, lookupEnv)
		}
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	decoder.KnownFields(true)
	decodeErr := decoder.Decode(&cfg)
	if decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
		return Config{}, fmt.Errorf("parse config %q: %w", path, decodeErr)
	}
	if decodeErr == nil {
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			if err != nil {
				return Config{}, fmt.Errorf("parse config %q: %w", path, err)
			}
			return Config{}, fmt.Errorf("parse config %q: multiple YAML documents are not supported", path)
		}
	}

	return applyEnvironment(cfg, lookupEnv)
}

func applyEnvironment(cfg Config, lookupEnv func(string) (string, bool)) (Config, error) {
	stringOverrides := []struct {
		name   string
		target *string
	}{
		{name: "HEARTHOS_LISTEN_ADDR", target: &cfg.Server.ListenAddr},
		{name: "HEARTHOS_DATA_DIR", target: &cfg.DataDir},
		{name: "HEARTHOS_LOG_LEVEL", target: &cfg.Log.Level},
		{name: "HEARTHOS_LOG_FORMAT", target: &cfg.Log.Format},
	}
	for _, override := range stringOverrides {
		if value, ok := lookupEnv(override.name); ok {
			*override.target = value
		}
	}

	durationOverrides := []struct {
		name   string
		target *time.Duration
	}{
		{name: "HEARTHOS_READ_HEADER_TIMEOUT", target: &cfg.Server.ReadHeaderTimeout},
		{name: "HEARTHOS_READ_TIMEOUT", target: &cfg.Server.ReadTimeout},
		{name: "HEARTHOS_WRITE_TIMEOUT", target: &cfg.Server.WriteTimeout},
		{name: "HEARTHOS_IDLE_TIMEOUT", target: &cfg.Server.IdleTimeout},
		{name: "HEARTHOS_SHUTDOWN_TIMEOUT", target: &cfg.Server.ShutdownTimeout},
		{name: "HEARTHOS_METRICS_REFRESH_INTERVAL", target: &cfg.Metrics.RefreshInterval},
		{name: "HEARTHOS_AUTH_SESSION_TTL", target: &cfg.Auth.SessionTTL},
	}
	for _, override := range durationOverrides {
		if value, ok := lookupEnv(override.name); ok {
			parsed, err := time.ParseDuration(value)
			if err != nil {
				return Config{}, fmt.Errorf("invalid %s value %q: %w", override.name, value, err)
			}
			*override.target = parsed
		}
	}
	if value, ok := lookupEnv("HEARTHOS_METRICS_DISK_PATHS"); ok {
		cfg.Metrics.DiskPaths = splitList(value)
	}
	if value, ok := lookupEnv("HEARTHOS_FILES_ALLOWED_ROOTS"); ok {
		cfg.Files.AllowedRoots = splitList(value)
	}
	if value, ok := lookupEnv("HEARTHOS_AUTH_SECURE_COOKIES"); ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("invalid HEARTHOS_AUTH_SECURE_COOKIES value %q: %w", value, err)
		}
		cfg.Auth.SecureCookies = parsed
	}
	if value, ok := lookupEnv("HEARTHOS_FILES_MAX_UPLOAD_BYTES"); ok {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid HEARTHOS_FILES_MAX_UPLOAD_BYTES value %q: %w", value, err)
		}
		cfg.Files.MaxUploadBytes = parsed
	}

	if err := validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validate(cfg Config) error {
	_, port, err := net.SplitHostPort(cfg.Server.ListenAddr)
	if err != nil {
		return fmt.Errorf("invalid server.listen_address %q: %w", cfg.Server.ListenAddr, err)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return fmt.Errorf("invalid server.listen_address %q: port must be between 1 and 65535", cfg.Server.ListenAddr)
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		return fmt.Errorf("data_dir must not be empty")
	}

	timeouts := []struct {
		name  string
		value time.Duration
	}{
		{name: "server.read_header_timeout", value: cfg.Server.ReadHeaderTimeout},
		{name: "server.read_timeout", value: cfg.Server.ReadTimeout},
		{name: "server.write_timeout", value: cfg.Server.WriteTimeout},
		{name: "server.idle_timeout", value: cfg.Server.IdleTimeout},
		{name: "server.shutdown_timeout", value: cfg.Server.ShutdownTimeout},
	}
	for _, timeout := range timeouts {
		if timeout.value <= 0 {
			return fmt.Errorf("%s must be greater than zero", timeout.name)
		}
	}
	if cfg.Metrics.RefreshInterval <= 0 {
		return fmt.Errorf("metrics.refresh_interval must be greater than zero")
	}
	if len(cfg.Metrics.DiskPaths) == 0 {
		return fmt.Errorf("metrics.disk_paths must contain at least one path")
	}
	for _, path := range cfg.Metrics.DiskPaths {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("metrics.disk_paths must not contain empty paths")
		}
	}
	if cfg.Auth.SessionTTL <= 0 {
		return fmt.Errorf("auth.session_ttl must be greater than zero")
	}
	if cfg.Files.MaxUploadBytes <= 0 {
		return fmt.Errorf("files.max_upload_bytes must be greater than zero")
	}
	if len(cfg.Files.AllowedRoots) == 0 {
		return fmt.Errorf("files.allowed_roots must contain at least one path")
	}
	for _, path := range cfg.Files.AllowedRoots {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("files.allowed_roots must not contain empty paths")
		}
	}

	if _, err := cfg.Log.SlogLevel(); err != nil {
		return err
	}
	if cfg.Log.Format != "text" && cfg.Log.Format != "json" {
		return fmt.Errorf("log.format must be either text or json")
	}
	return nil
}

func splitList(value string) []string {
	var values []string
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			values = append(values, item)
		}
	}
	return values
}

func (cfg LogConfig) SlogLevel() (slog.Level, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return slog.LevelInfo, fmt.Errorf("invalid log.level %q: %w", cfg.Level, err)
	}
	return level, nil
}
