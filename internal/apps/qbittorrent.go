package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hearthos/internal/domain"
	"hearthos/internal/settings"
	"hearthos/internal/torrent"
)

const (
	defaultQBittorrentTimeout      = 90 * time.Second
	defaultQBittorrentPollInterval = 500 * time.Millisecond
	maxQBittorrentStartupLogs      = 1 << 20
)

var qbittorrentTemporaryPasswordPattern = regexp.MustCompile(`(?m)temporary password is provided for this session:[ \t]*([^\s]+)`)

func (service *Service) configureQBittorrent(ctx context.Context, params InstallParams) error {
	host := service.qbittorrentHost
	if host == "" {
		host = "127.0.0.1"
	}
	endpoint := "http://" + net.JoinHostPort(host, strconv.Itoa(params.WebPort))
	client, err := torrent.NewQBittorrent(torrent.Config{URL: endpoint, Username: "admin", Password: params.WebUIPassword})
	if err != nil {
		return err
	}
	if err := service.initializeQBittorrent(ctx, client, endpoint, params.WebUIPassword); err != nil {
		return err
	}
	current := service.integrationSettings.Get()
	integration := settings.Integration{URL: endpoint, Username: "admin", Password: params.WebUIPassword}
	if err := service.integrationSettings.UpdateIntegrations(integration, current.Plex); err != nil {
		return fmt.Errorf("save qBittorrent integration: %w", err)
	}
	return nil
}

func (service *Service) initializeQBittorrent(ctx context.Context, client *torrent.QBittorrent, endpoint, password string) error {
	timeout := service.qbittorrentTimeout
	if timeout <= 0 {
		timeout = defaultQBittorrentTimeout
	}
	interval := service.qbittorrentPollInterval
	if interval <= 0 {
		interval = defaultQBittorrentPollInterval
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		_, err := client.List(ctx)
		if err == nil {
			return nil
		}
		if torrent.IsAuthentication(err) {
			temporaryPassword, logErr := service.qbittorrentTemporaryPassword(ctx)
			if logErr != nil {
				return logErr
			}
			if temporaryPassword == "" {
				return fmt.Errorf("the supplied qBittorrent password was rejected and no temporary password exists: %w", domain.ErrForbidden)
			}
			temporaryClient, clientErr := torrent.NewQBittorrent(torrent.Config{URL: endpoint, Username: "admin", Password: temporaryPassword})
			if clientErr != nil {
				return clientErr
			}
			if err := temporaryClient.SetWebUIPassword(ctx, password); err != nil {
				return fmt.Errorf("initialize qBittorrent WebUI password: %w", err)
			}
			if _, err := client.List(ctx); err != nil {
				return fmt.Errorf("verify qBittorrent integration: %w", err)
			}
			return nil
		}
		if !errors.Is(err, domain.ErrUnavailable) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("qBittorrent integration readiness: %w", errors.Join(ctx.Err(), domain.ErrUnavailable))
		case <-ticker.C:
		}
	}
}

func (service *Service) qbittorrentTemporaryPassword(ctx context.Context) (string, error) {
	logs, err := service.Logs(ctx, definitions[QBittorrentSlug].ContainerName, 200)
	if err != nil {
		return "", fmt.Errorf("read qBittorrent startup logs: %w", err)
	}
	defer func() { _ = logs.Close() }()
	contents, err := io.ReadAll(io.LimitReader(logs, maxQBittorrentStartupLogs))
	if err != nil {
		return "", fmt.Errorf("read qBittorrent startup logs: %w", err)
	}
	matches := qbittorrentTemporaryPasswordPattern.FindAllSubmatch(contents, -1)
	if len(matches) == 0 || len(matches[len(matches)-1]) != 2 {
		return "", nil
	}
	return strings.TrimSpace(string(matches[len(matches)-1][1])), nil
}
