package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearthos/internal/auth"
	"hearthos/internal/files"
	"hearthos/internal/settings"
)

const stage6Password = "stage6 secure password"

type securedTestHandler struct {
	handler http.Handler
	auth    *auth.Service
	root    string
	cookie  *http.Cookie
	csrf    string
}

func TestAuthenticationProtectsPagesAndAPIs(t *testing.T) {
	secured := newSecuredTestHandler(t, time.Hour, false)
	for _, path := range []string{"/api/metrics", "/api/v1/applications", "/api/v1/files", "/api/v1/settings"} {
		response := performRequest(secured.handler, http.MethodGet, path)
		assertErrorResponse(t, response, http.StatusUnauthorized, "unauthorized")
	}
	for _, path := range []string{"/", "/dashboard", "/applications", "/downloads", "/files", "/settings"} {
		response := performRequest(secured.handler, http.MethodGet, path)
		if response.Code != http.StatusSeeOther || !strings.HasPrefix(response.Header().Get("Location"), "/login?next=") {
			t.Fatalf("%s: status = %d, location = %q", path, response.Code, response.Header().Get("Location"))
		}
	}
	for _, path := range []string{"/api/health", "/api/v1/health", "/static/application.css"} {
		response := performRequest(secured.handler, http.MethodGet, path)
		if response.Code != http.StatusOK {
			t.Fatalf("public path %s: status = %d", path, response.Code)
		}
	}
	response := secured.request(http.MethodGet, "/dashboard", nil, "", true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Панель управления") {
		t.Fatalf("authenticated dashboard: status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestLoginRequiresCSRFAndSetsSecureCookie(t *testing.T) {
	secured := newSecuredTestHandler(t, time.Hour, true)
	login := performRequest(secured.handler, http.MethodGet, "/login")
	if login.Code != http.StatusOK {
		t.Fatalf("login page: %d", login.Code)
	}
	anonymous := responseCookie(t, login)
	if !anonymous.HttpOnly || !anonymous.Secure || anonymous.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags = %+v", anonymous)
	}
	csrf := extractCSRFToken(t, login.Body.String())
	form := url.Values{"password": {stage6Password}, "next": {"/files"}}
	withoutCSRF := performFormRequest(secured.handler, "/login", form, anonymous, "")
	assertErrorResponse(t, withoutCSRF, http.StatusForbidden, "invalid_csrf")
	invalid := performFormRequest(secured.handler, "/login", form, anonymous, "wrong")
	assertErrorResponse(t, invalid, http.StatusForbidden, "invalid_csrf")

	form.Set("csrf_token", csrf)
	response := performFormRequest(secured.handler, "/login", form, anonymous, "")
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/files" {
		t.Fatalf("login response = %d, location = %q, body = %s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	session := responseCookie(t, response)
	if session.Value == anonymous.Value || !session.HttpOnly || !session.Secure {
		t.Fatalf("session was not rotated securely: %+v", session)
	}
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/files", nil)
	request.AddCookie(session)
	filesResponse := httptest.NewRecorder()
	secured.handler.ServeHTTP(filesResponse, request)
	if filesResponse.Code != http.StatusOK {
		t.Fatalf("authenticated files status = %d, body = %s", filesResponse.Code, filesResponse.Body.String())
	}
}

func TestExpiredSessionStopsWorking(t *testing.T) {
	secured := newSecuredTestHandler(t, time.Millisecond, false)
	time.Sleep(10 * time.Millisecond)
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/settings", nil)
	request.AddCookie(secured.cookie)
	response := httptest.NewRecorder()
	secured.handler.ServeHTTP(response, request)
	assertErrorResponse(t, response, http.StatusUnauthorized, "unauthorized")
}

func TestCSRFGuardsMutationsAndLogout(t *testing.T) {
	secured := newSecuredTestHandler(t, time.Hour, false)
	for _, token := range []string{"", "wrong"} {
		request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/settings/general", strings.NewReader(formString(secured.root)))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(secured.cookie)
		request.Header.Set("X-CSRF-Token", token)
		response := httptest.NewRecorder()
		secured.handler.ServeHTTP(response, request)
		assertErrorResponse(t, response, http.StatusForbidden, "invalid_csrf")
	}
	response := secured.request(http.MethodPost, "/api/v1/settings/general", strings.NewReader(formString(secured.root)), "application/x-www-form-urlencoded", true)
	if response.Code != http.StatusOK {
		t.Fatalf("valid CSRF mutation = %d, %s", response.Code, response.Body.String())
	}
	var current settings.PublicValues
	settingsResponse := secured.request(http.MethodGet, "/api/v1/settings", nil, "", true)
	if err := json.Unmarshal(settingsResponse.Body.Bytes(), &current); err != nil || current.RefreshSeconds != 5 {
		t.Fatalf("settings after mutation = %s, %v", settingsResponse.Body.String(), err)
	}
	logout := secured.request(http.MethodPost, "/logout", strings.NewReader("csrf_token="+url.QueryEscape(secured.csrf)), "application/x-www-form-urlencoded", true)
	if logout.Code != http.StatusSeeOther {
		t.Fatalf("logout = %d, %s", logout.Code, logout.Body.String())
	}
	after := secured.request(http.MethodGet, "/api/v1/settings", nil, "", true)
	assertErrorResponse(t, after, http.StatusUnauthorized, "unauthorized")
}

func TestFreshDataSetupCompletesWithoutManualConfiguration(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "media")
	authService, err := auth.New(dataDir, time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	settingsService, err := settings.New(dataDir, settings.Values{AllowedRoots: []string{root}, RefreshInterval: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	fileService, err := files.New([]string{root}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Options{
		Auth:     authService,
		Settings: settingsService,
		Files:    fileService,
		SetupChecker: SetupCheckerFunc(func(context.Context) []SetupCheck {
			return []SetupCheck{{Name: "Доступ к Docker", OK: true, Detail: "Готово"}}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := performRequest(handler, http.MethodGet, "/")
	if initial.Code != http.StatusSeeOther || initial.Header().Get("Location") != "/setup" {
		t.Fatalf("fresh root = %d, %q", initial.Code, initial.Header().Get("Location"))
	}
	setup := performRequest(handler, http.MethodGet, "/setup")
	if setup.Code != http.StatusOK || !strings.Contains(setup.Body.String(), "Доступ к Docker") {
		t.Fatalf("setup page = %d, %s", setup.Code, setup.Body.String())
	}
	anonymous := responseCookie(t, setup)
	password := "abc"
	form := url.Values{
		"password":              {password},
		"password_confirmation": {password},
		"allowed_roots":         {root},
		"csrf_token":            {extractCSRFToken(t, setup.Body.String())},
	}
	completed := performFormRequest(handler, "/setup", form, anonymous, "")
	if completed.Code != http.StatusSeeOther || completed.Header().Get("Location") != "/dashboard" {
		t.Fatalf("setup completion = %d, %s", completed.Code, completed.Body.String())
	}
	if !authService.Configured() {
		t.Fatal("setup did not configure authentication")
	}
	contents, err := os.ReadFile(filepath.Join(dataDir, "auth.json"))
	if err != nil || bytes.Contains(contents, []byte(password)) {
		t.Fatalf("authentication state contains plain password: %s, %v", contents, err)
	}
	restarted, err := auth.New(dataDir, time.Hour, false)
	if err != nil || !restarted.Configured() {
		t.Fatalf("authentication did not survive restart: %v", err)
	}
}

func TestFileHTTPEndToEndAndSecretRedaction(t *testing.T) {
	secured := newSecuredTestHandler(t, time.Hour, false)
	create := secured.request(http.MethodPost, "/api/v1/files/directories?root=media", strings.NewReader("name=Movies"), "application/x-www-form-urlencoded", true)
	if create.Code != http.StatusOK {
		t.Fatalf("mkdir = %d, %s", create.Code, create.Body.String())
	}
	var uploadBody bytes.Buffer
	writer := multipart.NewWriter(&uploadBody)
	part, err := writer.CreateFormFile("file", "sample.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, "streamed contents")
	_ = writer.Close()
	upload := secured.request(http.MethodPost, "/api/v1/files/upload?root=media&path=Movies", &uploadBody, writer.FormDataContentType(), true)
	if upload.Code != http.StatusOK {
		t.Fatalf("upload = %d, %s", upload.Code, upload.Body.String())
	}
	download := secured.request(http.MethodGet, "/api/v1/files/download?root=media&path=Movies/sample.txt", nil, "", true)
	if download.Code != http.StatusOK || download.Body.String() != "streamed contents" || !strings.Contains(download.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download = %d, %q, headers = %v", download.Code, download.Body.String(), download.Header())
	}
	moveBody := `{"root":"media","path":"Movies/sample.txt","destination_root":"media","destination_path":"Movies/renamed.txt"}`
	moved := secured.request(http.MethodPost, "/api/v1/files/move", strings.NewReader(moveBody), "application/json", true)
	if moved.Code != http.StatusOK {
		t.Fatalf("move = %d, %s", moved.Code, moved.Body.String())
	}
	traversal := secured.request(http.MethodDelete, "/api/v1/files?root=media&path=../../outside", nil, "", true)
	assertErrorResponse(t, traversal, http.StatusForbidden, "forbidden")
	deleted := secured.request(http.MethodDelete, "/api/v1/files?root=media&path=Movies/renamed.txt", nil, "", true)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete = %d, %s", deleted.Code, deleted.Body.String())
	}

	integrationForm := url.Values{
		"qbittorrent_url":      {"http://qbittorrent:8081"},
		"qbittorrent_username": {"owner"},
		"qbittorrent_password": {"torrent-secret"},
		"plex_url":             {"http://plex:32400"},
		"plex_token":           {"plex-secret"},
	}
	saved := secured.request(http.MethodPost, "/api/v1/settings/integrations", strings.NewReader(integrationForm.Encode()), "application/x-www-form-urlencoded", true)
	if saved.Code != http.StatusOK {
		t.Fatalf("save integrations = %d, %s", saved.Code, saved.Body.String())
	}
	public := secured.request(http.MethodGet, "/api/v1/settings", nil, "", true)
	if strings.Contains(public.Body.String(), "torrent-secret") || strings.Contains(public.Body.String(), "plex-secret") || !strings.Contains(public.Body.String(), `"has_token":true`) {
		t.Fatalf("settings API leaked secrets: %s", public.Body.String())
	}
}

func newSecuredTestHandler(t *testing.T, ttl time.Duration, secure bool) securedTestHandler {
	t.Helper()
	dataDir := t.TempDir()
	root := filepath.Join(dataDir, "media")
	authService, err := auth.New(dataDir, ttl, secure)
	if err != nil {
		t.Fatal(err)
	}
	if err := authService.Setup(stage6Password); err != nil {
		t.Fatal(err)
	}
	settingsService, err := settings.New(dataDir, settings.Values{AllowedRoots: []string{root}, RefreshInterval: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	fileService, err := files.New([]string{root}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Options{Auth: authService, Settings: settingsService, Files: fileService})
	if err != nil {
		t.Fatal(err)
	}
	session, err := authService.Login("", stage6Password)
	if err != nil {
		t.Fatal(err)
	}
	return securedTestHandler{
		handler: handler,
		auth:    authService,
		root:    root,
		cookie:  &http.Cookie{Name: sessionCookieName, Value: session.ID},
		csrf:    session.CSRFToken,
	}
}

func (secured securedTestHandler) request(method, target string, body io.Reader, contentType string, withCSRF bool) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(context.Background(), method, target, body)
	request.AddCookie(secured.cookie)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if withCSRF {
		request.Header.Set("X-CSRF-Token", secured.csrf)
	}
	response := httptest.NewRecorder()
	secured.handler.ServeHTTP(response, request)
	return response
}

func performFormRequest(handler http.Handler, target string, form url.Values, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(context.Background(), http.MethodPost, target, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		request.AddCookie(cookie)
	}
	if csrf != "" {
		request.Header.Set("X-CSRF-Token", csrf)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func responseCookie(t *testing.T, response *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	cookies := response.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("response has no cookie: %d, %s", response.Code, response.Body.String())
	}
	return cookies[0]
}

func extractCSRFToken(t *testing.T, body string) string {
	t.Helper()
	matches := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(body)
	if len(matches) != 2 {
		t.Fatalf("CSRF token not found in body: %s", body)
	}
	return matches[1]
}

func formString(root string) string {
	return url.Values{"allowed_roots": {root}, "refresh_interval": {"5s"}}.Encode()
}
