package torrent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearthos/internal/domain"
)

const maxResponseBytes = 16 << 20

type Config struct {
	URL        string
	Username   string
	Password   string
	HTTPClient *http.Client
}

type QBittorrent struct {
	baseURL    *url.URL
	username   string
	password   string
	httpClient *http.Client
	authMu     sync.Mutex
}

func NewQBittorrent(config Config) (*QBittorrent, error) {
	baseURL, err := url.Parse(strings.TrimSpace(config.URL))
	if err != nil || baseURL.Host == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") {
		return nil, fmt.Errorf("qBittorrent URL must be an absolute HTTP(S) URL: %w", domain.ErrValidation)
	}
	baseURL.Path = strings.TrimSuffix(baseURL.Path, "/")
	client := config.HTTPClient
	if client == nil {
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, fmt.Errorf("create qBittorrent cookie jar: %w", err)
		}
		client = &http.Client{Timeout: 20 * time.Second, Jar: jar}
	}
	return &QBittorrent{baseURL: baseURL, username: config.Username, password: config.Password, httpClient: client}, nil
}

func (client *QBittorrent) List(ctx context.Context) ([]Torrent, error) {
	var response []struct {
		Hash          string  `json:"hash"`
		Name          string  `json:"name"`
		State         string  `json:"state"`
		Category      string  `json:"category"`
		SavePath      string  `json:"save_path"`
		ContentPath   string  `json:"content_path"`
		TotalSize     int64   `json:"total_size"`
		Downloaded    int64   `json:"downloaded"`
		AmountLeft    int64   `json:"amount_left"`
		Progress      float64 `json:"progress"`
		DownloadSpeed int64   `json:"dlspeed"`
		UploadSpeed   int64   `json:"upspeed"`
		ETA           int64   `json:"eta"`
		AddedOn       int64   `json:"added_on"`
		CompletionOn  int64   `json:"completion_on"`
	}
	if err := client.request(ctx, http.MethodGet, "/api/v2/torrents/info", nil, "", &response); err != nil {
		return nil, err
	}
	items := make([]Torrent, 0, len(response))
	for _, item := range response {
		converted := Torrent{
			Hash: item.Hash, Name: item.Name, State: item.State, Category: item.Category,
			SavePath: item.SavePath, ContentPath: item.ContentPath, TotalSize: item.TotalSize,
			Downloaded: item.Downloaded, AmountLeft: item.AmountLeft, Progress: item.Progress,
			DownloadSpeed: item.DownloadSpeed, UploadSpeed: item.UploadSpeed, ETA: item.ETA,
		}
		if item.AddedOn > 0 {
			converted.AddedAt = time.Unix(item.AddedOn, 0).UTC()
		}
		if item.CompletionOn > 0 {
			converted.CompletedAt = time.Unix(item.CompletionOn, 0).UTC()
		}
		items = append(items, converted)
	}
	return items, nil
}

func (client *QBittorrent) AddMagnet(ctx context.Context, magnet string, options AddOptions) error {
	form := url.Values{"urls": {magnet}}
	applyAddOptions(form, options)
	return client.request(ctx, http.MethodPost, "/api/v2/torrents/add", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil)
}

func (client *QBittorrent) AddFile(ctx context.Context, name string, contents io.Reader, options AddOptions) error {
	reader, writer := io.Pipe()
	multipartWriter := multipart.NewWriter(writer)
	go func() {
		part, err := multipartWriter.CreateFormFile("torrents", name)
		if err == nil {
			_, err = io.Copy(part, contents)
		}
		if err == nil {
			for key, values := range map[string]string{"category": options.Category, "savepath": options.SavePath} {
				if values != "" {
					err = multipartWriter.WriteField(key, values)
				}
				if err != nil {
					break
				}
			}
		}
		if closeErr := multipartWriter.Close(); err == nil {
			err = closeErr
		}
		_ = writer.CloseWithError(err)
	}()
	return client.request(ctx, http.MethodPost, "/api/v2/torrents/add", reader, multipartWriter.FormDataContentType(), nil)
}

func (client *QBittorrent) Remove(ctx context.Context, hash string, deleteData bool) error {
	form := url.Values{"hashes": {hash}, "deleteFiles": {strconv.FormatBool(deleteData)}}
	return client.request(ctx, http.MethodPost, "/api/v2/torrents/delete", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil)
}

func (client *QBittorrent) Pause(ctx context.Context, hash string) error {
	return client.hashAction(ctx, "stop", hash)
}

func (client *QBittorrent) Resume(ctx context.Context, hash string) error {
	return client.hashAction(ctx, "start", hash)
}

func (client *QBittorrent) hashAction(ctx context.Context, action, hash string) error {
	form := url.Values{"hashes": {hash}}
	return client.request(ctx, http.MethodPost, "/api/v2/torrents/"+action, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil)
}

