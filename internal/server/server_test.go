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

	"hearthos/internal/domain"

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

func TestEmbeddedIndexAndStaticFiles(t *testing.T) {
	handler := newTestHandler(t, fakeHealthChecker{})
	index := performRequest(handler, http.MethodGet, "/")
	if index.Code != http.StatusOK || !strings.Contains(index.Body.String(), "Сервер запущен") {
		t.Fatalf("index response = %d %s", index.Code, index.Body.String())
	}
	css := performRequest(handler, http.MethodGet, "/static/application.css")
	if css.Code != http.StatusOK || !strings.Contains(css.Body.String(), "font-family") {
		t.Fatalf("CSS response = %d %s", css.Code, css.Body.String())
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
