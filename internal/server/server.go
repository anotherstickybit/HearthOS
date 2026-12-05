package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"hearthos/internal/apps"
	"hearthos/internal/docker"
	"hearthos/internal/domain"
	"hearthos/internal/metrics"
	"hearthos/internal/web"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type HealthChecker interface {
	Check(ctx context.Context) error
}

type HealthCheckerFunc func(ctx context.Context) error

func (fn HealthCheckerFunc) Check(ctx context.Context) error {
	return fn(ctx)
}

type Options struct {
	Logger        *slog.Logger
	HealthChecker HealthChecker
	Metrics       *metrics.Service
	Applications  *apps.Service
}

type handler struct {
	logger        *slog.Logger
	healthChecker HealthChecker
	metrics       *metrics.Service
	applications  *apps.Service
	templates     *template.Template
}

func NewHandler(options Options) (http.Handler, error) {
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.HealthChecker == nil {
		options.HealthChecker = HealthCheckerFunc(func(context.Context) error { return nil })
	}
	if options.Metrics == nil {
		options.Metrics = metrics.NewService(metrics.NewFakeProvider(metrics.Snapshot{CollectedAt: time.Now()}), 2*time.Second)
	}
	if options.Applications == nil {
		options.Applications = apps.NewService(docker.NewFakeClient())
	}

	templates, err := web.Templates()
	if err != nil {
		return nil, err
	}
	staticFiles, err := web.StaticFiles()
	if err != nil {
		return nil, err
	}

	h := &handler{
		logger:        options.Logger,
		healthChecker: options.HealthChecker,
		metrics:       options.Metrics,
		applications:  options.Applications,
		templates:     templates,
	}
	router := chi.NewRouter()
	router.Use(middleware.RequestID)
	router.Use(requestIDHeader)
	router.Use(requestLogging(options.Logger))
	router.Use(recovery(options.Logger))

	for _, path := range []string{"/", "/dashboard", "/applications", "/downloads", "/files", "/settings"} {
		router.Get(path, h.handlePage)
	}
	router.Handle("/static/*", http.StripPrefix("/static/", http.FileServer(staticFiles)))
	router.Get("/api/health", h.handleHealth)
	router.Get("/api/v1/health", h.handleHealth)
	router.Get("/api/metrics", h.handleMetrics)
	router.Get("/api/v1/metrics", h.handleMetrics)
	router.Get("/api/metrics/stream", h.handleMetricsStream)
	router.Get("/api/v1/metrics/stream", h.handleMetricsStream)
	router.Get("/api/v1/applications", h.handleApplications)
	router.Get("/api/v1/applications/{id}", h.handleApplicationDetails)
	router.Get("/api/v1/applications/{id}/logs", h.handleApplicationLogs)
	router.Get("/api/v1/applications/{id}/logs/stream", h.handleApplicationLogStream)
	router.Post("/api/v1/applications/{id}/actions/{action}", h.handleApplicationAction)
	router.Get("/api/v1/installations/{slug}", h.handleInstallation)
	router.Post("/api/v1/installations/{slug}", h.handleInstall)
	router.Post("/api/v1/installations/{slug}/uninstall", h.handleUninstall)
	router.Post("/api/v1/installations/{slug}/data/delete", h.handleDeleteApplicationData)
	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		respondError(w, r, domain.ErrNotFound)
	})
	router.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		respondError(w, r, apiError{status: http.StatusMethodNotAllowed, code: "method_not_allowed", message: "method not allowed"})
	})

	return router, nil
}

func (h *handler) handlePage(w http.ResponseWriter, r *http.Request) {
	templateName := "layout"
	if r.Header.Get("HX-Request") == "true" {
		templateName = "fragment"
	}
	var snapshot metrics.Snapshot
	var metricsErr error
	if r.URL.Path == "/" || r.URL.Path == "/dashboard" {
		snapshot, metricsErr = h.metrics.Current(r.Context())
		if metricsErr != nil {
			h.logger.Warn("collect dashboard metrics", "request_id", middleware.GetReqID(r.Context()), "error", metricsErr)
		}
	}
	data := newPageData(r.URL.Path, snapshot, metricsErr)
	if r.URL.Path == "/applications" {
		data = h.applicationsPageData(r)
	}
	var contents bytes.Buffer
	if err := h.templates.ExecuteTemplate(&contents, templateName, data); err != nil {
		h.logger.Error("render page", "request_id", middleware.GetReqID(r.Context()), "template", templateName, "error", err)
		respondError(w, r, domain.ErrInternal)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	_, _ = w.Write(contents.Bytes())
}

func (h *handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := h.healthChecker.Check(r.Context()); err != nil {
		h.logger.Warn("health check failed", "request_id", middleware.GetReqID(r.Context()), "error", err)
		respondError(w, r, domain.ErrUnavailable)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type apiError struct {
	status  int
	code    string
	message string
}

func (err apiError) Error() string {
	return err.message
}

type errorEnvelope struct {
	Error     errorBody `json:"error"`
	RequestID string    `json:"request_id,omitempty"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func respondError(w http.ResponseWriter, r *http.Request, err error) {
	var details apiError
	if errors.As(err, &details) {
		writeError(w, r, details)
		return
	}

	switch {
	case errors.Is(err, domain.ErrNotFound):
		details = apiError{status: http.StatusNotFound, code: "not_found", message: "resource not found"}
	case errors.Is(err, domain.ErrValidation):
		details = apiError{status: http.StatusBadRequest, code: "validation_failed", message: "validation failed"}
	case errors.Is(err, domain.ErrConflict):
		details = apiError{status: http.StatusConflict, code: "conflict", message: "resource conflict"}
	case errors.Is(err, domain.ErrForbidden):
		details = apiError{status: http.StatusForbidden, code: "forbidden", message: "external containers are read-only"}
	case errors.Is(err, domain.ErrUnavailable):
		details = apiError{status: http.StatusServiceUnavailable, code: "unavailable", message: "service unavailable"}
	default:
		details = apiError{status: http.StatusInternalServerError, code: "internal", message: "internal server error"}
	}
	var public interface{ PublicMessage() string }
	if errors.As(err, &public) {
		details.message = public.PublicMessage()
	}
	writeError(w, r, details)
}

func writeError(w http.ResponseWriter, r *http.Request, details apiError) {
	requestID := ""
	if r != nil {
		requestID = middleware.GetReqID(r.Context())
	}
	respondJSON(w, details.status, errorEnvelope{
		Error:     errorBody{Code: details.code, Message: details.message},
		RequestID: requestID,
	})
}

func respondJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func requestIDHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", middleware.GetReqID(r.Context()))
		next.ServeHTTP(w, r)
	})
}

func requestLogging(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started := time.Now()
			wrapped := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			defer func() {
				logger.Info("request completed",
					"request_id", middleware.GetReqID(r.Context()),
					"method", r.Method,
					"path", r.URL.Path,
					"status", wrapped.Status(),
					"bytes", wrapped.BytesWritten(),
					"duration", time.Since(started),
				)
			}()
			next.ServeHTTP(wrapped, r)
		})
	}
}

func recovery(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.Error("panic recovered",
						"request_id", middleware.GetReqID(r.Context()),
						"panic", fmt.Sprint(recovered),
						"stack", string(debug.Stack()),
					)
					respondError(w, r, domain.ErrInternal)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