func (client *QBittorrent) TransferInfo(ctx context.Context) (TransferInfo, error) {
	var response struct {
		DownloadSpeed     int64 `json:"dl_info_speed"`
		UploadSpeed       int64 `json:"up_info_speed"`
		DownloadRateLimit int64 `json:"dl_rate_limit"`
		UploadRateLimit   int64 `json:"up_rate_limit"`
	}
	if err := client.request(ctx, http.MethodGet, "/api/v2/transfer/info", nil, "", &response); err != nil {
		return TransferInfo{}, err
	}
	return TransferInfo{DownloadSpeed: response.DownloadSpeed, UploadSpeed: response.UploadSpeed, DownloadRateLimit: response.DownloadRateLimit, UploadRateLimit: response.UploadRateLimit}, nil
}

func (client *QBittorrent) SetWebUIPassword(ctx context.Context, password string) error {
	if password == "" {
		return fmt.Errorf("qBittorrent WebUI password is empty: %w", domain.ErrValidation)
	}
	preferences, err := json.Marshal(map[string]string{"web_ui_password": password})
	if err != nil {
		return fmt.Errorf("encode qBittorrent preferences: %w", err)
	}
	form := url.Values{"json": {string(preferences)}}
	return client.request(ctx, http.MethodPost, "/api/v2/app/setPreferences", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil)
}

func (client *QBittorrent) SetSpeedLimits(ctx context.Context, download, upload int64) error {
	for endpoint, limit := range map[string]string{"/api/v2/transfer/setDownloadLimit": strconv.FormatInt(download, 10), "/api/v2/transfer/setUploadLimit": strconv.FormatInt(upload, 10)} {
		form := url.Values{"limit": {limit}}
		if err := client.request(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil); err != nil {
			return err
		}
	}
	return nil
}

func applyAddOptions(form url.Values, options AddOptions) {
	if options.Category != "" {
		form.Set("category", options.Category)
	}
	if options.SavePath != "" {
		form.Set("savepath", options.SavePath)
	}
}

func (client *QBittorrent) request(ctx context.Context, method, path string, body io.Reader, contentType string, target any) error {
	var contents []byte
	if body != nil {
		var err error
		contents, err = io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
		if err != nil {
			return fmt.Errorf("read qBittorrent request body: %w", err)
		}
		if len(contents) > maxResponseBytes {
			return fmt.Errorf("qBittorrent request body is too large: %w", domain.ErrValidation)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		var requestBody io.Reader
		if body != nil {
			requestBody = bytes.NewReader(contents)
		}
		request, err := http.NewRequestWithContext(ctx, method, client.baseURL.String()+path, requestBody)
		if err != nil {
			return fmt.Errorf("create qBittorrent request: %w", err)
		}
		client.setRequestHeaders(request)
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		response, err := client.httpClient.Do(request)
		if err != nil {
			return fmt.Errorf("qBittorrent request: %w: %w", domain.ErrUnavailable, err)
		}
		if response.StatusCode == http.StatusForbidden && attempt == 0 {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			_ = response.Body.Close()
			if err := client.authenticate(ctx); err != nil {
				return err
			}
			continue
		}
		err = decodeResponse(response, target)
		if err != nil {
			return err
		}
		return nil
	}
	return fmt.Errorf("qBittorrent authentication rejected: %w: %w", ErrAuthentication, domain.ErrForbidden)
}

func (client *QBittorrent) authenticate(ctx context.Context) error {
	if client.username == "" && client.password == "" {
		return fmt.Errorf("qBittorrent credentials are not configured: %w: %w", ErrAuthentication, domain.ErrForbidden)
	}
	client.authMu.Lock()
	defer client.authMu.Unlock()
	form := url.Values{"username": {client.username}, "password": {client.password}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.baseURL.String()+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("create qBittorrent login: %w", err)
	}
	client.setRequestHeaders(request)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("qBittorrent login: %w: %w", domain.ErrUnavailable, err)
	}
	defer func() { _ = response.Body.Close() }()
	contents, readErr := io.ReadAll(io.LimitReader(response.Body, 4096))
	if readErr != nil || response.StatusCode != http.StatusOK || strings.TrimSpace(string(contents)) != "Ok." {
		return fmt.Errorf("qBittorrent rejected credentials: %w: %w", ErrAuthentication, domain.ErrForbidden)
	}
	return nil
}

func (client *QBittorrent) setRequestHeaders(request *http.Request) {
	host := client.baseURL.Hostname()
	request.Host = host
	request.Header.Set("Referer", client.baseURL.Scheme+"://"+host+"/")
}

func decodeResponse(response *http.Response, target any) error {
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		if response.StatusCode == http.StatusNotFound {
			return fmt.Errorf("qBittorrent API endpoint not found: %w", domain.ErrUnavailable)
		}
		return fmt.Errorf("qBittorrent returned HTTP %d: %w", response.StatusCode, domain.ErrUnavailable)
	}
	if target == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes))
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode qBittorrent response: %w: %w", domain.ErrUnavailable, err)
	}
	return nil
}

func IsAuthentication(err error) bool {
	return errors.Is(err, ErrAuthentication)
}
