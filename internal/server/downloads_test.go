package server

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearthos/internal/auth"
	"hearthos/internal/domain"
	"hearthos/internal/files"
	"hearthos/internal/media"
	"hearthos/internal/plex"
	"hearthos/internal/settings"
	"hearthos/internal/torrent"
)

func TestDownloadEndpointsEndToEnd(t *testing.T) {
	secured, torrents := newStage7Handler(t)
	response := secured.request(http.MethodGet, "/api/v1/downloads", nil, "", true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"downloads":[]`) {
		t.Fatalf("downloads = %d, %s", response.Code, response.Body.String())
	}
	magnet := "magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + "&dn=Sample"
	form := url.Values{"magnet": {magnet}, "category": {"movies"}}
	response = secured.request(http.MethodPost, "/api/v1/downloads/magnet", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", true)
	if response.Code != http.StatusOK || len(torrents.Added) != 1 {
		t.Fatalf("add magnet = %d, %s, added = %v", response.Code, response.Body.String(), torrents.Added)
	}
	invalid := url.Values{"magnet": {"https://example.com/not-magnet"}, "category": {"movies"}}
	response = secured.request(http.MethodPost, "/api/v1/downloads/magnet", strings.NewReader(invalid.Encode()), "application/x-www-form-urlencoded", true)
	assertErrorResponse(t, response, http.StatusBadRequest, "validation_failed")

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("torrent", "sample.torrent")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("legal torrent metadata"))
	_ = writer.WriteField("category", "series")
	_ = writer.Close()
	response = secured.request(http.MethodPost, "/api/v1/downloads/file", &body, writer.FormDataContentType(), true)
	if response.Code != http.StatusOK || len(torrents.Added) != 2 {
		t.Fatalf("add file = %d, %s, added = %v", response.Code, response.Body.String(), torrents.Added)
	}

	limits := url.Values{"download_limit": {"1024"}, "upload_limit": {"2048"}}
	response = secured.request(http.MethodPost, "/api/v1/downloads/limits", strings.NewReader(limits.Encode()), "application/x-www-form-urlencoded", true)
	if response.Code != http.StatusOK || torrents.Info.DownloadRateLimit != 1024 || torrents.Info.UploadRateLimit != 2048 {
		t.Fatalf("limits = %d, %s, info = %+v", response.Code, response.Body.String(), torrents.Info)
	}
	hash := strings.Repeat("a", 40)
	response = secured.request(http.MethodPost, "/api/v1/downloads/"+hash+"/actions/pause", nil, "", true)
	if response.Code != http.StatusOK || torrents.Torrents[hash].State != "pausedDL" {
		t.Fatalf("pause = %d, %s", response.Code, response.Body.String())
	}
	response = secured.request(http.MethodPost, "/api/v1/downloads/"+hash+"/actions/resume", nil, "", true)
	if response.Code != http.StatusOK {
		t.Fatalf("resume = %d, %s", response.Code, response.Body.String())
	}
	response = secured.request(http.MethodDelete, "/api/v1/downloads/"+hash+"?delete_data=true", nil, "", true)
	assertErrorResponse(t, response, http.StatusBadRequest, "validation_failed")
	response = secured.request(http.MethodDelete, "/api/v1/downloads/"+hash+"?delete_data=true&confirmation="+hash, nil, "", true)
	if response.Code != http.StatusOK || !torrents.DeleteData[hash] {
		t.Fatalf("delete = %d, %s", response.Code, response.Body.String())
	}
}

func TestDownloadsRequireAuthenticationAndCSRF(t *testing.T) {
	secured, _ := newStage7Handler(t)
	response := performRequest(secured.handler, http.MethodGet, "/api/v1/downloads")
	assertErrorResponse(t, response, http.StatusUnauthorized, "unauthorized")
	response = performRequest(secured.handler, http.MethodPost, "/api/v1/downloads/magnet")
	assertErrorResponse(t, response, http.StatusUnauthorized, "unauthorized")

	request := newRequestWithCookie(http.MethodPost, "/api/v1/downloads/magnet", secured.cookie)
	recorder := httptest.NewRecorder()
	secured.handler.ServeHTTP(recorder, request)
	assertErrorResponse(t, recorder, http.StatusForbidden, "invalid_csrf")
}

func TestMediaSettingsRejectRootsOutsideAllowedFiles(t *testing.T) {
	secured, _ := newStage7Handler(t)
	form := url.Values{"movies_category": {"movies"}, "movies_root": {"/outside"}, "series_category": {"series"}, "series_root": {filepath.Join(secured.root, "series")}}
	response := secured.request(http.MethodPost, "/api/v1/settings/media", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", true)
	assertErrorResponse(t, response, http.StatusBadRequest, "validation_failed")
}

func TestDownloadsPageUsesLiveQueueAndImportHistory(t *testing.T) {
	secured, torrents := newStage7Handler(t)
	torrents.Put(torrent.Torrent{Hash: strings.Repeat("b", 40), Name: "Live.Download", State: "downloading", Category: "movies", Progress: 0.42, TotalSize: 1024, DownloadSpeed: 512, ETA: 60})
	response := secured.request(http.MethodGet, "/downloads", nil, "", true)
	for _, expected := range []string{"Live.Download", "42%", "Очередь загрузок", "Автоматический импорт", "/api/v1/downloads/file"} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("downloads page missing %q", expected)
		}
	}
	for _, excluded := range []string{"Демо-данные", "The.Sentinel", "демонстрационную очередь"} {
		if strings.Contains(response.Body.String(), excluded) {
			t.Errorf("downloads page contains demo content %q", excluded)
		}
	}
}

func TestDownloadsOutageKeepsCategoryChoicesAndAutoRefresh(t *testing.T) {
	secured, torrents := newStage7Handler(t)
	torrents.Err = domain.ErrUnavailable
	response := secured.request(http.MethodGet, "/downloads", nil, "", true)
	if response.Code != http.StatusOK {
		t.Fatalf("downloads page = %d", response.Code)
	}
	for _, expected := range []string{`value="movies"`, `value="series"`, `x-data="downloadsAutoRefresh"`, "qBittorrent недоступен"} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("downloads outage page missing %q", expected)
		}
	}
}

func newStage7Handler(t *testing.T) (securedTestHandler, *torrent.FakeClient) {
	t.Helper()
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	authService, err := auth.New(dataDir, time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := authService.Setup(stage6Password); err != nil {
		t.Fatal(err)
	}
	settingsService, err := settings.New(dataDir, settings.Values{
		AllowedRoots: []string{root}, RefreshInterval: 2 * time.Second,
		QBittorrent: settings.Integration{URL: "http://qbittorrent", Username: "owner"},
		Plex:        settings.Integration{URL: "http://plex", Token: "secret"},
		Media:       settings.MediaMapping{MoviesCategory: "movies", MoviesRoot: filepath.Join(root, "movies"), SeriesCategory: "series", SeriesRoot: filepath.Join(root, "series")},
	})
	if err != nil {
		t.Fatal(err)
	}
	fileService, err := files.New([]string{root}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	torrents := torrent.NewFakeClient()
	plexClient := &plex.FakeClient{}
	mediaService, err := media.NewService(media.Options{DataDir: dataDir, Settings: settingsService, TorrentFactory: func(settings.Integration) (torrent.Client, error) { return torrents, nil }, PlexFactory: func(settings.Integration) (plex.Client, error) { return plexClient, nil }})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Options{Auth: authService, Settings: settingsService, Files: fileService, Media: mediaService})
	if err != nil {
		t.Fatal(err)
	}
	session, err := authService.Login("", stage6Password)
	if err != nil {
		t.Fatal(err)
	}
	return securedTestHandler{handler: handler, auth: authService, root: root, cookie: &http.Cookie{Name: sessionCookieName, Value: session.ID}, csrf: session.CSRFToken}, torrents
}

func newRequestWithCookie(method, target string, cookie *http.Cookie) *http.Request {
	request, _ := http.NewRequestWithContext(context.Background(), method, target, nil)
	request.AddCookie(cookie)
	return request
}

func TestDownloadCanPauseActiveStates(t *testing.T) {
	for _, state := range []string{"downloading", "metaDL", "queuedDL", "checkingDL", "uploading", "stalledUP"} {
		if !downloadCanPause(state) {
			t.Errorf("state %q should allow pausing", state)
		}
	}
	for _, state := range []string{"pausedDL", "stoppedDL", "pausedUP", "stoppedUP", "missingFiles", "error"} {
		if downloadCanPause(state) {
			t.Errorf("state %q should allow resuming", state)
		}
	}
}

func TestDownloadResponseShape(t *testing.T) {
	encoded, err := json.Marshal(media.DownloadsSnapshot{Downloads: []torrent.Torrent{}, Imports: []media.ImportRecord{}})
	if err != nil || !strings.Contains(string(encoded), `"downloads":[]`) {
		t.Fatalf("snapshot JSON = %s, %v", encoded, err)
	}
}
