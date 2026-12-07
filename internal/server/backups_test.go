package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/auth"
	"hearthos/internal/backup"
	"hearthos/internal/docker"
	"hearthos/internal/settings"
)

func TestBackupAPIRequiresAuthenticationCSRFAndConfirmation(t *testing.T) {
	dataDir := t.TempDir()
	authService, err := auth.New(dataDir, time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := authService.Setup(stage6Password); err != nil {
		t.Fatal(err)
	}
	settingsService, err := settings.New(dataDir, settings.Values{AllowedRoots: []string{filepath.Join(dataDir, "media")}, RefreshInterval: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := settingsService.UpdateIntegrations(settings.Integration{URL: "http://qbittorrent:8080", Username: "owner", Password: "secret"}, settings.Integration{URL: "http://plex:32400", Token: "token"}); err != nil {
		t.Fatal(err)
	}
	applicationService := apps.NewService(docker.NewFakeClient())
	backupService, err := backup.NewService(dataDir, applicationService)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Options{Auth: authService, Applications: applicationService, Backups: backupService})
	if err != nil {
		t.Fatal(err)
	}
	session, err := authService.Login("", stage6Password)
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: sessionCookieName, Value: session.ID}
	request := func(method, target string, body io.Reader, contentType string, authenticated, csrf bool) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), method, target, body)
		if authenticated {
			req.AddCookie(cookie)
		}
		if csrf {
			req.Header.Set("X-CSRF-Token", session.CSRFToken)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}

	assertErrorResponse(t, request(http.MethodPost, "/api/v1/backups", nil, "", false, false), http.StatusUnauthorized, "unauthorized")
	assertErrorResponse(t, request(http.MethodPost, "/api/v1/backups", nil, "", true, false), http.StatusForbidden, "invalid_csrf")
	createdResponse := request(http.MethodPost, "/api/v1/backups", nil, "", true, true)
	if createdResponse.Code != http.StatusCreated {
		t.Fatalf("create = %d, %s", createdResponse.Code, createdResponse.Body.String())
	}
	var created backup.Info
	if err := json.Unmarshal(createdResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	listed := request(http.MethodGet, "/api/v1/backups", nil, "", true, false)
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), created.ID) || strings.Contains(listed.Body.String(), "secret") || strings.Contains(listed.Body.String(), "token") {
		t.Fatalf("list = %d, %s", listed.Code, listed.Body.String())
	}
	downloaded := request(http.MethodGet, "/api/v1/backups/"+created.ID+"/download", nil, "", true, false)
	if downloaded.Code != http.StatusOK || downloaded.Header().Get("Content-Type") != "application/gzip" {
		t.Fatalf("download = %d, headers = %v", downloaded.Code, downloaded.Header())
	}
	if _, err := gzip.NewReader(bytes.NewReader(downloaded.Body.Bytes())); err != nil {
		t.Fatalf("download is not gzip: %v", err)
	}

	if err := os.WriteFile(filepath.Join(dataDir, "settings.json"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := url.Values{"confirmation": {"wrong"}}
	assertErrorResponse(t, request(http.MethodPost, "/api/v1/backups/"+created.ID+"/restore", strings.NewReader(wrong.Encode()), "application/x-www-form-urlencoded", true, true), http.StatusBadRequest, "validation_failed")
	confirmation := url.Values{"confirmation": {created.ID}}
	restored := request(http.MethodPost, "/api/v1/backups/"+created.ID+"/restore", strings.NewReader(confirmation.Encode()), "application/x-www-form-urlencoded", true, true)
	if restored.Code != http.StatusOK || !strings.Contains(restored.Body.String(), `"restart_required":true`) {
		t.Fatalf("restore = %d, %s", restored.Code, restored.Body.String())
	}
	contents, err := os.ReadFile(filepath.Join(dataDir, "settings.json"))
	if err != nil || string(contents) == "changed" || !strings.Contains(string(contents), "qbittorrent") {
		t.Fatalf("restored settings = %q, err = %v", contents, err)
	}
}
