package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hearthos/internal/domain"
	"hearthos/internal/metrics"

	"github.com/go-chi/chi/v5/middleware"
)

func TestHealthEndpoints(t *testing.T) {
	handler := newTestHandler(t, fakeHealthChecker{})
	for _, path := range []string{"/api/health", "/api/v1/health"} {
		t.Run(path, func(t *testing.T) {
			response := performRequest(handler, http.MethodGet, path)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode health response: %v", err)
			}
			if body["status"] != "ok" {
				t.Fatalf("health body = %v", body)
			}
			if response.Header().Get("X-Request-ID") == "" {
				t.Fatal("request ID header is empty")
			}
		})
	}
}

func TestHealthFailureUsesUnavailableError(t *testing.T) {
	handler := newTestHandler(t, fakeHealthChecker{err: errors.New("disk missing")})
	response := performRequest(handler, http.MethodGet, "/api/health")
	assertErrorResponse(t, response, http.StatusServiceUnavailable, "unavailable")
	if strings.Contains(response.Body.String(), "disk missing") {
		t.Fatalf("health response leaked internal details: %s", response.Body.String())
	}
}

func TestMVPRoutesAndLocalAssets(t *testing.T) {
	handler := newTestHandler(t, fakeHealthChecker{})
	tests := []struct {
		path    string
		heading string
	}{
		{path: "/", heading: "Панель управления"},
		{path: "/dashboard", heading: "Панель управления"},
		{path: "/applications", heading: "Приложения"},
		{path: "/downloads", heading: "Загрузки"},
		{path: "/files", heading: "Файлы"},
		{path: "/settings", heading: "Настройки"},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			response := performRequest(handler, http.MethodGet, test.path)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			body := response.Body.String()
			for _, expected := range []string{"<html lang=\"ru\"", "<h1>" + test.heading + "</h1>", "HearthOS", "id=\"page-content\""} {
				if !strings.Contains(body, expected) {
					t.Errorf("response does not contain %q", expected)
				}
			}
			for _, excluded := range []string{">Каталог<", "Catalog", "app-store", "/catalog", "cdn.", "unpkg.com", "jsdelivr.net"} {
				if strings.Contains(body, excluded) {
					t.Errorf("response contains excluded content %q", excluded)
				}
			}
			if count := strings.Count(body, "<a class=\"nav-link"); count != 5 {
				t.Errorf("navigation link count = %d, want 5", count)
			}
		})
	}

	for _, asset := range []string{"/static/application.css", "/static/application.js", "/static/vendor/htmx.min.js", "/static/vendor/alpine.min.js"} {
		response := performRequest(handler, http.MethodGet, asset)
		if response.Code != http.StatusOK || response.Body.Len() == 0 {
			t.Errorf("asset %s: status = %d, bytes = %d", asset, response.Code, response.Body.Len())
		}
	}
}

func TestPageDisplaysConfiguredVersion(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler, err := NewHandler(Options{Logger: logger, Version: "0.9.0-rc.1"})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}

	response := performRequest(handler, http.MethodGet, "/dashboard")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if expected := `<span class="version">HearthOS 0.9.0-rc.1</span>`; !strings.Contains(response.Body.String(), expected) {
		t.Errorf("response does not contain %q", expected)
	}
}

func TestDashboardDisplaysMountedDisks(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	snapshot := metrics.Snapshot{
		Disks: []metrics.DiskStat{
			{Path: "/", Available: true, TotalBytes: 2048, UsedBytes: 512, FreeBytes: 1536, UsagePercent: 25},
			{Path: "/mnt/media", Available: true, TotalBytes: 4096, UsedBytes: 1024, FreeBytes: 3072, UsagePercent: 25},
			{Path: "/mnt/offline", Error: "permission denied"},
		},
	}
	handler, err := NewHandler(Options{Logger: logger, Metrics: metrics.NewService(metrics.NewFakeProvider(snapshot), time.Second)})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}

	response := performRequest(handler, http.MethodGet, "/dashboard")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, expected := range []string{
		`data-metric-card="disk"`,
		`data-metric-disks`,
		"/mnt/media",
		"1,0 КБ из 4,0 КБ",
		"Свободно 3,0 КБ",
		"/mnt/offline",
		"Недоступен",
		"permission denied",
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("dashboard does not contain %q", expected)
		}
	}
}

