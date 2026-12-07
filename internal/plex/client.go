package plex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"hearthos/internal/domain"
)

type Config struct {
	URL        string
	Token      string
	HTTPClient *http.Client
}

type HTTPClient struct {
	baseURL    *url.URL
	token      string
	httpClient *http.Client
}

func New(config Config) (*HTTPClient, error) {
	baseURL, err := url.Parse(strings.TrimSpace(config.URL))
	if err != nil || baseURL.Host == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") {
		return nil, fmt.Errorf("plex URL must be an absolute HTTP(S) URL: %w", domain.ErrValidation)
	}
	baseURL.Path = strings.TrimSuffix(baseURL.Path, "/")
	client := config.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &HTTPClient{baseURL: baseURL, token: config.Token, httpClient: client}, nil
}

func (client *HTTPClient) Libraries(ctx context.Context) ([]Library, error) {
	var response struct {
		MediaContainer struct {
			Directory []struct {
				Key      string `json:"key"`
				Title    string `json:"title"`
				Type     string `json:"type"`
				Location []struct {
					Path string `json:"path"`
				} `json:"Location"`
			} `json:"Directory"`
		} `json:"MediaContainer"`
	}
	if err := client.request(ctx, "/library/sections", &response); err != nil {
		return nil, err
	}
	libraries := make([]Library, 0, len(response.MediaContainer.Directory))
	for _, item := range response.MediaContainer.Directory {
		library := Library{Key: item.Key, Title: item.Title, Type: item.Type}
		for _, location := range item.Location {
			library.Locations = append(library.Locations, location.Path)
		}
		libraries = append(libraries, library)
	}
	return libraries, nil
}

func (client *HTTPClient) Scan(ctx context.Context, libraryKey string) error {
	if strings.TrimSpace(libraryKey) == "" || strings.Contains(libraryKey, "/") {
		return fmt.Errorf("invalid Plex library key: %w", domain.ErrValidation)
	}
	return client.request(ctx, "/library/sections/"+url.PathEscape(libraryKey)+"/refresh", nil)
}

func (client *HTTPClient) request(ctx context.Context, path string, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, client.baseURL.String()+path, nil)
	if err != nil {
		return fmt.Errorf("create Plex request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Plex-Token", client.token)
	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("plex request: %w: %w", domain.ErrUnavailable, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return fmt.Errorf("plex rejected token: %w: %w", ErrAuthentication, domain.ErrForbidden)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return fmt.Errorf("plex returned HTTP %d: %w", response.StatusCode, domain.ErrUnavailable)
	}
	if target == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(target); err != nil {
		return fmt.Errorf("decode Plex response: %w: %w", domain.ErrUnavailable, err)
	}
	return nil
}

func sameOrWithin(root, candidate string) bool {
	root = filepath.Clean(root)
	candidate = filepath.Clean(candidate)
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
