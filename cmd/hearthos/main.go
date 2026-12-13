package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"hearthos/internal/apps"
	"hearthos/internal/auth"
	"hearthos/internal/backup"
	"hearthos/internal/config"
	"hearthos/internal/docker"
	"hearthos/internal/files"
	"hearthos/internal/media"
	"hearthos/internal/metrics"
	"hearthos/internal/plex"
	"hearthos/internal/server"
	"hearthos/internal/settings"
	"hearthos/internal/torrent"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Printf("HearthOS %s\n", version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logger, err := newLogger(cfg.Log)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return fmt.Errorf("create data directory %q: %w", cfg.DataDir, err)
	}

	dockerClient, err := docker.New()
	if err != nil {
		return err
	}
	defer func() { _ = dockerClient.Close() }()
	applicationService, err := apps.NewServiceWithCompose(dockerClient, cfg.DataDir, apps.NewExecCompose(), runtime.GOARCH)
	if err != nil {
		return fmt.Errorf("initialize application installations: %w", err)
	}
	applicationService.SetHostPaths(os.Getenv("HEARTHOS_HOST_DATA_DIR"), os.Getenv("HEARTHOS_HOST_MEDIA_DIR"))
	backupService, err := backup.NewService(cfg.DataDir, applicationService)
	if err != nil {
		return fmt.Errorf("initialize backups: %w", err)
	}

	normalizedRoots, err := files.NormalizeRoots(cfg.Files.AllowedRoots)
	if err != nil {
		return fmt.Errorf("initialize file roots: %w", err)
	}
	rootPaths := make([]string, 0, len(normalizedRoots))
	for _, root := range normalizedRoots {
		rootPaths = append(rootPaths, root.Path)
	}
	mediaMapping := settings.MediaMapping{MoviesCategory: "movies", SeriesCategory: "series"}
	if len(rootPaths) > 0 {
		mediaMapping.MoviesRoot = filepath.Join(rootPaths[0], "movies")
		mediaMapping.SeriesRoot = filepath.Join(rootPaths[0], "series")
	}
	settingsService, err := settings.New(cfg.DataDir, settings.Values{
		AllowedRoots:    rootPaths,
		RefreshInterval: cfg.Metrics.RefreshInterval,
		QBittorrent: settings.Integration{
			URL:      environmentDefault("HEARTHOS_QBITTORRENT_URL", "http://127.0.0.1:8081"),
			Username: os.Getenv("HEARTHOS_QBITTORRENT_USERNAME"), Password: os.Getenv("HEARTHOS_QBITTORRENT_PASSWORD"),
		},
		Plex: settings.Integration{
			URL: environmentDefault("HEARTHOS_PLEX_URL", "http://127.0.0.1:32400"), Token: os.Getenv("HEARTHOS_PLEX_TOKEN"),
		},
		Media: mediaMapping,
	})
	if err != nil {
		return fmt.Errorf("initialize settings: %w", err)
	}
	applicationService.SetIntegrationSettings(settingsService)
	applicationService.SetQBittorrentBootstrapHost(environmentDefault("HEARTHOS_QBITTORRENT_BOOTSTRAP_HOST", "127.0.0.1"))
	currentSettings := settingsService.Get()
	fileService, err := files.New(currentSettings.AllowedRoots, cfg.Files.MaxUploadBytes)
	if err != nil {
		return fmt.Errorf("initialize file manager: %w", err)
	}
	authService, err := auth.New(cfg.DataDir, cfg.Auth.SessionTTL, cfg.Auth.SecureCookies)
	if err != nil {
		return fmt.Errorf("initialize authentication: %w", err)
	}

	mediaService, err := media.NewService(media.Options{
		DataDir: cfg.DataDir, Settings: settingsService,
		TorrentFactory: func(integration settings.Integration) (torrent.Client, error) {
			return torrent.NewQBittorrent(torrent.Config{URL: integration.URL, Username: integration.Username, Password: integration.Password})
		},
		PlexFactory: func(integration settings.Integration) (plex.Client, error) {
			return plex.New(plex.Config{URL: integration.URL, Token: integration.Token})
		},
		Logger: logger,
	})
	if err != nil {
		return fmt.Errorf("initialize media automation: %w", err)
	}
	mediaContext, stopMedia := context.WithCancel(ctx)
	mediaDone := make(chan struct{})
	go func() {
		defer close(mediaDone)
		mediaService.Run(mediaContext)
	}()
	defer func() {
		stopMedia()
		<-mediaDone
	}()

	metricsService := metrics.NewService(metrics.NewSystemProvider(cfg.Metrics.DiskPaths), currentSettings.RefreshInterval)
	metricsContext, stopMetrics := context.WithCancel(ctx)
	metricsDone := make(chan struct{})
	go func() {
		defer close(metricsDone)
		metricsService.Run(metricsContext)
	}()
	defer func() {
		stopMetrics()
		<-metricsDone
	}()

	httpHandler, err := server.NewHandler(server.Options{
		Logger:       logger,
		Version:      version,
		Metrics:      metricsService,
		Applications: applicationService,
		Auth:         authService,
		Settings:     settingsService,
		Files:        fileService,
		Media:        mediaService,
		Backups:      backupService,
		SetupChecker: newSetupChecker(dockerClient, cfg.DataDir),
		HealthChecker: server.HealthCheckerFunc(func(context.Context) error {
			_, err := os.Stat(cfg.DataDir)
			return err
		}),
	})
	if err != nil {
		return fmt.Errorf("create HTTP handler: %w", err)
	}
	httpServer := &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           httpHandler,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		MaxHeaderBytes:    32 << 10,
		ReadTimeout:       cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
	}

	serverError := make(chan error, 1)
	go func() {
		logger.Info("server started", "address", cfg.Server.ListenAddr, "data_dir", cfg.DataDir)
		serverError <- httpServer.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
		defer cancel()
		if err := httpServer.Shutdown(shutdownContext); err != nil {
			_ = httpServer.Close()
			serveErr := <-serverError
			if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				return errors.Join(fmt.Errorf("shut down HTTP server: %w", err), fmt.Errorf("serve HTTP: %w", serveErr))
			}
			return fmt.Errorf("shut down HTTP server: %w", err)
		}
		if err := <-serverError; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
		logger.Info("server stopped gracefully")
		return nil
	case err := <-serverError:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	}
}

func environmentDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func newLogger(cfg config.LogConfig) (*slog.Logger, error) {
	level, err := cfg.SlogLevel()
	if err != nil {
		return nil, err
	}
	options := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	if cfg.Format == "json" {
		handler = slog.NewJSONHandler(os.Stdout, options)
	} else {
		handler = slog.NewTextHandler(os.Stdout, options)
	}
	return slog.New(handler), nil
}