func TestHTMXFragmentsUseSharedPageMarkup(t *testing.T) {
	handler := newTestHandler(t, fakeHealthChecker{})
	for _, path := range []string{"/dashboard", "/applications", "/downloads", "/files", "/settings"} {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
			request.Header.Set("HX-Request", "true")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			body := response.Body.String()
			for _, expected := range []string{"id=\"page-title\" hx-swap-oob=\"true\"", "id=\"topbar-section\"", "id=\"main-navigation\"", "hx-swap-oob=\"true\"", "hx-get=\"" + path + "\"", "aria-current=\"page\""} {
				if !strings.Contains(body, expected) {
					t.Errorf("fragment does not contain %q", expected)
				}
			}
			for _, excluded := range []string{"<html", "<body", "id=\"page-content\""} {
				if strings.Contains(body, excluded) {
					t.Errorf("fragment contains full-document markup %q", excluded)
				}
			}
			if response.Header().Get("Vary") != "HX-Request" {
				t.Errorf("Vary = %q", response.Header().Get("Vary"))
			}

			full := performRequest(handler, http.MethodGet, path).Body.String()
			start := strings.Index(full, "<main id=\"page-content\"")
			end := strings.LastIndex(full, "</main>")
			if start < 0 || end < 0 {
				t.Fatal("full page main element is missing")
			}
			contentStart := strings.Index(full[start:end], ">") + start + 1
			fullContent := strings.TrimSpace(full[contentStart:end])
			fragmentContent := strings.TrimSpace(body[strings.Index(body, "</nav>")+len("</nav>"):])
			if fullContent != fragmentContent {
				difference := 0
				for difference < len(fullContent) && difference < len(fragmentContent) && fullContent[difference] == fragmentContent[difference] {
					difference++
				}
				start := max(0, difference-40)
				t.Errorf("full-page and htmx fragment content differ at %d: full %q, fragment %q", difference, fullContent[start:min(len(fullContent), difference+80)], fragmentContent[start:min(len(fragmentContent), difference+80)])
			}
		})
	}
}

func TestDomainErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "not found", err: fmt.Errorf("missing item: %w", domain.ErrNotFound), wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "validation", err: fmt.Errorf("invalid item: %w", domain.ErrValidation), wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "conflict", err: fmt.Errorf("duplicate item: %w", domain.ErrConflict), wantStatus: http.StatusConflict, wantCode: "conflict"},
		{name: "forbidden", err: fmt.Errorf("external item: %w", domain.ErrForbidden), wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "unavailable", err: fmt.Errorf("offline: %w", domain.ErrUnavailable), wantStatus: http.StatusServiceUnavailable, wantCode: "unavailable"},
		{name: "domain internal", err: domain.ErrInternal, wantStatus: http.StatusInternalServerError, wantCode: "internal"},
		{name: "unknown internal", err: errors.New("secret database details"), wantStatus: http.StatusInternalServerError, wantCode: "internal"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			base := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				respondError(w, r, test.err)
			})
			handler := middleware.RequestID(requestIDHeader(base))
			request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/error", nil)
			request.Header.Set("X-Request-ID", "request-123")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			assertErrorResponse(t, response, test.wantStatus, test.wantCode)
			if strings.Contains(response.Body.String(), "secret") || strings.Contains(response.Body.String(), "missing item") {
				t.Fatalf("error response leaked wrapped details: %s", response.Body.String())
			}
		})
	}
}

func TestRouteErrors(t *testing.T) {
	handler := newTestHandler(t, fakeHealthChecker{})
	assertErrorResponse(t, performRequest(handler, http.MethodGet, "/missing"), http.StatusNotFound, "not_found")
	assertErrorResponse(t, performRequest(handler, http.MethodPost, "/api/health"), http.StatusMethodNotAllowed, "method_not_allowed")
}

func TestRecoveryAndRequestLogging(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	base := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("test panic")
	})
	handler := middleware.RequestID(requestIDHeader(requestLogging(logger)(recovery(logger)(base))))
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/panic", nil)
	request.Header.Set("X-Request-ID", "panic-request")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	assertErrorResponse(t, response, http.StatusInternalServerError, "internal")
	if response.Header().Get("X-Request-ID") != "panic-request" {
		t.Fatalf("request ID = %q", response.Header().Get("X-Request-ID"))
	}
	for _, message := range []string{"panic recovered", "request completed", "status=500", "request_id=panic-request"} {
		if !strings.Contains(logs.String(), message) {
			t.Errorf("logs do not contain %q: %s", message, logs.String())
		}
	}
}

func newTestHandler(t *testing.T, checker HealthChecker) http.Handler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler, err := NewHandler(Options{Logger: logger, HealthChecker: checker})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}
	return handler
}

func performRequest(handler http.Handler, method, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func assertErrorResponse(t *testing.T, response *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if response.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body = %s", response.Code, wantStatus, response.Body.String())
	}
	var body errorEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if body.Error.Code != wantCode {
		t.Fatalf("error code = %q, want %q", body.Error.Code, wantCode)
	}
	if body.RequestID == "" {
		t.Fatal("error response request ID is empty")
	}
}
